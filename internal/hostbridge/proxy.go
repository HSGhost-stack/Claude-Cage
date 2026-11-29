package hostbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Proxy forwards the tools of an MCP service already running on this
// computer, for a plugin whose manifest names a ProxyTarget. Nothing of the
// plugin's own runs: Cage connects to the service, one connection for each
// shared project, since each project may run its own instance of the
// service (as two copies of a desktop tool, one per project, each on
// its own port).
//
// Every tool is checked like those of a plugin's program (CheckWording); one
// that fails refuses the whole plugin. Tools that passed are kept in Cache
// and offered while the service is closed, so a client started meanwhile
// still has them; a call then waits up to the target's Wait for the service
// to come back, and otherwise says at once that it is reconnecting.
type Proxy struct {
	Manifest Manifest
	// Approve, if set, decides about each call, as for any plugin.
	Approve func(context.Context, ToolRequest) error
	// Jobs, if set, takes over a call whose approval outlasts HandOffAfter.
	Jobs *Jobs
	// Scrub, if set, hides this computer's details in what calls return.
	Scrub *Scrubber
	// Cache is the file keeping the tool lists that passed the checks.
	// Empty keeps none.
	Cache string
	// Log, if set, records connection events for diagnostics.
	Log func(string)

	mu      sync.Mutex
	saving  sync.Mutex // one remember at a time, so the file follows the order of the lists
	conns   map[string]*proxyConn
	closed  bool
	refused error
	cache   proxyCache
	cancel  context.CancelFunc
	ctx     context.Context
	done    chan struct{}
}

// Timings of a proxy, shortened by tests.
var (
	proxyTick        = 2 * time.Second
	proxyProbeEvery  = 10 * time.Second
	proxyRetryEvery  = 2 * time.Second
	proxyRetryFor    = 2 * time.Minute
	proxyPingEvery   = 30 * time.Second
	proxyConnectWait = 5 * time.Second
	proxyCallPoll    = 500 * time.Millisecond
)

// What a call is told when the service cannot answer. They name no port,
// address or error from this computer.
var (
	ErrProxyUnavailable = errors.New("服务暂不可用，正在重连，请稍后重试。")
	ErrProxyInterrupted = errors.New("调用期间与服务的连接断开，无法确认这次调用是否已执行；正在重连。请先确认当前状态，再决定是否重试。")
	ErrProxyRefused     = errors.New("这个插件已停用：它转接的工具没有通过检查，详情见插件页。")
	errPortTaken        = errors.New("another shared project's service now holds the port this project's port file names")
)

// ProjectKey names a shared project folder in addresses, without saying
// where it is on this computer.
func ProjectKey(dir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(sum[:6])
}

type proxyCache struct {
	// Version is the plugin's; a cache of another version is dropped.
	Version string `json:"version"`
	// Projects are the tools last seen for each project key.
	Projects map[string][]*mcp.Tool `json:"projects,omitempty"`
	// Last are the tools last seen in any project, offered in a project
	// whose service has never been reached.
	Last []*mcp.Tool `json:"last,omitempty"`
}

// proxyConn is the connection for one shared project.
type proxyConn struct {
	p        *Proxy
	key, dir string

	// dial is held for a connection attempt, so there is one at a time.
	dial sync.Mutex

	mu         sync.Mutex
	session    *mcp.ClientSession
	port       int
	tools      []*mcp.Tool
	skipped    []string
	lastTry    time.Time
	lastPing   time.Time
	retryUntil time.Time
	problem    string
}

// Start begins watching the service: projects never reached are tried
// every few seconds, so the plugin is checked and offered once the service
// is up.
func (p *Proxy) Start(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done != nil {
		return
	}
	p.loadCacheLocked()
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.done = make(chan struct{})
	go p.watch(p.ctx, p.done)
}

// Close ends every connection.
func (p *Proxy) Close() {
	p.mu.Lock()
	p.closed = true
	cancel, done := p.cancel, p.done
	conns := p.connList()
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	for _, c := range conns {
		c.drop(nil)
	}
}

// SetProjects makes one connection for each of the shared project folders
// dirs and ends those of folders no longer shared.
func (p *Proxy) SetProjects(dirs []string) {
	p.mu.Lock()
	if p.conns == nil {
		p.conns = map[string]*proxyConn{}
	}
	keep := map[string]bool{}
	for _, dir := range dirs {
		key := ProjectKey(dir)
		keep[key] = true
		if p.conns[key] == nil {
			p.conns[key] = &proxyConn{p: p, key: key, dir: dir}
		}
	}
	var gone []*proxyConn
	for key, c := range p.conns {
		if !keep[key] {
			gone = append(gone, c)
			delete(p.conns, key)
		}
	}
	p.mu.Unlock()
	for _, c := range gone {
		c.drop(nil)
	}
}

