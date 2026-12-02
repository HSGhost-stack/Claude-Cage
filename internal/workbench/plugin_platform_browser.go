package workbench

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// A credential signs in in Cage's browser inside the environment, in a
// profile of its own, and, when it is bound to a node, through its own
// namespace: the sign-in page, the token exchange, refreshes and requests
// all leave the same way. The browser side is browser-plugin.mjs, next to
// the browser that bound Claude accounts sign in with; it uses the same
// per-route proxy (/run/account-routes/<route>/browser.sock) that
// ensureAccountNetwork sets up, and changes nothing of the accounts' own.
const (
	featureBrowser     = "browser"
	platformRequestWeb = "browser"
)

// oauthCallback is what the redirect listener in the environment passed on.
type oauthCallback struct {
	Code  string `json:"code"`
	State string `json:"state"`
	Error string `json:"error"`
}

// openHostURL opens an address in the user's own browser on this computer.
func (s *Server) openHostURL(address string) error {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.openURL != nil {
		return hooks.openURL(address)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return hostOpenCommand(ctx, runtime.GOOS, address, false).Run()
}

// openCredentialBrowser opens address in the credential's own profile of
// the browser in the environment. A bound credential goes through its
// namespace, and never any other way: without namespaces it fails.
func (s *Server) openCredentialBrowser(ctx context.Context, plugin string, c pluginCredential, address string) error {
	// A new sign-in has no salt yet: it is made now, and kept with the
	// credential when it is stored.
	if c.ProfileSalt == "" {
		return pluginplatform.Fail(pluginplatform.CodeInternal, "凭据没有浏览器资料")
	}
	payload := map[string]any{"key": c.profileKey(), "url": address}
	if c.Node != "" {
		if err := s.requireNodeApproved(plugin, c.Node); err != nil {
			return err
		}
		route := pluginRouteID(plugin, c.ID)
		if err := s.prepareCredentialRoute(ctx, plugin, route, c.Node); err != nil {
			return err
		}
		payload["route"] = route
	}
	s.forgetStaleProfiles(ctx)
	// From now until the tab is open, and a while after, the agent is kept
	// away as from an open plugin tab; what it has under way ends now.
	platform := &s.pluginPlatform
	platform.pluginOpening.Add(1)
	defer func() {
		platform.pluginTabSeen.Store(time.Now().UnixNano())
		platform.pluginOpening.Add(-1)
	}()
	s.endAgentStreams()
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.browser != nil {
		return hooks.browser(payload)
	}
	s.mu.Lock()
	ready, token := s.ready, s.credentials.Token
	s.mu.Unlock()
	if !ready {
		return pluginplatform.Fail(pluginplatform.CodeEgressClosed, "环境没有在运行，无法打开环境内的浏览器")
	}
	body, _ := json.Marshal(payload)
	open, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	data, err := s.guestAPI(open, token, http.MethodPost, "/plugin-open", body)
	var tab struct {
		ID string `json:"id"`
	}
	if err != nil || json.Unmarshal(data, &tab) != nil || tab.ID == "" {
		diagnostics.Log("warn", "plugin-platform", "plugin browser open failed")
		return pluginplatform.Fail(pluginplatform.CodeInternal, "环境内的浏览器未能打开页面，请检查浏览器后重试")
	}
	return nil
}

// forgetCredentialBrowser removes the credential's browser profile. When the
// environment is not running it is noted, and removed before any browser
// of a plugin opens again, so a credential made later under the same id
// never finds the old sign-in.
func (s *Server) forgetCredentialBrowser(key string) {
	if s.forgetProfile(context.Background(), key) == nil {
		return
	}
	_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		if !containsString(data.StaleProfiles, key) {
			data.StaleProfiles = append(data.StaleProfiles, key)
		}
		return nil
	})
}

func (s *Server) forgetProfile(ctx context.Context, key string) error {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.forget != nil {
		return hooks.forget(key)
	}
	s.mu.Lock()
	ready, token := s.ready, s.credentials.Token
	s.mu.Unlock()
	if !ready {
		return errors.New("environment not running")
	}
	body, _ := json.Marshal(map[string]string{"key": key})
	forget, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := s.guestAPI(forget, token, http.MethodPost, "/plugin-forget", body)
	return err
}

func (s *Server) forgetStaleProfiles(ctx context.Context) {
	var stale []string
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		stale = append(stale, data.StaleProfiles...)
		return nil
	})
	if len(stale) == 0 {
		return
	}
	var done []string
	for _, key := range stale {
		if s.forgetProfile(ctx, key) == nil {
			done = append(done, key)
		}
	}
	_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		var kept []string
		for _, key := range data.StaleProfiles {
			if !containsString(done, key) {
				kept = append(kept, key)
			}
		}
		data.StaleProfiles = kept
		return nil
	})
}

// platformOp is a sign-in or page open under way, for one credential.
type platformOp struct {
	id     string
	cancel context.CancelFunc
}

