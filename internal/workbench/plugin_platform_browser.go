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
	"strconv"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/hostbridge"
	"github.com/sylvinus/agent-vm/internal/pluginplatform"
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

// openCredentialBrowser opens address in the credential's own profile of
// the browser in the environment. A bound credential goes through its
// namespace, and never any other way: without namespaces it fails.
func (s *Server) openCredentialBrowser(ctx context.Context, plugin string, c pluginCredential, address string) error {
	key := pluginRouteID(plugin, c.ID)
	payload := map[string]any{"key": key, "url": address}
	if c.Node != "" {
		if err := s.requireNodeApproved(plugin, c.Node); err != nil {
			return err
		}
		if err := s.prepareCredentialRoute(ctx, plugin, key, c.Node); err != nil {
			return err
		}
		payload["route"] = key
	}
	s.forgetStaleProfiles(ctx)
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
func (s *Server) forgetCredentialBrowser(plugin, id string) {
	key := pluginRouteID(plugin, id)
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
threading.Timer(timeout, server.shutdown).start()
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
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, nil, err
	}
	if err := cmd.Start(); err != nil {
		return 0, nil, pluginplatform.Fail(pluginplatform.CodeInternal, "无法在环境里等待登录回调")
	}
	reader := bufio.NewReader(out)
	first, err := reader.ReadString('\n')
	port, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(first, "port ")))
	if err != nil || convErr != nil || port <= 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, nil, pluginplatform.Fail(pluginplatform.CodeBusy, "登录回调需要的端口在环境里被占用，或无法在环境里监听")
	}
	result := make(chan oauthCallback, 1)
	go func() {
		defer func() { _ = cmd.Wait() }()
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
// name, or a page on a port of localhost, which a bound credential reaches
// inside its namespace only. It returns the host to approve, empty for a
// local page.
func browserOpenURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "http" && u.User == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1") && u.Port() != "" && len(raw) <= 8192 && !strings.ContainsAny(raw, "\r\n\t ") {
		return "", nil
	}
	_, host, _, err := pluginplatform.CheckURL(raw)
	if err != nil {
		return "", err
	}
	return host, nil
}

// browserHostDeclared reports whether the plugin declares host: among its
// secrets' hosts, or the addresses its pages may open.
func browserHostDeclared(manifest hostbridge.Manifest, host string) bool {
	if pluginplatform.AnyMatches(manifest.PlatformOf().SecretHosts(), host, 443) {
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
			name, _, _ := strings.Cut(rest, "/")
			name, _, _ = strings.Cut(name, ":")
			if strings.EqualFold(name, host) {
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
	host, err := browserOpenURL(address)
	if err != nil {
		return err
	}
	var c *pluginCredential
	approved := false
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if found := data.find(client.plugin, id); found != nil {
			copied := *found
			c = &copied
		}
		approved = containsString(data.BrowserHosts[client.plugin], host)
		return nil
	})
	if c == nil {
		return pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
	}
	if host != "" && !approved && !browserHostDeclared(client.manifest, host) {
		request := &platformRequest{Kind: platformRequestWeb, Plugin: client.plugin, CredentialID: id, Label: c.Label, ExtraHosts: []string{host}}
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
			if !containsString(data.BrowserHosts[client.plugin], host) {
				data.BrowserHosts[client.plugin] = append(data.BrowserHosts[client.plugin], host)
			}
			return nil
		})
		s.logPluginVaultUsage(pluginVaultUsage{Plugin: client.plugin, Handle: c.handle(), Action: "browser_host_approved", Host: host})
	}
	usage := pluginVaultUsage{Plugin: client.plugin, Handle: c.handle(), Action: "browser_open", Host: host, Node: c.Node}
	if host == "" {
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