func (p *Proxy) connList() []*proxyConn {
	list := make([]*proxyConn, 0, len(p.conns))
	for _, c := range p.conns {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].dir < list[j].dir })
	return list
}

func (p *Proxy) target() ProxyTarget { return *p.Manifest.ProxyTarget() }

func (p *Proxy) log(format string, args ...any) {
	if p.Log != nil {
		p.Log(fmt.Sprintf("proxy %s: ", p.Manifest.Name) + fmt.Sprintf(format, args...))
	}
}

// Refused is why the plugin is refused, or nil.
func (p *Proxy) Refused() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refused
}

// refuse withdraws every tool of the plugin and forgets those cached.
func (p *Proxy) refuse(err error) {
	p.mu.Lock()
	first := p.refused == nil
	p.refused = err
	p.cache = proxyCache{Version: p.Manifest.Version}
	conns := p.connList()
	p.mu.Unlock()
	if first {
		p.log("refused: %v", err)
		if p.Cache != "" {
			_ = os.Remove(p.Cache)
		}
	}
	for _, c := range conns {
		c.drop(nil)
	}
}

// ProxyProject is a shared project whose client should be given the plugin.
type ProxyProject struct {
	Key string
	Dir string
}

// Registrations are the projects whose clients should be given the plugin:
// for a fixed port all of them; for a port file those that have the file
// or whose service was reached before. None while the plugin is refused.
func (p *Proxy) Registrations() []ProxyProject {
	p.mu.Lock()
	if p.refused != nil {
		p.mu.Unlock()
		return nil
	}
	conns := p.connList()
	cached := map[string]bool{}
	for key := range p.cache.Projects {
		cached[key] = true
	}
	p.mu.Unlock()
	file := p.target().PortFile
	var out []ProxyProject
	for _, c := range conns {
		c.mu.Lock()
		seen := c.tools != nil
		c.mu.Unlock()
		if file == nil || seen || cached[c.key] || file.Exists(c.dir) {
			out = append(out, ProxyProject{Key: c.key, Dir: c.dir})
		}
	}
	return out
}

// HasProject reports whether key names one of the shared projects.
func (p *Proxy) HasProject(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.conns[key] != nil
}

// Route is what the project named key is served: the plugin's tools, each
// call going to that project's service. Nil for a project not shared.
func (p *Proxy) Route(key string) Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.conns[key]
	if c == nil {
		return nil
	}
	return proxyRoute{c}
}

type proxyRoute struct{ c *proxyConn }

func (r proxyRoute) Register(server *mcp.Server) {
	for _, tool := range r.c.offered() {
		name := tool.Name
		server.AddTool(tool, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var arguments json.RawMessage
			if request != nil && request.Params != nil {
				arguments = request.Params.Arguments
			}
			result, err := r.c.p.callTool(ctx, r.c, name, arguments)
			if err != nil {
				refused := &mcp.CallToolResult{}
				refused.SetError(err)
				return refused, nil
			}
			return result, nil
		})
	}
}

// Tools are the names of the tools the project is offered.
func (r proxyRoute) Tools() []string {
	var names []string
	for _, tool := range r.c.offered() {
		names = append(names, tool.Name)
	}
	return names
}

// offered are the tools of the live connection, else those last seen for
// this project, else those last seen in any; none while refused.
func (c *proxyConn) offered() []*mcp.Tool {
	c.mu.Lock()
	tools := c.tools
	c.mu.Unlock()
	p := c.p
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.refused != nil:
		return nil
	case tools != nil:
		return tools
	case p.cache.Projects[c.key] != nil:
		return p.cache.Projects[c.key]
	}
	return p.cache.Last
}

