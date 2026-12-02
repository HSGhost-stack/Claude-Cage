package workbench

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

const (
	testNodeA = "aaaaaaaaaaaaaaaaaaaaaaaa"
	testNodeB = "bbbbbbbbbbbbbbbbbbbbbbbb"
)

// platformFixture is a workbench with one plugin that declares platform,
// a fake provider behind TLS, and fake routes that record which way each
// request went.
type platformFixture struct {
	s        *Server
	manifest hostbridge.Manifest
	base     string
	token    string
	provider *httptest.Server
	mu       sync.Mutex
	asked    []platformRequest
	answers  []platformAnswer
	routes   []string
	offline  map[string]bool
	networks []string
	custom   http.Handler
	// browsers are what was opened in the environment's browser, complete
	// plays the browser finishing a sign-in, forgotten the profiles removed.
	browsers       []map[string]any
	complete       func(address string) (oauthCallback, bool)
	callbackCh     chan oauthCallback
	callbackRoutes []string
	forgotten      []string
}

func newPlatformFixture(t *testing.T, kind, platform string) *platformFixture {
	t.Helper()
	s := testServer(t)
	dir := filepath.Join(s.hostPluginDir(), "mesh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"mesh","version":"1.0.0","description":"Calls models.","engines":{"cage":">=0.2.5"},"kind":"` + kind + `","permissions":[],
  "contributes":{"mcpServers":[{"id":"mesh","command":["python3","server.py"]}],"platform":` + platform + `}}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := hostbridge.LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &platformFixture{s: s, manifest: loaded, offline: map[string]bool{}}
	f.provider = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.custom != nil {
			f.custom.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Echo-Auth", r.Header.Get("Authorization"))
		w.Header().Set("Set-Cookie", "session=1")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		io.WriteString(w, "data: query="+r.URL.RawQuery+"\n\n")
		flusher.Flush()
		io.WriteString(w, "data: body="+string(body)+"\n\n")
		flusher.Flush()
		io.WriteString(w, "data: auth="+r.Header.Get("Authorization")+"\n\n")
	}))
	t.Cleanup(f.provider.Close)
	pool := x509.NewCertPool()
	pool.AddCert(f.provider.Certificate())
	s.pluginPlatform.testHooks = &platformTestHooks{
		answer: func(request *platformRequest) (platformAnswer, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.asked = append(f.asked, *request)
			if len(f.answers) == 0 {
				return platformAnswer{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "no answer")
			}
			answer := f.answers[0]
			f.answers = f.answers[1:]
			return answer, nil
		},
		route: func(_ context.Context, node string) (platformRoute, error) {
			f.mu.Lock()
			f.routes = append(f.routes, node)
			down := f.offline[node]
			f.mu.Unlock()
			route := platformRoute{node: node, tlsConfig: &tls.Config{RootCAs: pool}}
			if down {
				return platformRoute{}, route.closed("")
			}
			route.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", f.provider.Listener.Addr().String())
			}
			return route, nil
		},
		nodes: func() ([]platformNode, error) {
			return []platformNode{{ID: testNodeA, Name: "东京 2", Region: "JP", Online: !f.offline[testNodeA]}, {ID: testNodeB, Name: "Frankfurt", Online: true, Environment: true}}, nil
		},
		network: func(_ context.Context, routeID, node string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.networks = append(f.networks, routeID+"@"+node)
			return nil
		},
		guest: func(context.Context, string) error { return nil },
		browser: func(payload map[string]any) error {
			f.mu.Lock()
			f.browsers = append(f.browsers, payload)
			complete, ch := f.complete, f.callbackCh
			f.mu.Unlock()
			if address, _ := payload["url"].(string); complete != nil && ch != nil {
				if callback, ok := complete(address); ok {
					ch <- callback
				}
			}
			return nil
		},
		callback: func(_ context.Context, route string, recipe hostbridge.OAuthRecipe, _ string) (int, <-chan oauthCallback, error) {
			ch := make(chan oauthCallback, 1)
			f.mu.Lock()
			f.callbackCh, f.callbackRoutes = ch, append(f.callbackRoutes, route)
			f.mu.Unlock()
			port := recipe.Redirect.Port
			if port == 0 {
				port = 43210
			}
			return port, ch, nil
		},
		forget: func(key string) error {
			f.mu.Lock()
			f.forgotten = append(f.forgotten, key)
			f.mu.Unlock()
			return nil
		},
	}
	env, forward, err := s.pluginPlatformEnv(loaded)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.closePluginPlatform)
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		switch name {
		case platformEnvURL:
			f.base = value
		case platformEnvToken:
			f.token = value
		}
	}
	if kind == hostbridge.KindGuest {
		// A plugin in the environment reaches the port through its socket;
		// the test talks to the port itself.
		_, addr, _ := strings.Cut(forward, ":")
		f.base = "http://" + addr
	}
	return f
}

