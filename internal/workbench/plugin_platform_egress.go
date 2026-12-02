package workbench

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// The netns helper: run (as the caller) hands the caller's environment and
// folder to enter (as root, through sudo), which enters the credential's
// namespace and a private mount namespace; inside masks the resolver
// sockets, drops back to the caller and restore.py puts the environment
// back and runs the program. The namespace is the one ensureAccountNetwork
// makes for Claude accounts, used unchanged under an id of its own.
var (
	//go:embed plugin-route/run.sh
	pluginRouteRun string
	//go:embed plugin-route/enter.sh
	pluginRouteEnter string
	//go:embed plugin-route/inside.sh
	pluginRouteInside string
	//go:embed plugin-route/restore.py
	pluginRouteRestore string
)

const pluginRouteDir = "/usr/local/lib/plugin-routes"

// pluginRouteID is the 24 hex characters naming a credential's namespace,
// net-<id>. It cannot collide with an account's id, which is random.
func pluginRouteID(plugin, id string) string {
	sum := sha256.Sum256([]byte("Cage plugin route\x00" + plugin + "\x00" + id))
	return hex.EncodeToString(sum[:])[:24]
}

// platformTestHooks stand in for what needs a running environment.
type platformTestHooks struct {
	// writeCredentials fails writing plugin-credentials.json when it errs.
	writeCredentials func() error
	answer           func(*platformRequest) (platformAnswer, error)
	route            func(ctx context.Context, node string) (platformRoute, error)
	nodes            func() ([]platformNode, error)
	network          func(ctx context.Context, routeID, node string) error
	guest            func(ctx context.Context, script string) error
	// noNetns says the environment cannot make namespaces.
	noNetns bool
	// browser stands in for the in-environment browser, callback for the
	// sign-in redirect listener there, forget for forgetting a profile.
	browser  func(payload map[string]any) error
	callback func(ctx context.Context, route string, recipe hostbridge.OAuthRecipe, stateHash string) (int, <-chan oauthCallback, error)
	forget   func(key string) error
	// browserTabs stands in for the browser's tab list; openURL for the
	// user's own browser.
	browserTabs func() ([]byte, error)
	openURL     func(address string) error
}

type platformNode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Region      string `json:"region"`
	Online      bool   `json:"online"`
	Environment bool   `json:"environment"`
}

// platformNodeList lists the proxy nodes: name, region and state only.
func (s *Server) platformNodeList(ctx context.Context) ([]platformNode, error) {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.nodes != nil {
		return hooks.nodes()
	}
	store, err := managedproxy.Load(s.profile)
	if err != nil {
		return nil, pluginplatform.Fail(pluginplatform.CodeInternal, "无法读取代理节点")
	}
	running := managedproxy.Running(ctx, s.profile, store)
	blocked := store.BlockedNodes()
	nodes := []platformNode{}
	for _, source := range store.Sources {
		for _, node := range source.Nodes {
			if !validClaudeID(node.ID) || blocked[node.ID] != "" {
				continue
			}
			location, _ := cage.LoadNodeLocation(s.profile, node.ID)
			nodes = append(nodes, platformNode{ID: node.ID, Name: node.Name, Region: location.CountryCode,
				Online: running && s.platformNodeHealthy(node.ID), Environment: node.ID == store.Selected})
		}
	}
	return nodes, nil
}

func (s *Server) platformNodeName(id string) (string, error) {
	nodes, err := s.platformNodeList(context.Background())
	if err != nil {
		return "", err
	}
	for _, node := range nodes {
		if node.ID == id {
			return node.Name, nil
		}
	}
	return "", pluginplatform.Fail(pluginplatform.CodeNodeNotFound, "没有这个代理节点")
}

// platformNodeHealthy is the last known state; a node never checked, or
// checked long ago, counts as up until a check says otherwise.
func (s *Server) platformNodeHealthy(node string) bool {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	health, known := p.health[node]
	return !known || health.online || time.Since(health.checked) > platformHealthStaleAfter
}

