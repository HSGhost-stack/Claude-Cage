package workbench

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Review round 4, finding A: the gate never cuts a body short. Uploads are
// passed on unread; JSON is read whole or refused whole.
func TestAgentGateNeverTruncatesBodies(t *testing.T) {
	s := testServer(t)
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) { return []byte(`{"active":"n1","tabs":[{"id":"n1"}]}`), nil }}
	big := bytes.Repeat([]byte("x"), 3<<20)
	for _, c := range []struct{ path, pattern string }{
		{"/api/input/files/terminal/t1", "POST /api/input/files/{target}/{id}"},
		{"/api/input/files/desktop/x1", "POST /api/input/files/{target}/{id}"},
		{"/api/input/files/browser/n1", "POST /api/input/files/{target}/{id}"},
		{"/api/browser/extensions/upload", "POST /api/browser/extensions/upload"},
		{"/api/browser/files/uploads/u1", "POST /api/browser/files/uploads/{id}"},
	} {
		var got int
		mux := http.NewServeMux()
		mux.HandleFunc(c.pattern, s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			got = len(data)
		}))
		r := httptest.NewRequest("POST", c.path, bytes.NewReader(big))
		r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		mux.ServeHTTP(httptest.NewRecorder(), r)
		if got != len(big) {
			t.Errorf("%s reached the handler with %d of %d bytes", c.path, got, len(big))
		}
	}
	// A large JSON body (an image as base64) arrives whole.
	image := `{"target":"browser","id":"n1","data":"` + strings.Repeat("A", 8<<20) + `"}`
	var got int
	gate := s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got = len(data)
	})
	r := httptest.NewRequest("POST", "/api/input/image", strings.NewReader(image))
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	gate(httptest.NewRecorder(), r)
	if got != len(image) {
		t.Fatalf("a JSON image reached the handler with %d of %d bytes", got, len(image))
	}
	// Above the gate's limit: refused whole, never cut.
	reached := false
	over := s.agentBrowserGate(func(http.ResponseWriter, *http.Request) { reached = true })
	r = httptest.NewRequest("POST", "/api/input/image", io.MultiReader(strings.NewReader(`{"data":"`), bytes.NewReader(bytes.Repeat([]byte("A"), agentGateJSONLimit+1))))
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	w := httptest.NewRecorder()
	over(w, r)
	if reached || w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("an oversized body: %d reached=%v", w.Code, reached)
	}
}

// Review round 4, finding E: what the user copies, hears or downloads in a
// plugin tab does not reach the agent, and its streams end when one opens.
func TestAgentClipboardSoundAndDownloadsWaitForPluginTabs(t *testing.T) {
	var open atomic.Bool
	s := testServer(t)
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) {
		if open.Load() {
			return []byte(`{"active":"n1","tabs":[{"id":"p1","plugin":true},{"id":"n1"}]}`), nil
		}
		return []byte(`{"active":"n1","tabs":[{"id":"n1"}]}`), nil
	}}
	open.Store(true)
	for _, path := range []string{"/api/clipboard", "/api/clipboard/files/c1", "/api/audio", "/api/browser/files/saved", "/api/vnc"} {
		reached := false
		gate := s.agentBrowserGate(func(http.ResponseWriter, *http.Request) { reached = true })
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		w := httptest.NewRecorder()
		gate(w, r)
		if reached || w.Code != http.StatusForbidden {
			t.Errorf("%s with a plugin tab open: %d", path, w.Code)
		}
		// The user's own window is not limited.
		reached = false
		gate(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
		if !reached {
			t.Errorf("%s refused to the user", path)
		}
	}
	// A stream opened before: it ends once a plugin tab opens.
	open.Store(false)
	s.pluginPlatform.pluginTabSeen.Store(0)
	previous := agentGateWatchInterval
	agentGateWatchInterval = 10 * time.Millisecond
	defer func() { agentGateWatchInterval = previous }()
	ended := make(chan struct{})
	gate := s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(ended)
	})
	r := httptest.NewRequest("GET", "/api/clipboard", nil)
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	returned := make(chan struct{})
	go func() { defer close(returned); gate(httptest.NewRecorder(), r) }()
	// The request returns before the setting is put back.
	defer func() { <-returned }()
	time.Sleep(30 * time.Millisecond)
	open.Store(true)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent's clipboard stream outlived a plugin tab opening")
	}
}

// Review round 4, finding D: a sign-in and a secret request racing for one
// id never overwrite each other's value.
func TestStoresRefuseAnotherKindOfCredential(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"oauth":[{"id":"vendor","title":"V",
	  "authorizeUrl":"https://example.com/a","tokenUrl":"https://example.com/t","clientId":"c","redirect":{"host":"localhost","port":0,"path":"/cb"}}]}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"A"}}`)
	before, _ := f.s.pluginSecretValue("mesh/k1")
	c := pluginCredential{Plugin: "mesh", ID: "k1", Kind: credentialOAuth, Recipe: "vendor", Hosts: []string{"example.com"}, Inject: &pluginplatform.Inject{Type: "header", Name: "A"}}
	if err := f.s.storeOAuthTokens(c, oauthTokenReply{AccessToken: "access-token-9876"}, "", false); pluginplatform.AsError(err).Code != pluginplatform.CodeConflict {
		t.Fatalf("an access token over a secret: %v", err)
	}
	if after, _ := f.s.pluginSecretValue("mesh/k1"); after != before {
		t.Fatal("the secret the user entered was overwritten")
	}
	if data := f.s.readPluginCredentials(); data.find("mesh", "k1").Kind != credentialSecret {
		t.Fatal("the kind changed")
	}
	// The other way round: a sign-in's token is not replaced by a secret.
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		data.Credentials = append(data.Credentials, pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth, Recipe: "vendor"})
		return nil
	})
	_ = f.s.account.withPluginVault(true, func(values *pluginVaultValues) error { values.Secrets["mesh/sub"] = "token-of-the-sign-in"; return nil })
	if err := f.s.storePluginSecret(pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialSecret}, "typed-secret-1234"); pluginplatform.AsError(err).Code != pluginplatform.CodeConflict {
		t.Fatalf("a secret over a sign-in: %v", err)
	}
	if value, _ := f.s.pluginSecretValue("mesh/sub"); value != "token-of-the-sign-in" {
		t.Fatalf("the sign-in's token was overwritten: %q", value)
	}
	// Another recipe under the same id: refused as well.
	c.ID, c.Recipe = "sub", "other"
	if err := f.s.storeOAuthTokens(c, oauthTokenReply{AccessToken: "other-token-1234"}, "", false); pluginplatform.AsError(err).Code != pluginplatform.CodeConflict {
		t.Fatalf("another recipe: %v", err)
	}
}