// profileKey is the browser profile of the plugin's credential id.
func (f *platformFixture) profileKey(id string) string {
	data := f.s.readPluginCredentials()
	if c := data.find("mesh", id); c != nil {
		return c.profileKey()
	}
	return ""
}

func (f *platformFixture) answer(answers ...platformAnswer) {
	f.mu.Lock()
	f.answers = append(f.answers, answers...)
	f.mu.Unlock()
}

func (f *platformFixture) call(t *testing.T, method, path, body string, header map[string]string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.base+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.token)
	for name, value := range header {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(data)
}

func errorCode(body string) string {
	var reply struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &reply)
	return reply.Error.Code
}

func sendEnvelope(credential, method, url string, headers map[string]string) map[string]string {
	data, _ := json.Marshal(map[string]any{"credential": credential, "method": method, "url": url, "headers": headers, "timeout": 30})
	return map[string]string{pluginplatform.RequestHeader: base64.RawURLEncoding.EncodeToString(data)}
}

const testSecret = "sk-test-0123456789abcdef"

func (f *platformFixture) addSecret(t *testing.T, body string) string {
	t.Helper()
	f.answer(platformAnswer{Allow: true, Value: testSecret})
	status, _, reply := f.call(t, "POST", "/v1/secrets/request", body, nil)
	if status != 200 {
		t.Fatalf("request secret: %d %s", status, reply)
	}
	var result struct{ Handle string }
	_ = json.Unmarshal([]byte(reply), &result)
	return result.Handle
}

func TestPlatformAPIAuthenticatesEachPlugin(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	for _, token := range []string{"", "Bearer nope", "Bearer " + strings.Repeat("0", 64)} {
		req, _ := http.NewRequest("GET", f.base+"/v1/capabilities", nil)
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 || resp.Header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeUnauthorized {
			t.Fatalf("token %q: %d", token, resp.StatusCode)
		}
	}
	status, _, body := f.call(t, "GET", "/v1/capabilities", "", nil)
	var caps struct {
		API      int
		Plugin   string
		Features []string
	}
	if status != 200 || json.Unmarshal([]byte(body), &caps) != nil || caps.Plugin != "mesh" || caps.API != 1 ||
		!slices.Equal(caps.Features, []string{"secrets", "inject", "oauth", "extra_hosts", "nodes", "egress", "browser", "netns", "events"}) {
		t.Fatalf("capabilities %d %s", status, body)
	}
	if status, _, body := f.call(t, "GET", "/v1/capabilities", "", map[string]string{"Origin": "https://evil.example.com"}); status != 401 {
		t.Fatalf("a browser request was served: %d %s", status, body)
	}
	if status, _, body := f.call(t, "GET", "/v1/unknown", "", nil); status != 404 || errorCode(body) != pluginplatform.CodeNotSupported {
		t.Fatalf("unknown endpoint: %d %s", status, body)
	}
	// Release is not declared.
	if status, _, body := f.call(t, "POST", "/v1/secrets/x/release", "{}", nil); errorCode(body) != pluginplatform.CodeNotSupported {
		t.Fatalf("release without declaration: %d %s", status, body)
	}
	// A new start takes the old token back.
	old := f.token
	if _, _, err := f.s.pluginPlatformEnv(f.manifest); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := f.call(t, "GET", "/v1/capabilities", "", nil); status != 401 {
		t.Fatalf("an old token %s still works", old[:4])
	}
}