// recordPlatformNodeHealth notes what a use or a check of a node showed,
// and tells the plugins bound to it when it changed.
func (s *Server) recordPlatformNodeHealth(node string, online bool) {
	if node == "" {
		return
	}
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.health == nil {
		p.health = map[string]platformNodeHealth{}
	}
	previous, known := p.health[node]
	p.health[node] = platformNodeHealth{online: online, checked: time.Now()}
	p.mu.Unlock()
	if known && previous.online == online || !known && online {
		return
	}
	var plugins []string
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		for _, c := range data.Credentials {
			if c.Node == node && !containsString(plugins, c.Plugin) {
				plugins = append(plugins, c.Plugin)
			}
		}
		return nil
	})
	for _, plugin := range plugins {
		s.publishPlatformEvent(plugin, "node", map[string]any{"node": node, "online": online})
	}
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// checkPlatformNode asks the node to resolve a name, which goes through its
// own exit check.
func (s *Server) checkPlatformNode(ctx context.Context, node string) bool {
	ctx, cancel := context.WithTimeout(ctx, platformNodeCheckDeadline)
	defer cancel()
	route, err := s.platformRouteFor(ctx, node)
	online := err == nil
	if online && route.dial == nil {
		_, err = route.resolve(ctx, "www.gstatic.com")
		online = err == nil
	}
	s.recordPlatformNodeHealth(node, online)
	return online
}

func (s *Server) platformNodes(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	if err := s.requireFeature(client, featureNodes); err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	if r.URL.Query().Get("check") == "1" {
		nodes, err := s.platformNodeList(r.Context())
		if err == nil {
			var wg sync.WaitGroup
			for _, node := range nodes {
				wg.Add(1)
				go func() { defer wg.Done(); s.checkPlatformNode(r.Context(), node.ID) }()
			}
			wg.Wait()
		}
	}
	nodes, err := s.platformNodeList(r.Context())
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, map[string]any{"nodes": nodes})
}

func (s *Server) platformBindNode(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	var input struct {
		Node *string `json:"node"`
	}
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireFeature(client, featureEgress)
	}
	if err == nil {
		err = platformReadJSON(r, &input)
	}
	if err == nil && input.Node == nil {
		err = pluginplatform.Fail(pluginplatform.CodeBadRequest, "缺少 node")
	}
	var view platformCredentialView
	if err == nil {
		view, err = s.bindPluginCredential(r.Context(), client.plugin, id, *input.Node, false)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, view)
}

// bindPluginCredential binds a credential to a node, or (node empty) back to
// the environment egress. The first time the plugin uses a node the user is
// asked, unless byUser: the user chose it on the 「密钥」 page.
func (s *Server) bindPluginCredential(ctx context.Context, plugin, id, node string, byUser bool) (platformCredentialView, error) {
	var view platformCredentialView
	var found, approved bool
	var previous, staleProfile string
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if c := data.find(plugin, id); c != nil {
			found, previous = true, c.Node
		}
		approved = node == "" || data.nodeApproved(plugin, node)
		return nil
	})
	if !found {
		return view, pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
	}
	if node != "" {
		if !validClaudeID(node) {
			return view, pluginplatform.Fail(pluginplatform.CodeNodeNotFound, "没有这个代理节点")
		}
		name, err := s.platformNodeName(node)
		if err != nil {
			return view, err
		}
		if !approved && !byUser {
			answer, err := s.askPlatform(ctx, &platformRequest{Kind: platformRequestNode, Plugin: plugin, CredentialID: id, Node: node, NodeName: name, NodeNeedsApproval: true}, platformApprovalWait)
			if err != nil {
				return view, err
			}
			if !answer.Allow {
				return view, pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "用户没有允许这个插件使用这个节点")
			}
		}
	}
	err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		c := data.find(plugin, id)
		if c == nil {
			return pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
		}
		c.Node = node
		if node != "" {
			data.approveNode(plugin, node)
		}
		// Another way out starts another browser profile: a session made
		// through one exit is never replayed through another.
		if previous != node {
			staleProfile = c.profileKey()
			c.ProfileSalt = newProfileSalt()
		}
		view = credentialView(*c, data)
		return nil
	})
	if err != nil {
		return view, err
	}
	if previous != node {
		// A sign-in or page under way used the old way out: it ends, and
		// its tokens would not be stored anyway.
		s.cancelPlatformOps(plugin, id)
	}
	if staleProfile != "" {
		s.forgetCredentialBrowser(staleProfile)
	}
	if previous != node {
		s.rerouteCredential(ctx, plugin, id, node)
		s.publishPlatformEvent(plugin, "credential", map[string]string{"handle": pluginplatform.Handle(plugin, id), "change": "rebound"})
	}
	return view, nil
}

// rerouteCredential moves a running namespace to its new node: the old
// uplink closes first, so nothing in it goes out the old way, and no uplink
// to the environment egress is ever made.
func (s *Server) rerouteCredential(ctx context.Context, plugin, id, node string) {
	routeID := pluginRouteID(plugin, id)
	m := &s.accountNetworks
	m.mu.Lock()
	_, linked := m.links[routeID]
	m.mu.Unlock()
	if !linked {
		return
	}
	s.stopAccountNetworkLink(routeID)
	if node != "" {
		if err := s.preparePluginNetwork(ctx, routeID, node); err != nil {
			diagnostics.Log("warn", "plugin-platform", "reroute failed")
		}
	}
}