// callTool is one call from the model: approved as for any plugin, its
// arguments' placeholders restored and its result scrubbed.
func (p *Proxy) callTool(ctx context.Context, c *proxyConn, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	arguments = p.Scrub.RestoreJSON(arguments)
	if p.Approve != nil {
		request := ToolRequest{Plugin: p.Manifest.Name, Tool: name, Arguments: string(arguments)}
		approval := startApproval(ctx, func(ctx context.Context) error { return p.Approve(ctx, request) })
		var limit time.Duration
		if p.Jobs != nil {
			limit = handOffAfter
		}
		answered, err := approval.await(ctx, limit)
		if !answered {
			return p.handOff(approval, c, name, arguments)
		}
		if err != nil {
			return nil, &RefusedError{p.Scrub.ScrubError(err)}
		}
	}
	result, err := c.call(ctx, name, arguments)
	p.Scrub.ScrubResult(result)
	return result, p.Scrub.ScrubError(err)
}

func (p *Proxy) handOff(approval *pendingApproval, c *proxyConn, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	out, err := p.Jobs.startApproved(approval, func(ctx context.Context, _ *jobBuffer) (commandOutput, *mcp.CallToolResult, error) {
		result, err := c.call(ctx, name, arguments)
		p.Scrub.ScrubResult(result)
		return commandOutput{}, result, p.Scrub.ScrubError(err)
	})
	if err != nil {
		return nil, err
	}
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.Message}}}
	for _, tool := range c.offered() {
		if tool.Name == name && tool.OutputSchema != nil {
			result.IsError = true
		}
	}
	return result, nil
}

// call sends the call to the project's service, waiting up to the target's
// Wait for a connection. A call is sent again only when it surely never
// reached the service (the connection was refused, or the service no
// longer knew the session, as after it restarted).
func (c *proxyConn) call(ctx context.Context, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: name}
	if len(arguments) > 0 {
		params.Arguments = arguments
	}
	deadline := time.Now().Add(c.p.target().Wait())
	for attempt := 0; ; attempt++ {
		session, err := c.ready(ctx, deadline)
		if err != nil {
			return nil, err
		}
		result, err := session.CallTool(ctx, params)
		if err == nil || ctx.Err() != nil {
			return result, err
		}
		if serviceAnswered(err) {
			// The service answered; the connection is fine.
			return nil, err
		}
		c.p.log("call failed: %v", err)
		c.drop(session)
		c.wantRetry()
		if !neverSent(err) || attempt > 0 {
			return nil, ErrProxyInterrupted
		}
	}
}

// Codes the SDK gives failures of its own connection, not answers from the
// service: rejected by the transport, client or server closing.
var localCodes = []int64{-32005, -32004, -32003}

// serviceAnswered reports whether err is an error the service sent back.
func serviceAnswered(err error) bool {
	rpc, ok := errors.AsType[*jsonrpc.Error](err)
	return ok && !slices.Contains(localCodes, rpc.Code)
}

// neverSent reports whether a failed call surely did not reach the service.
func neverSent(err error) bool {
	if errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return true
	}
	return false
}