func TestGuestPluginGetsAForwardedSocket(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"egress":true}`)
	env, forward, err := f.s.pluginPlatformEnv(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	socket, addr, _ := strings.Cut(forward, ":")
	if !strings.HasPrefix(socket, "/tmp/.plugin-platform-mesh.") || !strings.HasSuffix(socket, ".sock") || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("forward %q", forward)
	}
	if !slices.Contains(env, platformEnvSocket+"="+socket) || !slices.Contains(env, platformEnvURL+"="+platformGuestHost) {
		t.Fatalf("env %q", env)
	}
	flags := guestPluginForwardFlags(forward)
	if !slices.Equal(flags, []string{"-o", "ExitOnForwardFailure=yes", "-R", forward}) {
		t.Fatalf("flags %q", flags)
	}
	if !strings.HasPrefix(socket, guestPluginSocketGlob("mesh")) {
		t.Fatal("old sockets of the plugin are not matched for removal")
	}
	// No declaration, nothing at all.
	plain := f.manifest
	plain.Contributes = &hostbridge.Contributes{MCPServers: f.manifest.Contributes.MCPServers}
	if env, forward, err := f.s.pluginPlatformEnv(plain); err != nil || env != nil || forward != "" {
		t.Fatalf("a plugin without platform got %q %q %v", env, forward, err)
	}
}

func TestSecretRequestStoresOnlyInTheVault(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com","*.fal.run"],"release":true},"egress":true}`)
	// Outside the manifest's hosts, at any depth: refused before any window.
	if status, _, body := f.call(t, "POST", "/v1/secrets/request", `{"hosts":["**.evil.com"],"inject":{"type":"header","name":"Authorization"}}`, nil); errorCode(body) != pluginplatform.CodeHostNotAllowed {
		t.Fatalf("an any-depth host outside the ceiling: %d %s", status, body)
	}
	if _, _, body := f.call(t, "POST", "/v1/secrets/request", `{"hosts":["example.com"],"inject":{"type":"header","name":"Host"}}`, nil); errorCode(body) != pluginplatform.CodeBadRequest {
		t.Fatalf("a forbidden header was accepted: %s", body)
	}
	// Cancelled.
	f.answer(platformAnswer{Allow: false})
	if _, _, body := f.call(t, "POST", "/v1/secrets/request", `{"label":"Key","hosts":["example.com"],"inject":{"type":"header","name":"Authorization","prefix":"Bearer "}}`, nil); errorCode(body) != pluginplatform.CodeUserCancelled {
		t.Fatalf("cancel: %s", body)
	}
	handle := f.addSecret(t, `{"label":"fal key","hint":"from the dashboard","hosts":["example.com"],"inject":{"type":"header","name":"Authorization","prefix":"Bearer "}}`)
	if handle != "mesh/fal-key-1" {
		t.Fatalf("handle %q", handle)
	}
	asked := f.asked[len(f.asked)-1]
	if asked.Kind != platformRequestSecret || asked.Plugin != "mesh" || asked.Hint != "from the dashboard" || !slices.Equal(asked.Hosts, []string{"example.com"}) {
		t.Fatalf("window %+v", asked)
	}
	_, _, list := f.call(t, "GET", "/v1/credentials", "", nil)
	if strings.Contains(list, testSecret) || !strings.Contains(list, `"masked":"••••cdef"`) || !strings.Contains(list, `"node_state":"environment"`) {
		t.Fatalf("list %s", list)
	}
	for _, name := range []string{pluginCredentialsFile, pluginVaultFile} {
		data, _ := os.ReadFile(filepath.Join(f.s.profile, name))
		if strings.Contains(string(data), testSecret) {
			t.Fatalf("%s holds the value in the clear", name)
		}
	}
	// Rotation keeps the hosts; changing them is refused.
	if _, _, body := f.call(t, "POST", "/v1/secrets/request", `{"id":"fal-key-1","hosts":["x.fal.run"]}`, nil); errorCode(body) != pluginplatform.CodeBadRequest {
		t.Fatalf("rotation changed hosts: %s", body)
	}
	f.answer(platformAnswer{Allow: true, Value: "sk-rotated-value-0000wxyz"})
	if status, _, body := f.call(t, "POST", "/v1/secrets/request", `{"id":"fal-key-1"}`, nil); status != 200 || !strings.Contains(body, `"created":false`) {
		t.Fatalf("rotate: %d %s", status, body)
	}
	if !f.asked[len(f.asked)-1].Rotate {
		t.Fatal("the window did not say it rotates")
	}
	// Release asks once per secret, then gives the value.
	f.answer(platformAnswer{Allow: false})
	if _, _, body := f.call(t, "POST", "/v1/secrets/fal-key-1/release", "{}", nil); errorCode(body) != pluginplatform.CodeUserDenied {
		t.Fatalf("denied release: %s", body)
	}
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/secrets/fal-key-1/release", "{}", nil); !strings.Contains(body, "sk-rotated-value-0000wxyz") {
		t.Fatalf("release: %s", body)
	}
	if !f.asked[len(f.asked)-1].GuestVisible {
		t.Fatal("the release question did not say the value becomes visible in the environment")
	}
	asks := len(f.asked)
	if _, _, body := f.call(t, "POST", "/v1/secrets/fal-key-1/release", "{}", nil); !strings.Contains(body, "sk-rotated-value-0000wxyz") || len(f.asked) != asks {
		t.Fatalf("a second release asked again: %s", body)
	}
	// Rotation takes the release back.
	f.answer(platformAnswer{Allow: true, Value: "sk-third-value-000000abcd"})
	f.call(t, "POST", "/v1/secrets/request", `{"id":"fal-key-1"}`, nil)
	if _, _, body := f.call(t, "GET", "/v1/credentials/fal-key-1", "", nil); !strings.Contains(body, `"released":false`) {
		t.Fatalf("rotation kept the release: %s", body)
	}
	// Redaction of plugin output covers it.
	if got := f.s.redactPluginOutput("the key is sk-third-value-000000abcd."); got != "the key is [secret:mesh/fal-key-1]." {
		t.Fatalf("redacted %q", got)
	}
	// Locked: nothing is read.
	f.s.account.lock()
	if _, _, body := f.call(t, "POST", "/v1/secrets/fal-key-1/release", "{}", nil); errorCode(body) != pluginplatform.CodeVaultLocked {
		t.Fatalf("locked release: %s", body)
	}
	if got := f.s.redactPluginOutput("sk-third-value-000000abcd"); got != "sk-third-value-000000abcd" {
		t.Fatal("redaction kept values in memory while locked")
	}
	f.s.account.setKey(make([]byte, 32))
	// Uninstalling forgets everything.
	f.s.forgetPluginCredentials("mesh")
	if status, _, _ := f.call(t, "GET", "/v1/credentials/fal-key-1", "", nil); status != 401 {
		t.Fatal("the token outlived the plugin")
	}
	if len(f.s.readPluginCredentials().Credentials) != 0 {
		t.Fatal("credentials kept after uninstall")
	}
}