func (s *Server) preparePluginNetwork(ctx context.Context, routeID, node string) error {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.network != nil {
		return hooks.network(ctx, routeID, node)
	}
	return s.ensureAccountNetwork(ctx, routeID, node)
}

// platformNetnsSupported reports whether namespaces can be made: the same
// condition as for Claude accounts with their own egress.
func (s *Server) platformNetnsSupported() bool {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && (hooks.network != nil || hooks.noNetns) {
		return !hooks.noNetns
	}
	return s.accountDesktopsSupported()
}

func (s *Server) platformNetns(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireFeature(client, featureNetns)
	}
	if err == nil {
		var empty struct{}
		err = platformReadJSON(r, &empty)
	}
	var result map[string]any
	if err == nil {
		result, err = s.pluginNetns(r.Context(), client.plugin, id)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, result)
}

func (s *Server) pluginNetns(ctx context.Context, plugin, id string) (map[string]any, error) {
	var node string
	var found, approved bool
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if c := data.find(plugin, id); c != nil {
			found, node = true, c.Node
			approved = node == "" || data.nodeApproved(plugin, node)
		}
		return nil
	})
	handle := pluginplatform.Handle(plugin, id)
	switch {
	case !found:
		return nil, pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
	case node == "":
		return map[string]any{"mode": "environment", "node": "", "exec": []string{}}, nil
	case !approved:
		return nil, pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "用户还没有允许这个插件使用这个节点")
	}
	routeID := pluginRouteID(plugin, id)
	usage := pluginVaultUsage{Plugin: plugin, Handle: handle, Action: "netns", Node: node}
	if err := s.prepareCredentialRoute(ctx, plugin, routeID, node); err != nil {
		usage.Code = pluginplatform.AsError(err).Code
		s.logPluginVaultUsage(usage)
		return nil, err
	}
	s.logPluginVaultUsage(usage)
	return map[string]any{"mode": "node", "node": node, "exec": []string{pluginRouteDir + "/run", routeID, "--"}}, nil
}

// prepareCredentialRoute makes the credential's namespace on its node and
// the helper that runs programs in it. One preparation per plugin at a
// time, and none for a node that just failed: preparing shares a lock with
// Claude accounts' networks.
func (s *Server) prepareCredentialRoute(ctx context.Context, plugin, routeID, node string) error {
	if !s.platformNetnsSupported() {
		return pluginplatform.Fail(pluginplatform.CodeNotSupported, "这个凭据绑定了节点，但当前环境不能建立专属网络；不会改用其他出口")
	}
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.netnsBusy == nil {
		p.netnsBusy, p.nodeFailures = map[string]bool{}, map[string]time.Time{}
	}
	if p.netnsBusy[plugin] {
		p.mu.Unlock()
		return pluginplatform.Fail(pluginplatform.CodeBusy, "这个插件正在准备另一个专属网络，请稍后再试")
	}
	if failed, ok := p.nodeFailures[node]; ok && time.Since(failed) < platformNodeRetryAfter {
		p.mu.Unlock()
		return pluginplatform.Fail(pluginplatform.CodeNodeOffline, "节点刚刚启动失败，稍后再试；已阻止回落到环境出口")
	}
	p.netnsBusy[plugin] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.netnsBusy, plugin)
		p.mu.Unlock()
	}()
	err := s.preparePluginNetwork(ctx, routeID, node)
	p.mu.Lock()
	if err != nil && !errors.Is(err, errUnsupportedAccountNetwork) {
		p.nodeFailures[node] = time.Now()
	} else if err == nil {
		delete(p.nodeFailures, node)
	}
	p.mu.Unlock()
	if err == nil {
		err = s.installPluginRouteHelper(ctx)
	}
	if err == nil {
		return nil
	}
	var failure *pluginplatform.Error
	switch {
	case errors.As(err, &failure):
	case errors.Is(err, errUnsupportedAccountNetwork):
		failure = pluginplatform.Fail(pluginplatform.CodeNotSupported, "当前环境不支持专属网络")
	case errors.Is(err, errAccountRouteFailed):
		s.recordPlatformNodeHealth(node, false)
		failure = pluginplatform.Fail(pluginplatform.CodeNodeOffline, err.Error())
	default:
		failure = pluginplatform.Fail(pluginplatform.CodeNetnsFailed, "专属网络启动失败，已阻止回落到环境出口")
	}
	return failure
}