// trackPlatformOp gives a context that ends when the plugin is uninstalled
// or the credential (id) revoked, and the function to call when done.
func (s *Server) trackPlatformOp(ctx context.Context, plugin, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	op := &platformOp{id: id, cancel: cancel}
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.ops == nil {
		p.ops = map[string]map[*platformOp]struct{}{}
	}
	if p.ops[plugin] == nil {
		p.ops[plugin] = map[*platformOp]struct{}{}
	}
	p.ops[plugin][op] = struct{}{}
	p.mu.Unlock()
	return ctx, func() {
		cancel()
		p.mu.Lock()
		delete(p.ops[plugin], op)
		p.mu.Unlock()
	}
}

// cancelPlatformOps ends what the plugin is doing for the credential id, or
// for every credential when id is empty.
func (s *Server) cancelPlatformOps(plugin, id string) {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	for op := range p.ops[plugin] {
		if id == "" || op.id == id {
			op.cancel()
		}
	}
}

// oauthCallbackListener is run in the environment, inside the credential's
// namespace when it has one: it waits on the recipe's loopback port for the
// one redirect whose state matches, answers the page, prints the code and
// state, and exits. It never sees the PKCE verifier, which stays on this
// computer with the token exchange.
const oauthCallbackListener = `import hashlib, http.server, json, sys, threading, urllib.parse
port, path, state_hash, timeout = int(sys.argv[1]), sys.argv[2], sys.argv[3], float(sys.argv[4])
class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        if url.path != path:
            self.send_error(404)
            return
        query = urllib.parse.parse_qs(url.query)
        state = query.get("state", [""])[0]
        if hashlib.sha256(state.encode()).hexdigest() != state_hash:
            self.send_error(400, "state")
            return
        body = "<!doctype html><meta charset=utf-8><title>OK</title><p>可以关闭这个页面。</p>".encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
        print("callback " + json.dumps({"code": query.get("code", [""])[0], "state": state, "error": query.get("error", [""])[0]}), flush=True)
        threading.Thread(target=server.shutdown).start()
server = http.server.HTTPServer(("127.0.0.1", port), Handler)
print("port %d" % server.server_address[1], flush=True)
timer = threading.Timer(timeout, server.shutdown)
timer.daemon = True
timer.start()
# The computer closes standard input when it gives up (and SSH closes it
# when the connection ends): the listener then stops at once, so a retry on
# a fixed port is not refused as busy.
def watch():
    sys.stdin.read()
    server.shutdown()
threading.Thread(target=watch, daemon=True).start()
server.serve_forever()
`

// startOAuthCallback starts the redirect listener for a sign-in and gives
// the port it listens on and where its one answer arrives.
func (s *Server) startOAuthCallback(ctx context.Context, route string, recipe hostbridge.OAuthRecipe, stateHash string) (int, <-chan oauthCallback, error) {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.callback != nil {
		return hooks.callback(ctx, route, recipe, stateHash)
	}
	line := "python3 -I -c " + shellQuote(oauthCallbackListener) + " " + strconv.Itoa(recipe.Redirect.Port) + " " + shellQuote(recipe.Redirect.Path) + " " +
		stateHash + " " + strconv.Itoa(int(platformLoginWait/time.Second))
	if route != "" {
		line = pluginRouteDir + "/run " + route + " -- " + line
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", line)
	in, err := cmd.StdinPipe()
	if err != nil {
		return 0, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, nil, err
	}
	// Closing standard input ends the listener in the environment; the
	// process killed on this side alone may leave it waiting there.
	stop := context.AfterFunc(ctx, func() { _ = in.Close() })
	if err := cmd.Start(); err != nil {
		return 0, nil, pluginplatform.Fail(pluginplatform.CodeInternal, "无法在环境里等待登录回调")
	}
	reader := bufio.NewReader(out)
	first, err := reader.ReadString('\n')
	port, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(first, "port ")))
	if err != nil || convErr != nil || port <= 0 {
		stop()
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, nil, pluginplatform.Fail(pluginplatform.CodeBusy, "登录回调需要的端口在环境里被占用，或无法在环境里监听")
	}
	result := make(chan oauthCallback, 1)
	go func() {
		defer func() { stop(); _ = in.Close(); _ = cmd.Wait() }()
		line, err := reader.ReadString('\n')
		var callback oauthCallback
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "callback "); err == nil && ok && json.Unmarshal([]byte(rest), &callback) == nil {
			result <- callback
		}
		close(result)
	}()
	return port, result, nil
}