func TestInjectSendFillsTheSecretAndStreamsRedacted(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com","api.other.com"]},"egress":true}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization","prefix":"Bearer "}}`)
	f.addSecret(t, `{"id":"q1","hosts":["example.com"],"inject":{"type":"query","name":"key"}}`)
	status, header, body := f.call(t, "POST", "/v1/http", `{"prompt":"hi"}`,
		sendEnvelope("k1", "POST", "https://example.com/v1/run?x=1", map[string]string{"Authorization": "plugin-chosen", "Accept": "text/event-stream"}))
	if status != 200 || header.Get(pluginplatform.UpstreamHeader) != "1" || header.Get("Set-Cookie") != "" {
		t.Fatalf("%d %v %s", status, header, body)
	}
	if header.Get("X-Echo-Auth") != "Bearer [secret:mesh/k1]" || strings.Contains(body, testSecret) ||
		!strings.Contains(body, "data: auth=Bearer [secret:mesh/k1]") || !strings.Contains(body, `data: body={"prompt":"hi"}`) {
		t.Fatalf("the secret was not filled in, or not redacted: %v %s", header, body)
	}
	_, _, body = f.call(t, "POST", "/v1/http", "", sendEnvelope("q1", "GET", "https://example.com/v1?key=plugin&a=1", nil))
	if !strings.Contains(body, "data: query=a=1&key=[secret:mesh/q1]") {
		t.Fatalf("query injection: %s", body)
	}
	for name, c := range map[string]struct {
		envelope map[string]string
		code     string
	}{
		"other host":      {sendEnvelope("k1", "GET", "https://api.other.com/", nil), pluginplatform.CodeHostNotAllowed},
		"subdomain":       {sendEnvelope("k1", "GET", "https://a.example.com/", nil), pluginplatform.CodeHostNotAllowed},
		"other port":      {sendEnvelope("k1", "GET", "https://example.com:8443/", nil), pluginplatform.CodeHostNotAllowed},
		"plain http":      {sendEnvelope("k1", "GET", "http://example.com/", nil), pluginplatform.CodeURLNotAllowed},
		"loopback":        {sendEnvelope("k1", "GET", "https://127.0.0.1/", nil), pluginplatform.CodeURLNotAllowed},
		"unknown secret":  {sendEnvelope("nope", "GET", "https://example.com/", nil), pluginplatform.CodeNotFound},
		"no envelope":     {nil, pluginplatform.CodeBadRequest},
		"connect method":  {sendEnvelope("k1", "CONNECT", "https://example.com/", nil), pluginplatform.CodeBadRequest},
		"userinfo in url": {sendEnvelope("k1", "GET", "https://u:p@example.com/", nil), pluginplatform.CodeURLNotAllowed},
	} {
		status, header, body := f.call(t, "POST", "/v1/http", "", c.envelope)
		if header.Get(pluginplatform.ErrorHeader) != c.code || header.Get(pluginplatform.UpstreamHeader) != "" {
			t.Errorf("%s: %d %s %s", name, status, header.Get(pluginplatform.ErrorHeader), body)
		}
	}
	// The usage log has the host, never the path, query or value.
	log, _ := os.ReadFile(filepath.Join(f.s.profile, pluginVaultUsageFile))
	if !strings.Contains(string(log), `"host":"example.com"`) || strings.Contains(string(log), "/v1/run") || strings.Contains(string(log), "x=1") || strings.Contains(string(log), testSecret) {
		t.Fatalf("usage log %s", log)
	}
	f.s.account.lock()
	if _, _, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); errorCode(body) != pluginplatform.CodeVaultLocked {
		t.Fatalf("locked: %s", body)
	}
	f.s.account.setKey(make([]byte, 32))
}

func TestNodeBindingAsksOncePerNodeAndNeverFallsBack(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	_, _, nodes := f.call(t, "GET", "/v1/nodes", "", nil)
	if !strings.Contains(nodes, `"name":"东京 2"`) || !strings.Contains(nodes, `"region":"JP"`) || strings.Contains(nodes, "192.0.2") {
		t.Fatalf("nodes %s", nodes)
	}
	if _, _, body := f.call(t, "PUT", "/v1/credentials/k1/node", `{"node":"cccccccccccccccccccccccc"}`, nil); errorCode(body) != pluginplatform.CodeNodeNotFound {
		t.Fatalf("unknown node: %s", body)
	}
	f.answer(platformAnswer{Allow: false})
	if _, _, body := f.call(t, "PUT", "/v1/credentials/k1/node", `{"node":"`+testNodeA+`"}`, nil); errorCode(body) != pluginplatform.CodeNodeNotApproved {
		t.Fatalf("denied node: %s", body)
	}
	f.answer(platformAnswer{Allow: true})
	if status, _, body := f.call(t, "PUT", "/v1/credentials/k1/node", `{"node":"`+testNodeA+`"}`, nil); status != 200 || !strings.Contains(body, `"node_state":"approved"`) {
		t.Fatalf("bind: %d %s", status, body)
	}
	if asked := f.asked[len(f.asked)-1]; asked.Kind != platformRequestNode || asked.NodeName != "东京 2" {
		t.Fatalf("question %+v", asked)
	}
	// A second credential of the same plugin on the same node: no question.
	asks := len(f.asked)
	f.call(t, "PUT", "/v1/credentials/codex-2", `{"label":"Codex 2"}`, nil)
	if status, _, body := f.call(t, "PUT", "/v1/credentials/codex-2/node", `{"node":"`+testNodeA+`"}`, nil); status != 200 || len(f.asked) != asks {
		t.Fatalf("asked again for an approved node: %d %s", status, body)
	}
	// Requests go through the node.
	f.routes = nil
	if status, _, _ := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); status != 200 || !slices.Equal(f.routes, []string{testNodeA}) {
		t.Fatalf("routes %q", f.routes)
	}
	// Offline: refused, and the environment route is never tried.
	f.offline[testNodeA] = true
	f.routes = nil
	status, header, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil))
	if status != 503 || header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeNodeOffline || !slices.Equal(f.routes, []string{testNodeA}) {
		t.Fatalf("offline: %d %s routes %q", status, body, f.routes)
	}
	f.offline[testNodeA] = false
	// The namespace prefix of a bound credential, and of one following the
	// environment.
	status, _, body = f.call(t, "POST", "/v1/credentials/codex-2/netns", "{}", nil)
	route := pluginRouteID("mesh", "codex-2")
	if status != 200 || !strings.Contains(body, `"exec":["/usr/local/lib/plugin-routes/run","`+route+`","--"]`) || !slices.Contains(f.networks, route+"@"+testNodeA) {
		t.Fatalf("netns %d %s %q", status, body, f.networks)
	}
	f.call(t, "PUT", "/v1/credentials/codex-2/node", `{"node":""}`, nil)
	if _, _, body := f.call(t, "POST", "/v1/credentials/codex-2/netns", "{}", nil); !strings.Contains(body, `"mode":"environment"`) || !strings.Contains(body, `"exec":[]`) {
		t.Fatalf("environment netns %s", body)
	}
	// The user withdraws the node: the credential is cut off, not moved.
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unapprove", Plugin: "mesh", Node: &[]string{testNodeA}[0]}); err != nil {
		t.Fatal(err)
	}
	if _, _, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); errorCode(body) != pluginplatform.CodeNodeNotApproved {
		t.Fatalf("after withdrawal: %s", body)
	}
	if _, _, body := f.call(t, "GET", "/v1/credentials/k1", "", nil); !strings.Contains(body, `"node_state":"revoked"`) {
		t.Fatalf("state after withdrawal: %s", body)
	}
}

func TestPlatformEventsReachOnlyTheirPlugin(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	req, _ := http.NewRequest("GET", f.base+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.Header)
	}
	f.s.publishPlatformEvent("other", "credential", map[string]string{"handle": "other/x", "change": "revoked"})
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "revoke", Handle: "mesh/k1"}); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(resp.Body)
	done := make(chan string, 1)
	go func() {
		var got strings.Builder
		for !strings.Contains(got.String(), "\n\n") {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			got.WriteString(line)
		}
		done <- got.String()
	}()
	select {
	case event := <-done:
		if !strings.Contains(event, "event: credential") || !strings.Contains(event, `"handle":"mesh/k1"`) || strings.Contains(event, "other/x") {
			t.Fatalf("event %q", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

func TestPluginVaultTakesOverSecretSettings(t *testing.T) {
	s := testServer(t)
	aead, err := s.account.pluginAEAD(pluginSecretsDomain)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(map[string]map[string]string{"notes": {"token": "legacy-token-value"}})
	nonce := make([]byte, aead.NonceSize())
	if err := writePrivate(filepath.Join(s.profile, pluginSecretsFile), vaultEnvelope{1, nonce, aead.Seal(nil, nonce, plain, []byte(pluginSecretsDomain))}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := s.account.withPluginSecrets(false, func(all map[string]map[string]string) error { got = all["notes"]["token"]; return nil }); err != nil {
		t.Fatal(err)
	}
	if got != "legacy-token-value" {
		t.Fatalf("migrated %q", got)
	}
	if _, err := os.Stat(filepath.Join(s.profile, pluginSecretsFile)); err != nil {
		t.Fatal("the migration removed the old file, which a downgrade still reads")
	}
	data, err := os.ReadFile(filepath.Join(s.profile, pluginVaultFile))
	if err != nil || strings.Contains(string(data), "legacy-token-value") {
		t.Fatalf("vault: %v", err)
	}
	got = ""
	_ = s.account.withPluginSecrets(false, func(all map[string]map[string]string) error { got = all["notes"]["token"]; return nil })
	if got != "legacy-token-value" {
		t.Fatal("the value did not survive in the vault")
	}
	// A vault from another key is refused and left alone.
	s.account.setKey(append(make([]byte, 31), 1))
	if err := s.account.withPluginSecrets(true, func(map[string]map[string]string) error { return nil }); err == nil {
		t.Fatal("a vault sealed with another key was opened")
	}
	if after, _ := os.ReadFile(filepath.Join(s.profile, pluginVaultFile)); string(after) != string(data) {
		t.Fatal("a vault that could not be opened was changed")
	}
}

func TestPluginVaultPageAnswersAndRefusesTheAgent(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	// The page itself: a real question waits for the answer.
	f.s.pluginPlatform.testHooks.answer = nil
	result := make(chan error, 1)
	go func() {
		_, err := f.s.requestPluginSecret(context.Background(), "mesh", f.manifest, platformSecretInput{Label: "Key", Hosts: []string{"example.com"}, Inject: &pluginplatform.Inject{Type: "header", Name: "X-Key"}})
		result <- err
	}()
	var pending []platformRequest
	for deadline := time.Now().Add(5 * time.Second); len(pending) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		pending = f.s.pendingPlatformRequests()
	}
	if len(pending) != 1 || pending[0].InjectText != "请求头 X-Key" {
		t.Fatalf("pending %+v", pending)
	}
	body := `{"action":"answer","request":"` + pending[0].ID + `","allow":true,"value":"page-entered-value-1234"}`
	req := httptest.NewRequest("POST", "/api/plugin-vault", strings.NewReader(body))
	req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.s.pluginVaultMutation(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("the agent answered a plugin's question: %d", w.Code)
	}
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "answer", Request: pending[0].ID, Allow: true, Value: "bad\nvalue"}); err == nil {
		t.Fatal("a value with a line break was accepted")
	}
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "answer", Request: pending[0].ID, Allow: true, Value: "page-entered-value-1234"}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	f.s.pluginVaultList(w, httptest.NewRequest("GET", "/api/plugin-vault", nil))
	if strings.Contains(w.Body.String(), "page-entered-value-1234") || !strings.Contains(w.Body.String(), `"handle":"mesh/key-1"`) {
		t.Fatalf("page view %s", w.Body.String())
	}
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "revoke", Handle: "mesh/key-1"}); err != nil {
		t.Fatal(err)
	}
	if v, err := f.s.pluginSecretValue("mesh/key-1"); err == nil || v != "" {
		t.Fatal("a revoked value is still in the vault")
	}
}

func TestPluginRouteHelper(t *testing.T) {
	script, digest := pluginRouteHelperScript()
	for _, want := range []string{"sudo -n install -D -o root -g root -m 0755 /dev/stdin \"$dir/run\"", "\"$dir/restore.py\"", digest, pluginRouteDir} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q", want)
		}
	}
	if pluginRouteID("mesh", "a") == pluginRouteID("mesh", "b") || len(pluginRouteID("mesh", "a")) != 24 || !validClaudeID(pluginRouteID("mesh", "a")) {
		t.Fatal("route ids")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	run := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(run, []byte(pluginRouteRun), 0o700); err != nil {
		t.Fatal(err)
	}
	// Bad use never reaches sudo; a route that is not ready is told apart.
	for args, code := range map[string]int{"": 2, "nothex -- true": 2, "aaaaaaaaaaaaaaaaaaaaaaaa true": 2, "aaaaaaaaaaaaaaaaaaaaaaaa --": 2, "0123456789abcdef01234567 -- true": 75} {
		cmd := exec.Command("bash", append([]string{run}, strings.Fields(args)...)...)
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != code {
			t.Errorf("run %q: %v, want exit %d", args, err, code)
		}
	}
}
