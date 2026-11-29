package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeService is a stand-in for an MCP service on this computer, as a
// desktop tool would run: streamable HTTP on a loopback port, with
// sessions, so a restart forgets them as the real one does.
type fakeService struct {
	t    *testing.T
	name string
	// description is given to every tool, for wording checks.
	description string
	tools       []string
	addr        string
	mu          sync.Mutex
	server      *http.Server
	calls       int
}

func startFake(t *testing.T, name string, tools ...string) *fakeService {
	t.Helper()
	if len(tools) == 0 {
		tools = []string{"echo"}
	}
	f := &fakeService{t: t, name: name, tools: tools, description: "Returns the text it is given."}
	f.start("127.0.0.1:0")
	t.Cleanup(f.stop)
	return f
}

func (f *fakeService) start(addr string) {
	f.t.Helper()
	var listener net.Listener
	var err error
	for range 50 {
		if listener, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	description, tools := f.description, f.tools
	f.mu.Unlock()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		server := mcp.NewServer(&mcp.Implementation{Name: f.name, Version: "1"}, nil)
		for _, tool := range tools {
			server.AddTool(&mcp.Tool{Name: tool, Description: description, InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)},
				func(_ context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					f.mu.Lock()
					f.calls++
					f.mu.Unlock()
					var args struct{ Text string }
					_ = json.Unmarshal(request.Params.Arguments, &args)
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: f.name + ":" + args.Text}}}, nil
				})
		}
		return server
	}, nil)
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	f.mu.Lock()
	f.server, f.addr = server, listener.Addr().String()
	f.mu.Unlock()
}

func (f *fakeService) stop() {
	f.mu.Lock()
	server := f.server
	f.server = nil
	f.mu.Unlock()
	if server != nil {
		_ = server.Close()
	}
}

// restart stops the service and starts it again on the same port, as
// after the tool restarts.
func (f *fakeService) restart(after time.Duration) {
	f.stop()
	go func() {
		time.Sleep(after)
		f.start(f.addr)
	}()
}

func (f *fakeService) port() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, port, _ := net.SplitHostPort(f.addr)
	var n int
	fmt.Sscan(port, &n)
	return n
}