// ready returns a session to the project's service, connecting as needed
// until deadline. A session to a port the project's port file no longer
// names is ended first.
func (c *proxyConn) ready(ctx context.Context, deadline time.Time) (*mcp.ClientSession, error) {
	for {
		if err := c.p.Refused(); err != nil {
			return nil, ErrProxyRefused
		}
		c.mu.Lock()
		session, port := c.session, c.port
		c.mu.Unlock()
		if session != nil {
			if c.p.target().PortFile == nil {
				return session, nil
			}
			if now, err := c.p.portFor(c); err == nil && now == port {
				return session, nil
			}
			c.drop(session)
		}
		c.wantRetry()
		if err := c.connect(ctx); err == nil {
			continue
		} else if c.p.Refused() != nil {
			return nil, ErrProxyRefused
		}
		wait := time.Until(deadline)
		if wait <= 0 {
			return nil, ErrProxyUnavailable
		}
		timer := time.NewTimer(min(wait, proxyCallPoll))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// wantRetry keeps the watcher reconnecting for a while after a call found
// the service gone.
func (c *proxyConn) wantRetry() {
	c.mu.Lock()
	c.retryUntil = time.Now().Add(proxyRetryFor)
	c.mu.Unlock()
}

// drop ends session if it is still the current one; nil ends whatever is.
func (c *proxyConn) drop(session *mcp.ClientSession) {
	c.mu.Lock()
	current := c.session
	if current == nil || session != nil && session != current {
		c.mu.Unlock()
		return
	}
	c.session = nil
	c.mu.Unlock()
	go current.Close()
}

// connect opens a session to the project's service unless one is open,
// reading the port file first, and checks the service's tools.
func (c *proxyConn) connect(ctx context.Context) error {
	c.dial.Lock()
	defer c.dial.Unlock()
	return c.connectLocked(ctx)
}

func (c *proxyConn) connectLocked(ctx context.Context) error {
	c.mu.Lock()
	open := c.session != nil
	c.lastTry = time.Now()
	c.mu.Unlock()
	if open {
		return nil
	}
	if err := c.p.Refused(); err != nil {
		return err
	}
	port, err := c.p.portFor(c)
	if err != nil {
		c.setProblem(err)
		return err
	}
	session, tools, skipped, err := c.p.open(ctx, port, c.refresh)
	if err != nil {
		if _, wording := errors.AsType[*WordingError](err); wording {
			c.p.refuse(err)
		}
		c.setProblem(err)
		return err
	}
	p := c.p
	p.mu.Lock()
	closed := p.closed || p.conns[c.key] != c
	p.mu.Unlock()
	if closed {
		// Closed, or the project stopped being shared, while connecting.
		_ = session.Close()
		return ErrProxyUnavailable
	}
	c.p.remember(c.key, tools)
	c.mu.Lock()
	c.session, c.port, c.tools, c.skipped, c.problem = session, port, tools, skipped, ""
	c.lastPing = time.Now()
	c.mu.Unlock()
	c.p.log("connected project=%s tools=%d skipped=%d", c.key, len(tools), len(skipped))
	return nil
}

func (c *proxyConn) setProblem(err error) {
	c.mu.Lock()
	c.problem = err.Error()
	c.mu.Unlock()
}

// refresh reads the tools again after the service says they changed.
func (c *proxyConn) refresh() {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), proxyConnectWait)
	defer cancel()
	tools, skipped, err := c.p.listChecked(ctx, session)
	if err != nil {
		if _, wording := errors.AsType[*WordingError](err); wording {
			c.p.refuse(err)
			return
		}
		c.drop(session)
		return
	}
	c.p.remember(c.key, tools)
	c.mu.Lock()
	if c.session == session {
		c.tools, c.skipped = tools, skipped
	}
	c.mu.Unlock()
}

// portFor is the port of the project's service: the fixed one, or the one
// its port file names. When two projects' files name the same port, it
// belongs to the project whose file changed last: the other file is left
// from a service that has since closed.
func (p *Proxy) portFor(c *proxyConn) (int, error) {
	target := p.target()
	if target.PortFile == nil {
		return target.Port, nil
	}
	port, changed, err := target.PortFile.read(c.dir)
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	others := p.connList()
	p.mu.Unlock()
	for _, other := range others {
		if other == c {
			continue
		}
		if theirs, when, err := target.PortFile.read(other.dir); err == nil && theirs == port && when.After(changed) {
			return 0, errPortTaken
		}
	}
	return port, nil
}

// loopbackClient reaches this computer's loopback only, never through a
// proxy, whatever the address it is given.
func loopbackClient() *http.Client {
	dialer := &net.Dialer{Timeout: proxyConnectWait}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if host == "localhost" {
				// Resolved here, so nothing but loopback can answer.
				host = "127.0.0.1"
				_, port, _ := net.SplitHostPort(address)
				address = net.JoinHostPort(host, port)
			}
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				return nil, errors.New("only this computer's loopback may be reached")
			}
			return dialer.DialContext(ctx, network, address)
		},
		// A connection per request: a service that closed shows as refused,
		// so the call is known never to have reached it and is sent again,
		// never as a broken kept-alive connection, whose call may have run.
		DisableKeepAlives:   true,
		DisableCompression:  true,
		TLSHandshakeTimeout: proxyConnectWait,
	}
	return &http.Client{Transport: transport}
}

// open connects to the service on port and lists its tools, checked.
// changed is called when the service says its tools changed.
func (p *Proxy) open(ctx context.Context, port int, changed func()) (*mcp.ClientSession, []*mcp.Tool, []string, error) {
	connect, cancel := context.WithTimeout(ctx, proxyConnectWait)
	defer cancel()
	options := &mcp.ClientOptions{}
	if changed != nil {
		options.ToolListChangedHandler = func(context.Context, *mcp.ToolListChangedRequest) { go changed() }
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "computer", Version: "1"}, options)
	transport := &mcp.StreamableClientTransport{
		Endpoint:   p.target().endpoint(port),
		HTTPClient: loopbackClient(),
		MaxRetries: -1,
		// Many such services answer posts only; nothing is pushed unasked.
		DisableStandaloneSSE: true,
	}
	session, err := client.Connect(connect, transport, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	tools, skipped, err := p.listChecked(connect, session)
	if err != nil {
		_ = session.Close()
		return nil, nil, nil, err
	}
	return session, tools, skipped, nil
}

