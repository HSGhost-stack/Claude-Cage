package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Review 2, finding 1: the agent adapter never reaches a plugin tab.
func TestAgentNeverReachesPluginTabs(t *testing.T) {
	s := testServer(t)
	active := "p1"
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) {
		return []byte(`{"active":"` + active + `","tabs":[{"id":"p1","plugin":true,"login":true,"url":"https://auth.vendor.com","title":"插件授权"},{"id":"n1","url":"https://example.com/x","title":"x"}]}`), nil
	}}
	reached := 0
	next := func(w http.ResponseWriter, r *http.Request) {
		reached++
		data, _ := s.pluginPlatform.testHooks.browserTabs()
		w.Write(data)
	}
	gate := s.agentBrowserGate(next)
	call := func(agent bool, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if agent {
			r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		}
		w := httptest.NewRecorder()
		gate(w, r)
		return w
	}
	w := call(true, "GET", "/api/browser/tabs", "")
	if strings.Contains(w.Body.String(), "auth.vendor.com") || !strings.Contains(w.Body.String(), `"plugin":true`) || !strings.Contains(w.Body.String(), "example.com/x") {
		t.Fatalf("tab list for the agent: %s", w.Body)
	}
	for _, c := range []struct{ path, body string }{
		{"/api/browser/cookies", `{"id":"n1","mode":"details","scope":"all"}`},
		{"/api/browser/navigate", `{"url":"https://evil.example.com/"}`},
		{"/api/browser/info", `{}`},
		{"/api/browser/internal-page", `{}`},
		{"/api/input/text", `{"text":"x"}`},
		{"/api/input", `{}`},
		{"/api/browser/clipboard", `{}`},
	} {
		if w := call(true, "POST", c.path, c.body); w.Code != http.StatusForbidden {
			t.Errorf("agent %s with a plugin tab active: %d", c.path, w.Code)
		}
	}
	if w := call(true, "GET", "/api/browser/events", ""); w.Code != http.StatusForbidden {
		t.Fatal("the agent got the event stream")
	}
	// Round 6: not even a new tab while a plugin tab is open: a page of the
	// agent's could be pasted what the user copied in the plugin tab.
	before := reached
	if w := call(true, "POST", "/api/browser/new", `{"url":"https://example.com/"}`); w.Code != http.StatusForbidden || reached != before {
		t.Fatalf("a new tab with a plugin tab open: %d", w.Code)
	}
	active = "n1"
	for _, body := range []string{`{"id":"p1"}`, `{"target":"p1"}`, `{"left":"n1","right":"p1"}`, `{"tab":"p1"}`} {
		if w := call(true, "POST", "/api/browser/activate", body); w.Code != http.StatusForbidden {
			t.Errorf("agent named the plugin tab with %s: %d", body, w.Code)
		}
	}
	if w := call(true, "POST", "/api/browser/cookies", `{"id":"n1","mode":"list"}`); w.Code != http.StatusForbidden {
		t.Fatalf("an ordinary tab with a plugin tab open (round 6: refused too): %d", w.Code)
	}
	// The user's own window is not limited.
	active = "p1"
	if w := call(false, "POST", "/api/browser/navigate", `{"url":"https://example.com/"}`); w.Code != 200 {
		t.Fatalf("the user was refused: %d", w.Code)
	}
	// Unknown state: refused, not let through.
	s.pluginPlatform.testHooks.browserTabs = func() ([]byte, error) { return nil, errBrowserNotReady }
	if w := call(true, "POST", "/api/browser/navigate", `{}`); w.Code == 200 {
		t.Fatal("the agent passed while the tabs could not be read")
	}
}