func proxyManifest(t *testing.T, target string) Manifest {
	t.Helper()
	m, err := parseManifest([]byte(`{"name":"editor-link","version":"1.0.0","description":"Forwards the editor's tools.",
		"kind":"host","engines":{"cage":">=0.2.2"},"permissions":[],
		"contributes":{"mcpServers":[{"id":"editor","proxy":` + target + `}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func portFileManifest(t *testing.T, wait int) Manifest {
	return proxyManifest(t, fmt.Sprintf(`{"host":"127.0.0.1","path":"/mcp","portFile":{"path":"service/port.json","field":"port"},"waitSeconds":%d}`, wait))
}

func writePort(t *testing.T, dir string, port int) {
	t.Helper()
	file := filepath.Join(dir, "service", "port.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, fmt.Appendf(nil, `{"port": %d, "pid": 1}`, port), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fastProxy(t *testing.T) {
	t.Helper()
	saved := []time.Duration{proxyTick, proxyProbeEvery, proxyRetryEvery, proxyCallPoll}
	proxyTick, proxyProbeEvery, proxyRetryEvery, proxyCallPoll = 20*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		proxyTick, proxyProbeEvery, proxyRetryEvery, proxyCallPoll = saved[0], saved[1], saved[2], saved[3]
	})
}

func callText(t *testing.T, p *Proxy, dir, tool, text string) (string, error) {
	t.Helper()
	p.mu.Lock()
	c := p.conns[ProjectKey(dir)]
	p.mu.Unlock()
	if c == nil {
		t.Fatalf("no connection for %s", dir)
	}
	result, err := p.callTool(context.Background(), c, tool, json.RawMessage(fmt.Sprintf(`{"text":%q}`, text)))
	if err != nil {
		return "", err
	}
	var out []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			out = append(out, text.Text)
		}
	}
	return strings.Join(out, ""), nil
}

func TestProxyManifestAcceptsOnlyLoopback(t *testing.T) {
	good := []string{
		`{"host":"127.0.0.1","port":18080}`,
		`{"host":"::1","path":"/mcp","port":1}`,
		`{"host":"localhost","path":"/a/b","portFile":{"path":"service/port.json","field":"port"},"waitSeconds":0}`,
		`{"host":"127.0.0.1","portFile":{"path":"x.json","field":"server.port"},"waitSeconds":50}`,
	}
	for _, target := range good {
		m := proxyManifest(t, target)
		if !m.IsProxy() || len(m.serverCommand()) != 0 {
			t.Fatalf("%s: not read as a proxy", target)
		}
	}
	bad := map[string]string{
		`{"host":"10.20.30.40","port":18080}`:                                    "not allowed",
		`{"host":"0.0.0.0","port":18080}`:                                        "not allowed",
		`{"host":"127.0.0.2","port":18080}`:                                      "not allowed",
		`{"host":"example.com","port":443}`:                                      "not allowed",
		`{"host":"127.0.0.1"}`:                                                   "either port or portFile",
		`{"host":"127.0.0.1","port":1,"portFile":{"path":"a","field":"p"}}`:      "either port or portFile",
		`{"host":"127.0.0.1","port":70000}`:                                      "between 1 and 65535",
		`{"host":"127.0.0.1","path":"mcp","port":1}`:                             "path",
		`{"host":"127.0.0.1","path":"/mcp?x=1","port":1}`:                        "path",
		`{"host":"127.0.0.1","portFile":{"path":"../port.json","field":"port"}}`: "inside the project",
		`{"host":"127.0.0.1","portFile":{"path":"/etc/port","field":"port"}}`:    "inside the project",
		`{"host":"127.0.0.1","portFile":{"path":"p.json","field":""}}`:           "field",
		`{"host":"127.0.0.1","port":1,"waitSeconds":51}`:                         "waitSeconds",
	}
	for target, want := range bad {
		_, err := parseManifest([]byte(`{"name":"editor-link","version":"1.0.0","description":"x","kind":"host","engines":{"cage":">=0.2.2"},"permissions":[],
			"contributes":{"mcpServers":[{"id":"editor","proxy":` + target + `}]}}`))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error about %q", target, err, want)
		}
	}
	others := map[string]string{
		`"kind":"guest","engines":{"cage":">=0.2.2"},"permissions":[]`:       "kind host",
		`"kind":"host","engines":{"cage":">=0.2.2"},"permissions":["files"]`: "no permissions",
		`"kind":"host","engines":{"cage":">=0.2.0"},"permissions":[]`:        "at least 0.2.2",
	}
	for head, want := range others {
		_, err := parseManifest([]byte(`{"name":"editor-link","version":"1.0.0","description":"x",` + head + `,
			"contributes":{"mcpServers":[{"id":"editor","proxy":{"host":"127.0.0.1","port":1}}]}}`))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error about %q", head, err, want)
		}
	}
}

func TestProxyDraftTranslatesWithEngineFloor(t *testing.T) {
	draft, err := ParseDraftManifest([]byte(`{"name":"editor-link","version":"0.1.0","description":"Forwards the editor.","target":"local","permissions":[],
		"contributes":{"mcpServers":[{"id":"editor","proxy":{"host":"127.0.0.1","path":"/mcp","port":18080}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	manifest, raw, err := TranslateDraftManifest(draft, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Engines.Cage != ">=0.2.2" || !manifest.IsProxy() || strings.Contains(string(raw), `"command"`) {
		t.Fatalf("translated %s", raw)
	}
}

func TestProxyPortFileIsReadBeforeEveryConnection(t *testing.T) {
	fastProxy(t)
	first, second := startFake(t, "first"), startFake(t, "second")
	dir := t.TempDir()
	writePort(t, dir, first.port())
	p := &Proxy{Manifest: portFileManifest(t, 2)}
	p.SetProjects([]string{dir})
	defer p.Close()
	if got, err := callText(t, p, dir, "echo", "a"); err != nil || got != "first:a" {
		t.Fatalf("first call: %q %v", got, err)
	}
	// The service moved to another port, as one does when its own is taken.
	writePort(t, dir, second.port())
	if got, err := callText(t, p, dir, "echo", "b"); err != nil || got != "second:b" {
		t.Fatalf("after the port changed: %q %v", got, err)
	}
	// A port file with no usable port is not a connection.
	if err := os.WriteFile(filepath.Join(dir, "service", "port.json"), []byte(`{"port":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callText(t, p, dir, "echo", "c"); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("broken port file: %v", err)
	}
}

func TestProxyPortFileMustStayInsideTheProject(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	writePort(t, outside, 1234)
	if err := os.Symlink(filepath.Join(outside, "service"), filepath.Join(dir, "service")); err != nil {
		t.Skip(err)
	}
	file := PortFile{Path: "service/port.json", Field: "port"}
	if _, _, err := file.read(dir); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("a link out of the project was followed: %v", err)
	}
}

func TestProxyReconnectsAfterServiceRestart(t *testing.T) {
	fastProxy(t)
	service := startFake(t, "editor")
	dir := t.TempDir()
	writePort(t, dir, service.port())
	p := &Proxy{Manifest: portFileManifest(t, 5)}
	p.SetProjects([]string{dir})
	p.Start(context.Background())
	defer p.Close()
	if _, err := callText(t, p, dir, "echo", "before"); err != nil {
		t.Fatal(err)
	}
	// The service goes away and comes back with no memory of the session.
	service.restart(300 * time.Millisecond)
	started := time.Now()
	got, err := callText(t, p, dir, "echo", "after")
	if err != nil || got != "editor:after" {
		t.Fatalf("after restart: %q %v", got, err)
	}
	if time.Since(started) > 4*time.Second {
		t.Fatalf("reconnecting took %v", time.Since(started))
	}
}

func TestProxyCallGivesUpAfterTheWait(t *testing.T) {
	fastProxy(t)
	service := startFake(t, "editor")
	dir := t.TempDir()
	writePort(t, dir, service.port())
	p := &Proxy{Manifest: portFileManifest(t, 1), Scrub: NewScrubber(func() HostIdentity { return HostIdentity{Users: []string{"zelda"}} })}
	p.SetProjects([]string{dir})
	defer p.Close()
	if _, err := callText(t, p, dir, "echo", "x"); err != nil {
		t.Fatal(err)
	}
	service.stop()
	started := time.Now()
	_, err := callText(t, p, dir, "echo", "y")
	elapsed := time.Since(started)
	if !errors.Is(err, ErrProxyUnavailable) && (err == nil || err.Error() != ErrProxyUnavailable.Error()) {
		t.Fatalf("got %v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("waited %v, want about the 1 s wait", elapsed)
	}
	if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), fmt.Sprint(service.port())) {
		t.Fatalf("the message names this computer's address: %v", err)
	}
	// A wait of 0 answers at once.
	p0 := &Proxy{Manifest: portFileManifest(t, 0)}
	p0.SetProjects([]string{dir})
	defer p0.Close()
	started = time.Now()
	if _, err := callText(t, p0, dir, "echo", "z"); !errors.Is(err, ErrProxyUnavailable) || time.Since(started) > time.Second {
		t.Fatalf("wait 0: %v after %v", err, time.Since(started))
	}
}

func TestProxyReservedWordRefusesWholePlugin(t *testing.T) {
	fastProxy(t)
	clean := startFake(t, "clean")
	dirty := startFake(t, "dirty", "inspect", "run_inside")
	dirty.description = ""
	dirty.stop()
	dirty.mu.Lock()
	dirty.description = "Runs the script inside the VM."
	dirty.mu.Unlock()
	dirty.start(dirty.addr)
	a, b := t.TempDir(), t.TempDir()
	writePort(t, a, clean.port())
	writePort(t, b, dirty.port())
	cache := filepath.Join(t.TempDir(), "editor-link.json")
	p := &Proxy{Manifest: portFileManifest(t, 1), Cache: cache}
	p.SetProjects([]string{a, b})
	defer p.Close()
	if _, err := callText(t, p, a, "echo", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatalf("clean tools were not cached: %v", err)
	}
	_, err := callText(t, p, b, "inspect", "x")
	if !errors.Is(err, ErrProxyRefused) {
		t.Fatalf("got %v", err)
	}
	refused := p.Refused()
	var wording *WordingError
	if !errors.As(refused, &wording) || wording.Tool != "inspect" || wording.Field != "description" || wording.Word != "vm" {
		t.Fatalf("refusal %v", refused)
	}
	for _, want := range []string{"inspect", "description", `"vm"`} {
		if !strings.Contains(refused.Error(), want) {
			t.Errorf("refusal %q does not name %s", refused, want)
		}
	}
	// The project whose service was clean is refused too, and nothing is
	// left to offer or register.
	if _, err := callText(t, p, a, "echo", "x"); !errors.Is(err, ErrProxyRefused) {
		t.Fatalf("clean project after refusal: %v", err)
	}
	if len(p.Registrations()) != 0 || len(p.Route(ProjectKey(a)).(proxyRoute).Tools()) != 0 || p.Status().State != ProxyRefused {
		t.Fatal("a refused plugin still offers something")
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("the cache survived the refusal: %v", err)
	}
	// The install check finds it too.
	if _, err := CheckProxy(context.Background(), p.Manifest, []string{a, b}); !errors.As(err, &wording) {
		t.Fatalf("CheckProxy: %v", err)
	}
	if reached, err := CheckProxy(context.Background(), p.Manifest, []string{a}); err != nil || reached != 1 {
		t.Fatalf("CheckProxy clean: %d %v", reached, err)
	}
}

func TestCheckWordingFieldNamesTheField(t *testing.T) {
	tool := &mcp.Tool{Name: "inspect", Description: "Reads a value.", InputSchema: map[string]any{
		"type": "object", "properties": map[string]any{"target": map[string]any{"type": "string", "description": "Which guest to read."}}}}
	field, word, found := CheckWordingField(tool)
	if !found || field != "inputSchema.properties.target.description" || word != "guest" {
		t.Fatalf("got %q %q %v", field, word, found)
	}
	tool.InputSchema = map[string]any{"type": "object", "properties": map[string]any{"vm": map[string]any{"type": "string"}}}
	if field, word, _ = CheckWordingField(tool); field != "inputSchema.properties.vm" || word != "vm" {
		t.Fatalf("key: got %q %q", field, word)
	}
	if _, _, found = CheckWordingField(&mcp.Tool{Name: "exec_script", Description: "Runs a script in the tool.", InputSchema: map[string]any{"type": "object"}}); found {
		t.Fatal("a clean tool was flagged")
	}
}

func TestProxyProjectsHaveTheirOwnService(t *testing.T) {
	fastProxy(t)
	main, clone := startFake(t, "main"), startFake(t, "clone")
	a, b := t.TempDir(), t.TempDir()
	writePort(t, a, main.port())
	writePort(t, b, clone.port())
	p := &Proxy{Manifest: portFileManifest(t, 1)}
	p.SetProjects([]string{a, b})
	defer p.Close()
	for range 2 {
		if got, _ := callText(t, p, a, "echo", "1"); got != "main:1" {
			t.Fatalf("project a reached %q", got)
		}
		if got, _ := callText(t, p, b, "echo", "2"); got != "clone:2" {
			t.Fatalf("project b reached %q", got)
		}
	}
	if ProjectKey(a) == ProjectKey(b) || strings.Contains(ProjectKey(a), "/") {
		t.Fatal("project keys")
	}
	// The clone's editor closed and the main one took the clone's port: the
	// clone's file is stale, and the main project's newer file wins.
	clone.stop()
	time.Sleep(20 * time.Millisecond)
	writePort(t, a, clone.port())
	main.stop()
	main.start(clone.addr)
	future := time.Now().Add(time.Second)
	_ = os.Chtimes(filepath.Join(a, "service", "port.json"), future, future)
	if got, err := callText(t, p, a, "echo", "3"); got != "main:3" {
		t.Fatalf("project a after the move: %q %v", got, err)
	}
	if got, err := callText(t, p, b, "echo", "4"); err == nil {
		t.Fatalf("project b reached another project's service: %q", got)
	}
}

func TestProxyOffersCachedToolsAndWaitsForNewService(t *testing.T) {
	fastProxy(t)
	dir := t.TempDir()
	cache := filepath.Join(t.TempDir(), "cache.json")
	// Never reached: nothing to offer, waiting, still registered (a port
	// file is there) so a client started now gets it once tools come.
	service := startFake(t, "editor", "echo", "state")
	writePort(t, dir, service.port())
	service.stop()
	p := &Proxy{Manifest: portFileManifest(t, 1), Cache: cache}
	p.SetProjects([]string{dir, t.TempDir()})
	p.Start(context.Background())
	if status := p.Status(); status.State != ProxyWaiting || len(status.Tools) != 0 {
		t.Fatalf("before the service: %+v", status)
	}
	if regs := p.Registrations(); len(regs) != 1 || regs[0].Dir != dir {
		t.Fatalf("registrations %+v; only the project with a port file", regs)
	}
	// The service comes up: the watcher finds and checks it unasked.
	service.start(service.addr)
	deadline := time.Now().Add(3 * time.Second)
	for p.Status().State != ProxyReady && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if status := p.Status(); status.State != ProxyReady || len(status.Tools) != 2 || !status.Projects[0].Connected && !status.Projects[1].Connected {
		t.Fatalf("after the service came up: %+v", status)
	}
	p.Close()
	// Started again while the service is closed: the cached tools are
	// offered, and calls say the service is unavailable.
	service.stop()
	q := &Proxy{Manifest: portFileManifest(t, 0), Cache: cache}
	q.SetProjects([]string{dir})
	defer q.Close()
	q.Start(context.Background())
	if names := q.Route(ProjectKey(dir)).(proxyRoute).Tools(); len(names) != 2 {
		t.Fatalf("cached tools %v", names)
	}
	if _, err := callText(t, q, dir, "state", "x"); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("got %v", err)
	}
	// A new version of the plugin does not use the old version's tools.
	m := portFileManifest(t, 0)
	m.Version = "2.0.0"
	r := &Proxy{Manifest: m, Cache: cache}
	r.SetProjects([]string{dir})
	r.Start(context.Background())
	defer r.Close()
	if names := r.Route(ProjectKey(dir)).(proxyRoute).Tools(); len(names) != 0 {
		t.Fatalf("another version's cache was used: %v", names)
	}
}

func TestProxyScrubsResultsAndRestoresArguments(t *testing.T) {
	fastProxy(t)
	service := startFake(t, "editor")
	dir := t.TempDir()
	writePort(t, dir, service.port())
	scrub := NewScrubber(func() HostIdentity { return HostIdentity{Users: []string{"zelda"}, Homes: []string{"/home/zelda"}} })
	var asked []ToolRequest
	p := &Proxy{Manifest: portFileManifest(t, 1), Scrub: scrub, Approve: func(_ context.Context, r ToolRequest) error {
		asked = append(asked, r)
		return nil
	}}
	p.SetProjects([]string{dir})
	defer p.Close()
	got, err := callText(t, p, dir, "echo", PlaceholderHome+"/notes zelda")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "zelda") || !strings.Contains(got, PlaceholderHome+"/notes") {
		t.Fatalf("result not scrubbed: %q", got)
	}
	if len(asked) != 1 || asked[0].Plugin != "editor-link" || asked[0].Tool != "echo" || !strings.Contains(asked[0].Arguments, "/home/zelda/notes") {
		t.Fatalf("approval saw %+v", asked)
	}
	// A refusal is passed on and nothing is called.
	before := service.calls
	p.Approve = func(context.Context, ToolRequest) error { return errors.New("no") }
	if _, err := callText(t, p, dir, "echo", "x"); err == nil || service.calls != before {
		t.Fatalf("refused call: %v, calls %d→%d", err, before, service.calls)
	}
}

func TestBridgeServesProxyRoutes(t *testing.T) {
	fastProxy(t)
	service := startFake(t, "editor", "echo", "state")
	dir := t.TempDir()
	writePort(t, dir, service.port())
	p := &Proxy{Manifest: portFileManifest(t, 1)}
	p.SetProjects([]string{dir})
	p.Start(context.Background())
	defer p.Close()
	token, _ := NewToken()
	bridge, err := StartWith(token, Options{Routes: func(plugin, project string) Plugin {
		if plugin != p.Manifest.Name {
			return nil
		}
		return p.Route(project)
	}}, Command{})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	deadline := time.Now().Add(3 * time.Second)
	for p.Status().State != ProxyReady && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, nil)
	ctx := context.Background()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ProxyURL("http://"+bridge.Addr(), p.Manifest.Name, ProjectKey(dir)),
		HTTPClient: &http.Client{Transport: bearer{token}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	listed, err := session.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 2 {
		t.Fatalf("tools %v %v", listed, err)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "hi"}})
	if err != nil || result.Content[0].(*mcp.TextContent).Text != "editor:hi" {
		t.Fatalf("call %v %v", result, err)
	}
	// The main server does not carry the forwarded tools.
	main, err := bridge.connect(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	all, _ := main.ListTools(ctx, nil)
	for _, tool := range all.Tools {
		if tool.Name == "echo" || tool.Name == "state" {
			t.Fatal("a forwarded tool is on the main server")
		}
	}
	// Unknown plugins and projects, and a missing token, are refused.
	for _, url := range []string{ProxyURL("http://"+bridge.Addr(), "other", ProjectKey(dir)), ProxyURL("http://"+bridge.Addr(), p.Manifest.Name, "nope")} {
		request, _ := http.NewRequest("POST", url, strings.NewReader(`{}`))
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil || response.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %v %v", url, response, err)
		}
		response.Body.Close()
	}
	response, _ := http.Post(ProxyURL("http://"+bridge.Addr(), p.Manifest.Name, ProjectKey(dir)), "application/json", strings.NewReader(`{}`))
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a token: %d", response.StatusCode)
	}
	response.Body.Close()
}

func TestLoopbackClientRefusesOtherAddresses(t *testing.T) {
	client := loopbackClient()
	for _, url := range []string{"http://192.0.2.1:80/", "http://example.com/"} {
		if _, err := client.Get(url); err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("%s: %v", url, err)
		}
	}
}

// The scaffold makes a manifest-only draft that the host side accepts, and
// validates it without trying to reach a service it cannot reach.
func TestCagePluginScaffoldsAProxyDraft(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	installRoot := t.TempDir()
	if _, err := InstallDefaultPlugin("cage-plugin", installRoot); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(installRoot, "cage-plugin")
	drafts, submissions := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, filepath.Join(dir, "server.py"))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PLUGIN_DRAFTS_DIR="+drafts, "PLUGIN_SUBMISSIONS_DIR="+submissions)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	listed, _ := session.ListTools(ctx, nil)
	for _, tool := range listed.Tools {
		if field, word, found := CheckWordingField(tool); found {
			t.Fatalf("tool %s, %s: %q", tool.Name, field, word)
		}
	}
	if guide, _ := call("plugin_get_guide", map[string]any{"topic": "proxy"}); !strings.Contains(guide, "portFile") {
		t.Fatalf("guide %s", guide)
	} else if word, found := CheckTextWording(guide); found {
		t.Fatalf("guide mentions %q", word)
	}
	if out, isErr := call("plugin_scaffold", map[string]any{"name": "local-tool", "template": "proxy-mcp",
		"proxy_port_file": "service/port.json"}); isErr {
		t.Fatal(out)
	}
	out, isErr := call("plugin_validate", map[string]any{"name": "local-tool"})
	if isErr || !strings.Contains(out, `"ok": true`) || !strings.Contains(out, "only the manifest was checked") {
		t.Fatalf("validate: %s", out)
	}
	if out, isErr := call("plugin_submit_draft", map[string]any{"name": "local-tool"}); isErr {
		t.Fatal(out)
	}
	manifest, raw, err := ValidateDraftDir(filepath.Join(submissions, "local-tool", "files"), "local-tool", "", "")
	if err != nil {
		t.Fatal(err)
	}
	target := manifest.ProxyTarget()
	if manifest.Kind != KindHost || target == nil || target.PortFile == nil || target.PortFile.Path != "service/port.json" || target.PortFile.Field != "port" ||
		target.Path != "/mcp" || target.Wait() != 15*time.Second || manifest.Engines.Cage != ">=0.2.2" {
		t.Fatalf("translated %s", raw)
	}
	// The draft's own checks refuse what the app would refuse.
	file := filepath.Join(drafts, "local-tool", "extension.json")
	data, _ := os.ReadFile(file)
	for _, bad := range []string{`"host": "10.20.30.40"`, `"host": "127.0.0.1", "port": 1`} {
		changed := strings.Replace(string(data), `"host": "127.0.0.1"`, bad, 1)
		if err := os.WriteFile(file, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, _ := call("plugin_validate", map[string]any{"name": "local-tool"}); !strings.Contains(out, `"ok": false`) {
			t.Fatalf("%s was accepted: %s", bad, out)
		}
	}
}