// pluginRouteHelperScript installs the helper when it differs from the one
// there. The files travel inside the script, base64 encoded.
func pluginRouteHelperScript() (script, digest string) {
	files := []struct{ name, content string }{{"run", pluginRouteRun}, {"enter", pluginRouteEnter}, {"inside", pluginRouteInside}, {"restore.py", pluginRouteRestore}}
	sum := sha256.New()
	var b strings.Builder
	for _, file := range files {
		sum.Write([]byte(file.name + "\x00" + file.content + "\x00"))
	}
	digest = hex.EncodeToString(sum.Sum(nil))[:32]
	fmt.Fprintf(&b, "set -eu\ndir=%s\nif [ \"$(cat \"$dir/.digest\" 2>/dev/null)\" = %s ]; then exit 0; fi\n", pluginRouteDir, digest)
	for _, file := range files {
		fmt.Fprintf(&b, "printf %%s %s | base64 -d | sudo -n install -D -o root -g root -m 0755 /dev/stdin \"$dir/%s\"\n", base64.StdEncoding.EncodeToString([]byte(file.content)), file.name)
	}
	fmt.Fprintf(&b, "printf %%s %s | sudo -n tee \"$dir/.digest\" >/dev/null\n", digest)
	return b.String(), digest
}

// installPluginRouteHelper makes sure the helper is in place. It asks the
// environment every time, since a rebuilt environment has lost it; the
// script itself returns at once when the installed digest matches.
func (s *Server) installPluginRouteHelper(ctx context.Context) error {
	script, _ := pluginRouteHelperScript()
	p := &s.pluginPlatform
	var err error
	if hooks := p.testHooks; hooks != nil && hooks.guest != nil {
		err = hooks.guest(ctx, script)
	} else {
		_, err = s.guest(ctx, script)
	}
	if err != nil {
		diagnostics.Log("warn", "plugin-platform", "route helper install failed")
		return pluginplatform.Fail(pluginplatform.CodeNetnsFailed, "无法在环境里安装专属网络的启动程序")
	}
	return nil
}

// platformSubscriber is one open event stream.
type platformSubscriber struct {
	plugin string
	events chan []byte
	done   chan struct{}
	once   sync.Once
}

func (sub *platformSubscriber) close() { sub.once.Do(func() { close(sub.done) }) }

// publishPlatformEvent sends an event to the plugin's open streams. A
// stream that cannot keep up loses events rather than holding others up.
func (s *Server) publishPlatformEvent(plugin, event string, data any) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return
	}
	frame := []byte("event: " + event + "\ndata: " + string(encoded) + "\n\n")
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	for sub := range p.subscribers {
		if sub.plugin != plugin {
			continue
		}
		select {
		case sub.events <- frame:
		default:
		}
	}
}

func (s *Server) platformEvents(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	if err := s.requireFeature(client, featureEvents); err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	sub := &platformSubscriber{plugin: client.plugin, events: make(chan []byte, 64), done: make(chan struct{})}
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.subscribers == nil {
		p.subscribers = map[*platformSubscriber]struct{}{}
	}
	p.subscribers[sub] = struct{}{}
	startMonitor := !p.monitoring
	p.monitoring = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.subscribers, sub)
		p.mu.Unlock()
	}()
	if startMonitor {
		go s.monitorPlatformNodes()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	_, unlocked := s.account.access()
	ticker := time.NewTicker(platformEventKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.done:
			return
		case frame := <-sub.events:
			if _, err := w.Write(frame); err != nil {
				return
			}
		case <-ticker.C:
			frame := []byte(": keep-alive\n\n")
			if _, now := s.account.access(); now != unlocked {
				unlocked = now
				frame = fmt.Appendf(nil, "event: lock\ndata: {\"locked\":%t}\n\n", !now)
			}
			if _, err := w.Write(frame); err != nil {
				return
			}
		}
		_ = controller.Flush()
	}
}

// monitorPlatformNodes checks, while any event stream is open, the nodes
// that the streams' plugins have credentials bound to.
func (s *Server) monitorPlatformNodes() {
	ticker := time.NewTicker(platformCheckInterval)
	defer ticker.Stop()
	life := s.lifetimeContext()
	for {
		select {
		case <-life.Done():
			return
		case <-ticker.C:
		}
		p := &s.pluginPlatform
		p.mu.Lock()
		plugins := map[string]bool{}
		for sub := range p.subscribers {
			plugins[sub.plugin] = true
		}
		if len(plugins) == 0 {
			p.monitoring = false
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		nodes := map[string]bool{}
		_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
			for _, c := range data.Credentials {
				if plugins[c.Plugin] && c.Node != "" && data.nodeApproved(c.Plugin, c.Node) {
					nodes[c.Node] = true
				}
			}
			return nil
		})
		for node := range nodes {
			s.checkPlatformNode(life, node)
		}
	}
}