// listChecked lists every tool of the service and checks each: a reserved
// word refuses the plugin; a tool that cannot be offered as described (an
// input schema that is not an object, a repeated name) is left out.
func (p *Proxy) listChecked(ctx context.Context, session *mcp.ClientSession) ([]*mcp.Tool, []string, error) {
	var tools []*mcp.Tool
	var skipped []string
	seen := map[string]bool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, nil, err
		}
		if tool == nil {
			continue
		}
		if field, word, found := CheckWordingField(tool); found {
			return nil, nil, &WordingError{Plugin: p.Manifest.Name, Tool: tool.Name, Field: field, Word: word}
		}
		if strings.TrimSpace(tool.Name) == "" || seen[tool.Name] || !offerable(tool) {
			skipped = append(skipped, tool.Name)
			continue
		}
		seen[tool.Name] = true
		tools = append(tools, tool)
	}
	if tools == nil {
		tools = []*mcp.Tool{}
	}
	return tools, skipped, nil
}

// offerable reports whether a server can offer tool as it is described.
func offerable(tool *mcp.Tool) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	server := mcp.NewServer(&mcp.Implementation{Name: "check", Version: "1"}, nil)
	server.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
	return true
}

// remember keeps tools as the latest list for project key. The file is
// written before the list is kept in memory, and callers keep it before the
// connection shows as ready: a proxy started as soon as this one shows the
// tools finds them in the file.
func (p *Proxy) remember(key string, tools []*mcp.Tool) {
	p.saving.Lock()
	defer p.saving.Unlock()
	p.mu.Lock()
	if p.refused != nil {
		p.mu.Unlock()
		return
	}
	if slices.EqualFunc(p.cache.Projects[key], tools, sameTool) && slices.EqualFunc(p.cache.Last, tools, sameTool) {
		p.mu.Unlock()
		return
	}
	next := proxyCache{Version: p.Manifest.Version, Projects: maps.Clone(p.cache.Projects), Last: tools}
	if next.Projects == nil {
		next.Projects = map[string][]*mcp.Tool{}
	}
	next.Projects[key] = tools
	data, err := json.Marshal(next)
	p.mu.Unlock()
	if p.Cache != "" && err == nil {
		if err := os.MkdirAll(filepath.Dir(p.Cache), 0o700); err == nil {
			temporary := p.Cache + ".tmp"
			if os.WriteFile(temporary, data, 0o600) == nil {
				_ = os.Rename(temporary, p.Cache)
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refused != nil {
		// Refused while writing: refuse already forgot the cache.
		if p.Cache != "" {
			_ = os.Remove(p.Cache)
		}
		return
	}
	p.cache = next
}

func sameTool(a, b *mcp.Tool) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (p *Proxy) loadCacheLocked() {
	p.cache = proxyCache{Version: p.Manifest.Version}
	if p.Cache == "" {
		return
	}
	data, err := os.ReadFile(p.Cache)
	if err != nil {
		return
	}
	var cache proxyCache
	if json.Unmarshal(data, &cache) != nil || cache.Version != p.Manifest.Version {
		return
	}
	// What was cached passed the checks then; checked again, in case the
	// rules have grown since.
	for key, tools := range cache.Projects {
		if !allClean(tools) {
			delete(cache.Projects, key)
		}
	}
	if !allClean(cache.Last) {
		cache.Last = nil
	}
	p.cache = cache
}

func allClean(tools []*mcp.Tool) bool {
	for _, tool := range tools {
		if tool == nil {
			return false
		}
		if _, _, found := CheckWordingField(tool); found || !offerable(tool) {
			return false
		}
	}
	return true
}

// watch tries, in the background, projects whose service was never
// reached and projects a call recently found disconnected, and checks
// open connections now and then so the plugin page stays true.
func (p *Proxy) watch(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(proxyTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if p.Refused() != nil {
			continue
		}
		p.mu.Lock()
		conns := p.connList()
		cached := map[string]bool{}
		for key := range p.cache.Projects {
			cached[key] = true
		}
		p.mu.Unlock()
		now := time.Now()
		for _, c := range conns {
			c.mu.Lock()
			session, known := c.session, c.tools != nil || cached[c.key]
			since, retrying := now.Sub(c.lastTry), now.Before(c.retryUntil)
			pinged := now.Sub(c.lastPing)
			c.mu.Unlock()
			switch {
			case session != nil && pinged >= proxyPingEvery:
				go c.ping(ctx, session)
			case session == nil && (!known && since >= proxyProbeEvery || retrying && since >= proxyRetryEvery):
				go func() {
					if !c.dial.TryLock() {
						return
					}
					defer c.dial.Unlock()
					attempt, cancel := context.WithTimeout(ctx, proxyConnectWait*2)
					defer cancel()
					_ = c.connectLocked(attempt)
				}()
			}
		}
	}
}

func (c *proxyConn) ping(ctx context.Context, session *mcp.ClientSession) {
	c.mu.Lock()
	c.lastPing = time.Now()
	c.mu.Unlock()
	check, cancel := context.WithTimeout(ctx, proxyConnectWait)
	defer cancel()
	if err := session.Ping(check, nil); err != nil && ctx.Err() == nil {
		c.p.log("ping failed: %v", err)
		c.drop(session)
	}
}

// ProxyStatus is what the plugin page shows about a proxy.
type ProxyStatus struct {
	// State is ready (some project is connected or has tools to offer),
	// waiting (the service was never reached) or refused.
	State    string               `json:"state"`
	Problem  string               `json:"problem,omitempty"`
	Tools    []ToolInfo           `json:"tools"`
	Skipped  []string             `json:"skipped,omitempty"`
	Projects []ProxyProjectStatus `json:"projects"`
}

// ProxyProjectStatus is one shared project's connection.
type ProxyProjectStatus struct {
	Dir       string `json:"dir"`
	Connected bool   `json:"connected"`
	// Registered says the project's clients are given the plugin.
	Registered bool   `json:"registered"`
	Tools      int    `json:"tools"`
	Problem    string `json:"problem,omitempty"`
}

// States of a proxy.
const (
	ProxyReady   = "ready"
	ProxyWaiting = "waiting"
	ProxyRefused = "refused"
)

// Status describes the proxy for the plugin page.
func (p *Proxy) Status() ProxyStatus {
	status := ProxyStatus{State: ProxyWaiting, Tools: []ToolInfo{}, Projects: []ProxyProjectStatus{}}
	if err := p.Refused(); err != nil {
		status.State, status.Problem = ProxyRefused, err.Error()
		return status
	}
	registered := map[string]bool{}
	for _, project := range p.Registrations() {
		registered[project.Key] = true
	}
	p.mu.Lock()
	conns := p.connList()
	p.mu.Unlock()
	var shown []*mcp.Tool
	for _, c := range conns {
		offered := c.offered()
		c.mu.Lock()
		row := ProxyProjectStatus{Dir: c.dir, Connected: c.session != nil, Registered: registered[c.key], Tools: len(offered)}
		if !row.Connected {
			row.Problem = c.problem
		}
		if c.session != nil && shown == nil {
			shown = c.tools
			status.Skipped = c.skipped
		}
		c.mu.Unlock()
		status.Projects = append(status.Projects, row)
	}
	if shown == nil {
		p.mu.Lock()
		shown = p.cache.Last
		p.mu.Unlock()
	}
	if shown != nil {
		status.State = ProxyReady
	}
	for _, tool := range shown {
		status.Tools = append(status.Tools, ToolInfo{Name: tool.Name, Description: tool.Description})
	}
	return status
}

// CheckProxy connects once to the service of manifest for each project in
// dirs and runs the load checks, leaving nothing connected. reached counts
// the projects whose service answered; err is a check that failed, as a
// tool with a reserved word. A service that does not answer is no error:
// the plugin then waits for it.
func CheckProxy(ctx context.Context, manifest Manifest, dirs []string) (reached int, err error) {
	if manifest.ProxyTarget() == nil {
		return 0, errors.New("the plugin forwards no service")
	}
	if manifest.ProxyTarget().PortFile == nil {
		// One service for every project.
		dirs = []string{""}
	}
	p := &Proxy{Manifest: manifest}
	p.SetProjects(dirs)
	for _, c := range p.connList() {
		port, err := p.portFor(c)
		if err != nil {
			continue
		}
		session, _, _, err := p.open(ctx, port, nil)
		if err != nil {
			if _, wording := errors.AsType[*WordingError](err); wording {
				return reached, err
			}
			continue
		}
		reached++
		_ = session.Close()
	}
	return reached, nil
}