// Review 2, finding 2: PKCE cannot be turned off.
func TestPKCECannotBeTurnedOff(t *testing.T) {
	off := false
	recipe := hostbridge.OAuthRecipe{ID: "v", Title: "V", AuthorizeURL: "https://example.com/a", TokenURL: "https://example.com/t", ClientID: "c", PKCE: &off, Redirect: hostbridge.OAuthRedirect{Host: "localhost", Path: "/cb"}}
	if err := hostbridge.CheckOAuthRecipe(recipe); err == nil || !strings.Contains(err.Error(), "pkce") {
		t.Fatalf("an inline recipe without PKCE: %v", err)
	}
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]}}`)
	inline, _ := json.Marshal(recipe)
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"inline_recipe":`+string(inline)+`,"hosts":["example.com"]}`, nil); errorCode(body) != pluginplatform.CodeBadRequest || len(f.browsers) != 0 {
		t.Fatalf("signed in without PKCE: %s", body)
	}
}

// Review 2, finding 3: a node withdrawn while the user signs in stays
// withdrawn, and the code is not exchanged.
func TestNodeWithdrawnDuringSignInStaysWithdrawn(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	exchanged := 0
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanged++
		json.NewEncoder(w).Encode(map[string]any{"access_token": "a-token-123456", "refresh_token": "r-token-123456"})
	})
	node := testNodeA
	f.complete = func(address string) (oauthCallback, bool) {
		// The user takes the node back while the sign-in page is open.
		if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unapprove", Plugin: "mesh", Node: &node}); err != nil {
			t.Error(err)
		}
		u, _ := url.Parse(address)
		return oauthCallback{Code: "c", State: u.Query().Get("state")}, true
	}
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub","hosts":["example.com"],"node":"`+testNodeA+`"}`, nil); errorCode(body) != pluginplatform.CodeNodeNotApproved {
		t.Fatalf("signed in through a withdrawn node: %s", body)
	}
	if exchanged != 0 {
		t.Fatal("the code was exchanged")
	}
	if data := f.s.readPluginCredentials(); data.nodeApproved("mesh", testNodeA) || data.find("mesh", "sub") != nil {
		t.Fatal("the withdrawn approval came back, or the credential was kept")
	}
}

// Review 2, finding 4: uninstalling ends a sign-in under way, and a
// credential's profile changes with its way out.
func TestUninstallEndsSignInAndRebindStartsAFreshProfile(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	f.complete = func(string) (oauthCallback, bool) { return oauthCallback{}, false }
	f.answer(platformAnswer{Allow: true})
	done := make(chan string, 1)
	go func() {
		_, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub","hosts":["example.com"]}`, nil)
		done <- body
	}()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		opened := len(f.browsers)
		f.mu.Unlock()
		if opened > 0 {
			break
		}
	}
	f.s.forgetPluginCredentials("mesh")
	select {
	case body := <-done:
		if errorCode(body) == "" {
			t.Fatalf("the sign-in completed after uninstall: %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in kept waiting after uninstall")
	}
	g := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	g.call(t, "PUT", "/v1/credentials/cli", `{}`, nil)
	before := g.profileKey("cli")
	g.answer(platformAnswer{Allow: true})
	g.call(t, "PUT", "/v1/credentials/cli/node", `{"node":"`+testNodeA+`"}`, nil)
	if after := g.profileKey("cli"); after == before || !containsString(g.forgotten, before) {
		t.Fatalf("the profile was carried to the node: %s → %s, forgotten %q", before, after, g.forgotten)
	}
}