func stateHash(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

func sameState(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// browserOpenURL reads the page a plugin asks to open: https to a public
// name, or a page on a port of localhost. It returns the host and port to
// approve; local is set for a local page, whose host is empty.
func browserOpenURL(raw string) (host string, port int, local bool, err error) {
	u, parseErr := url.Parse(raw)
	if parseErr == nil && u.Scheme == "http" && u.User == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1") && u.Port() != "" && len(raw) <= 8192 && !strings.ContainsAny(raw, "\r\n\t ") {
		return "", 0, true, nil
	}
	_, host, port, err = pluginplatform.CheckURL(raw)
	return host, port, false, err
}

// browserHostKey names a host the user allowed, with its port when it is
// not 443.
func browserHostKey(host string, port int) string {
	if port == 443 {
		return host
	}
	return host + ":" + strconv.Itoa(port)
}

// browserHostDeclared reports whether the plugin declares host:port: among
// its secrets' hosts, or the addresses its pages may open.
func browserHostDeclared(manifest hostbridge.Manifest, host string, port int) bool {
	if pluginplatform.AnyMatches(manifest.PlatformOf().SecretHosts(), host, port) {
		return true
	}
	if manifest.Contributes == nil {
		return false
	}
	for _, view := range manifest.Contributes.Views {
		for _, pattern := range view.OpenURLs {
			rest, ok := strings.CutPrefix(pattern, "https://")
			if !ok {
				continue
			}
			authority, _, _ := strings.Cut(rest, "/")
			name, portText, hasPort := strings.Cut(authority, ":")
			if !strings.EqualFold(name, host) {
				continue
			}
			if !hasPort && port == 443 || hasPort && (portText == "*" || portText == strconv.Itoa(port)) {
				return true
			}
		}
	}
	return false
}

func (s *Server) platformBrowser(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	var input struct {
		URL string `json:"url"`
	}
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireFeature(client, featureBrowser)
	}
	if err == nil {
		err = platformReadJSON(r, &input)
	}
	if err == nil {
		err = s.openPluginPage(r.Context(), client, id, input.URL)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, map[string]bool{"opened": true})
}

// openPluginPage opens a page an official program asks for (its sign-in,
// or its own local page) in the credential's browser. A public host the
// plugin does not declare is opened only once the user allowed it for the
// plugin, in Cage's window.
func (s *Server) openPluginPage(ctx context.Context, client *platformClient, id, address string) error {
	ctx, done := s.trackPlatformOp(ctx, client.plugin, id)
	defer done()
	host, port, local, err := browserOpenURL(address)
	if err != nil {
		return err
	}
	key := browserHostKey(host, port)
	var c *pluginCredential
	approved := false
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if found := data.find(client.plugin, id); found != nil {
			copied := *found
			c = &copied
		}
		approved = containsString(data.BrowserHosts[client.plugin], key)
		return nil
	})
	if c == nil {
		return pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
	}
	if c.ProfileSalt == "" {
		// A credential from before profiles were salted gets its salt now,
		// and the profile kept under its old name (the route's id) goes.
		s.forgetCredentialBrowser(pluginRouteID(client.plugin, id))
		c.ProfileSalt = newProfileSalt()
		_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			if found := data.find(client.plugin, id); found != nil && found.ProfileSalt == "" {
				found.ProfileSalt = c.ProfileSalt
			} else if found != nil {
				c.ProfileSalt = found.ProfileSalt
			}
			return nil
		})
	}
	// A local page is a program's own, reached inside the credential's
	// namespace; without one it would be the environment's own services.
	if local && c.Node == "" {
		return pluginplatform.Fail(pluginplatform.CodeURLNotAllowed, "只有绑定了节点的凭据可以打开本机端口上的页面；跟随环境出口时它们会是环境自己的服务")
	}
	if !local && !approved && !browserHostDeclared(client.manifest, host, port) {
		request := &platformRequest{Kind: platformRequestWeb, Plugin: client.plugin, CredentialID: id, Label: c.Label, ExtraHosts: []string{key}}
		answer, err := s.askPlatform(ctx, request, platformApprovalWait)
		if err != nil {
			return err
		}
		if !answer.Allow {
			return pluginplatform.Fail(pluginplatform.CodeUserDenied, "用户没有允许在浏览器里打开这个网站")
		}
		if err := request.checkAccepted(answer); err != nil {
			return err
		}
		_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			if data.BrowserHosts == nil {
				data.BrowserHosts = map[string][]string{}
			}
			if !containsString(data.BrowserHosts[client.plugin], key) {
				data.BrowserHosts[client.plugin] = append(data.BrowserHosts[client.plugin], key)
			}
			return nil
		})
		s.logPluginVaultUsage(pluginVaultUsage{Plugin: client.plugin, Handle: c.handle(), Action: "browser_host_approved", Host: key})
	}
	usage := pluginVaultUsage{Plugin: client.plugin, Handle: c.handle(), Action: "browser_open", Host: key, Node: c.Node}
	if local {
		usage.Host = "localhost"
	}
	if err := s.openCredentialBrowser(ctx, client.plugin, *c, address); err != nil {
		usage.Code = pluginplatform.AsError(err).Code
		s.logPluginVaultUsage(usage)
		return err
	}
	s.logPluginVaultUsage(usage)
	return nil
}
