package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

func gateServer(t *testing.T, state string) (*Server, func(agent bool, method, path, pattern, body string) (int, bool)) {
	t.Helper()
	s := testServer(t)
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) {
		if state == "" {
			return nil, errBrowserNotReady
		}
		return []byte(state), nil
	}}
	return s, func(agent bool, method, path, pattern, body string) (int, bool) {
		reached := false
		mux := http.NewServeMux()
		mux.HandleFunc(pattern, s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
			// The handlers' own decoding, which matches names in any case.
			var input browserInput
			if r.Method == http.MethodPost {
				readJSON(w, r, &input)
			}
			reached = true
		}))
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if agent {
			r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, reached
	}
}

// Review round 3, finding 1: names in any case, or given twice, do not get
// past the gate.
func TestAgentGateReadsFieldsAsTheHandlersDo(t *testing.T) {
	_, call := gateServer(t, `{"active":"n1","tabs":[{"id":"p1","plugin":true},{"id":"n1"}]}`)
	for _, body := range []string{
		`{"ID":"p1","url":"https://vendor.example/authorize?client_id=attacker"}`, `{"Id":"p1"}`, `{"Left":"n1","RIGHT":"p1"}`,
		`{"id":"n1","ID":"p1"}`, `{"id":"n1","id":"n1"}`, `{"TARGET":"p1"}`, `{"Tab":"p1"}`,
	} {
		if code, reached := call(true, "POST", "/api/browser/navigate", "POST /api/browser/{action}", body); code != http.StatusForbidden || reached {
			t.Errorf("%s: %d reached=%v", body, code, reached)
		}
	}
	// Round 6: an ordinary tab is refused too while a plugin tab is open;
	// with none open it is the agent's.
	if code, reached := call(true, "POST", "/api/browser/navigate", "POST /api/browser/{action}", `{"id":"n1","url":"https://example.com/"}`); code != http.StatusForbidden || reached {
		t.Fatalf("an ordinary tab with a plugin tab open: %d", code)
	}
	_, plain := gateServer(t, `{"active":"n1","tabs":[{"id":"n1"}]}`)
	if code, reached := plain(true, "POST", "/api/browser/navigate", "POST /api/browser/{action}", `{"id":"n1","url":"https://example.com/"}`); code == http.StatusForbidden || !reached {
		t.Fatalf("an ordinary tab: %d", code)
	}
	// A body that is not JSON (an uploaded archive) is judged by path and tabs.
	if code, reached := plain(true, "POST", "/api/browser/navigate", "POST /api/browser/{action}", "ZIP!"); code == http.StatusForbidden && !reached {
		t.Fatalf("a binary body was refused as a duplicate: %d", code)
	}
	// A target given twice cannot pass as the desktop's and reach the browser.
	for _, body := range []string{`{"target":"desktop","TARGET":"browser"}`, `{"Target":"terminal","target":"browser"}`} {
		if code, reached := call(true, "POST", "/api/input/text", "POST /api/input/text", body); code != http.StatusForbidden || reached {
			t.Errorf("%s: %d reached=%v", body, code, reached)
		}
	}
}

// Review round 3, finding 2: file input into a plugin tab, the screen's
// password and extensions are kept from the agent.
func TestAgentGateCoversFilesScreenAndExtensions(t *testing.T) {
	_, call := gateServer(t, `{"active":"n1","tabs":[{"id":"p1","plugin":true},{"id":"n1"}]}`)
	cases := []struct{ method, path, pattern, body string }{
		{"POST", "/api/input/files/start", "POST /api/input/files/{action}", `{"target":"browser","id":"p1"}`},
		{"POST", "/api/input/files/browser/p1", "POST /api/input/files/{target}/{id}", ``},
		{"GET", "/api/vnc-credentials", "GET /api/vnc-credentials", ``},
		{"GET", "/api/vnc", "GET /api/vnc", ``},
		{"POST", "/api/browser/extensions", "POST /api/browser/{action}", `{"id":"n1"}`},
		{"POST", "/api/browser/extensions/upload", "POST /api/browser/extensions/upload", ``},
		{"POST", "/api/vault/browser", "POST /api/vault/browser", `{"action":"fill","tab":"p1"}`},
	}
	for _, c := range cases {
		if code, reached := call(true, c.method, c.path, c.pattern, c.body); code != http.StatusForbidden || reached {
			t.Errorf("%s %s: %d reached=%v", c.method, c.path, code, reached)
		}
	}
	// Without plugin tabs, the screen and extensions are the agent's again.
	_, open := gateServer(t, `{"active":"n1","tabs":[{"id":"n1"}]}`)
	for _, c := range cases[2:6] {
		if code, reached := open(true, c.method, c.path, c.pattern, c.body); !reached {
			t.Errorf("%s %s without plugin tabs: %d", c.method, c.path, code)
		}
	}
}