// Review 2, finding 7: the redirect listener ends on a wrong state only
// for that request, on its one callback, and as soon as standard input
// closes.
func TestCallbackListenerEndsWhenTheComputerGivesUp(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	sum := sha256.Sum256([]byte("good-state"))
	start := func() (*exec.Cmd, io.WriteCloser, *strings.Builder, int) {
		cmd := exec.Command(python, "-I", "-c", oauthCallbackListener, "0", "/cb", hex.EncodeToString(sum[:]), "60")
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		n, _ := out.Read(buf)
		port, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(string(buf[:n]), "port ")))
		var rest strings.Builder
		go io.Copy(&rest, out)
		return cmd, in, &rest, port
	}
	cmd, in, rest, port := start()
	if resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/cb?code=x&state=bad"); err != nil || resp.StatusCode != 400 {
		t.Fatalf("a wrong state: %v %v", resp, err)
	}
	if resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/cb?code=the-code&state=good-state"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("the callback: %v %v", resp, err)
	}
	waitExit(t, cmd)
	if !strings.Contains(rest.String(), `"code": "the-code"`) {
		t.Fatalf("printed %q", rest.String())
	}
	_ = in.Close()
	cmd, in, _, _ = start()
	_ = in.Close()
	waitExit(t, cmd)
}

func waitExit(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the listener lingered")
	}
}

// Review 2, finding 8: an answer encoded in any way is refused, and after
// a refresh neither token reaches the plugin.
func TestEncodedAnswersAndBothTokensAreKeptOut(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, oauthPlatform)
	encoding := []string{"identity", "br"}
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			json.NewEncoder(w).Encode(map[string]any{"access_token": "new-access-token-2", "refresh_token": "new-refresh-token-2", "expires_in": 3600})
			return
		}
		if r.URL.Path == "/encoded" {
			for _, value := range encoding {
				w.Header().Add("Content-Encoding", value)
			}
			w.Write([]byte("opaque"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer new-access-token-2" {
			http.Error(w, "expired", 401)
			return
		}
		w.Write([]byte("saw old-access-token-1 and new-access-token-2"))
	})
	if _, header, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/encoded", nil)); header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeUpstreamUnreachable || strings.Contains(body, "opaque") {
		t.Fatalf("identity then br was passed on: %s", body)
	}
	encoding = []string{"identity, gzip"}
	if _, header, _ := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/encoded", nil)); header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeUpstreamUnreachable {
		t.Fatal("a listed gzip was passed on")
	}
	c := pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth, Recipe: "vendor", Hosts: []string{"example.com"},
		Inject: &pluginplatform.Inject{Type: "header", Name: "Authorization", Prefix: "Bearer "}, ProfileSalt: "s"}
	if err := f.s.storeOAuthTokens(c, oauthTokenReply{AccessToken: "old-access-token-1", RefreshToken: "old-refresh-token-1", ExpiresIn: float64(3600)}, "", false); err != nil {
		t.Fatal(err)
	}
	status, _, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("sub", "GET", "https://example.com/v1", nil))
	if status != 200 || strings.Contains(body, "access-token") || body != "saw [secret:mesh/sub] and [secret:mesh/sub]" {
		t.Fatalf("after a refresh: %d %s", status, body)
	}
}

// Review 2, finding 9: changes need Cage's own window (or a desktop client
// over SSH), not just any authenticated caller.
func TestVaultChangesNeedTheTrustedWindow(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	send := func(trusted bool) int {
		r := httptest.NewRequest("POST", "/api/plugin-vault", strings.NewReader(`{"action":"revoke","handle":"mesh/k1"}`))
		r.Header.Set("Content-Type", "application/json")
		if trusted {
			r.AddCookie(&http.Cookie{Name: f.s.cookieName() + "-desktop", Value: trustedViewProof(f.s.token)})
		}
		w := httptest.NewRecorder()
		f.s.pluginVaultMutation(w, r)
		return w.Code
	}
	if code := send(false); code != http.StatusForbidden {
		t.Fatalf("an untrusted view changed the vault: %d", code)
	}
	if data := f.s.readPluginCredentials(); data.find("mesh", "k1") == nil {
		t.Fatal("revoked")
	}
	if code := send(true); code != 200 {
		t.Fatalf("the trusted window: %d", code)
	}
	r := httptest.NewRequest("POST", "/api/plugin-vault/view-request", strings.NewReader(`{"plugin":"mesh","secret":{}}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.s.pluginViewRequestSecret(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("an untrusted view opened a window: %d", w.Code)
	}
}