// Review round 3, finding 3: input aimed at the desktop or a terminal does
// not depend on the browser.
func TestAgentDesktopInputDoesNotDependOnTheBrowser(t *testing.T) {
	_, notReady := gateServer(t, "")
	for _, body := range []string{`{"target":"desktop","id":"desktop","text":"x"}`, `{"Target":"terminal","id":"t1"}`} {
		if _, reached := notReady(true, "POST", "/api/input/text", "POST /api/input/text", body); !reached {
			t.Errorf("%s was held back with the browser not ready", body)
		}
	}
	_, pluginActive := gateServer(t, `{"active":"p1","tabs":[{"id":"p1","plugin":true}]}`)
	if _, reached := pluginActive(true, "POST", "/api/input/text", "POST /api/input/text", `{"target":"desktop","id":"desktop"}`); !reached {
		t.Fatal("desktop input was refused while a plugin tab is active")
	}
	if code, reached := pluginActive(true, "POST", "/api/input/text", "POST /api/input/text", `{"target":"browser","id":"p1"}`); code != http.StatusForbidden || reached {
		t.Fatal("browser input into the plugin tab passed")
	}
	// A plugin tab's id under another target is refused too (round 4 sweep).
	for _, body := range []string{`{"target":"desktop","id":"p1"}`, `{"target":"terminal","id":"p1"}`} {
		if code, reached := pluginActive(true, "POST", "/api/input/text", "POST /api/input/text", body); code != http.StatusForbidden || reached {
			t.Errorf("%s passed", body)
		}
	}
}

// Review round 3, findings 5 and 7: tokens are kept only for a credential
// that still exists, on the same and still-allowed node; rebinding ends a
// sign-in under way.
func TestTokensAreKeptOnlyForTheSameAllowedCredential(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error { data.approveNode("mesh", testNodeA); return nil })
	c := pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth, Recipe: "vendor", Hosts: []string{"example.com"},
		Inject: &pluginplatform.Inject{Type: "header", Name: "Authorization"}, Node: testNodeA, ProfileSalt: "s"}
	tokens := oauthTokenReply{AccessToken: "first-access-1234", RefreshToken: "first-refresh-1234"}
	if err := f.s.storeOAuthTokens(c, tokens, "", false); err != nil {
		t.Fatal(err)
	}
	// Revoked meanwhile: discarded.
	if err := f.s.removePluginCredential("mesh", "sub"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.storeOAuthTokens(c, tokens, "", true); pluginplatform.AsError(err).Code != pluginplatform.CodeNotFound {
		t.Fatalf("tokens kept for a revoked credential: %v", err)
	}
	if _, err := f.s.pluginSecretValue("mesh/sub"); err == nil {
		t.Fatal("the tokens reached the vault")
	}
	// The node withdrawn meanwhile: discarded.
	node := testNodeA
	f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unapprove", Plugin: "mesh", Node: &node})
	if err := f.s.storeOAuthTokens(c, tokens, "", false); pluginplatform.AsError(err).Code != pluginplatform.CodeNodeNotApproved {
		t.Fatalf("tokens kept through a withdrawn node: %v", err)
	}
	// Rebound while signing in again: the sign-in ends.
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		data.approveNode("mesh", testNodeA)
		data.approveNode("mesh", testNodeB)
		return nil
	})
	if err := f.s.storeOAuthTokens(c, tokens, "", false); err != nil {
		t.Fatal(err)
	}
	f.complete = func(string) (oauthCallback, bool) { return oauthCallback{}, false }
	f.answer(platformAnswer{Allow: true})
	done := make(chan string, 1)
	go func() {
		_, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub"}`, nil)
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
	f.call(t, "PUT", "/v1/credentials/sub/node", `{"node":"`+testNodeB+`"}`, nil)
	select {
	case body := <-done:
		if errorCode(body) == "" {
			t.Fatalf("the sign-in through the old node went on: %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in kept waiting after the rebind")
	}
	// And a store of tokens from the old node is refused.
	if err := f.s.storeOAuthTokens(c, tokens, "", true); pluginplatform.AsError(err).Code != pluginplatform.CodeNodeNotApproved {
		t.Fatalf("tokens from the old node were kept: %v", err)
	}
}

// Review round 3, finding 6: a credential from before salted profiles loses
// the profile kept under its old name when it gets its salt.
func TestLegacyProfileIsRemovedWhenSalted(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		data.Credentials = append(data.Credentials, pluginCredential{Plugin: "mesh", ID: "old", Kind: credentialNetwork})
		return nil
	})
	f.call(t, "POST", "/v1/credentials/old/browser", `{"url":"https://example.com/"}`, nil)
	if !slices.Contains(f.forgotten, pluginRouteID("mesh", "old")) {
		t.Fatalf("the old-named profile was kept: %q", f.forgotten)
	}
	if key := f.profileKey("old"); key == "" || key == pluginRouteID("mesh", "old") {
		t.Fatal("no salted profile")
	}
}
