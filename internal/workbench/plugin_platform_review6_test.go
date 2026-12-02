package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Review round 6, finding B: what the user copies or selects in a plugin
// tab is in the browser display's clipboard, which a page of the agent's
// could be pasted. While a plugin tab is open the agent reaches nothing of
// the browser but the tab list; the desktop and terminals stay its own.
func TestRound6NothingOfTheBrowserWhileAPluginTabIsOpen(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5Tabs)
	s := round5Server(t, &tabs)
	var reached string
	mux := round5Mux(s, &reached)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/browser/new", `{"url":"https://agent.example/paste"}`},
		{"POST", "/api/browser/navigate", `{"id":"n1","url":"https://agent.example/"}`},
		{"POST", "/api/browser/activate", `{"id":"n1"}`},
		{"POST", "/api/browser/insert-text", `{"id":"n1","text":"a"}`},
		{"POST", "/api/browser/copy-context", `{"id":"n1"}`},
		{"POST", "/api/input/text", `{"target":"browser","text":"\u0016"}`},
		{"POST", "/api/input/text", `{"text":"a"}`},
		{"POST", "/api/browser/files/uploads/u2?name=a.txt", "raw:bytes"},
		{"GET", "/api/browser/files/downloads/d1", ""},
		{"GET", "/api/claude-desktop/vnc", ""},
	} {
		reached = ""
		if w := round5Call(mux, c.method, c.path, c.body); reached != "" || w.Code != http.StatusForbidden {
			t.Errorf("%s %s %s with a plugin tab open: %d", c.method, c.path, c.body, w.Code)
		}
	}
	for _, body := range []string{`{"target":"desktop","text":"a"}`, `{"target":"terminal","id":"t1","text":"a"}`} {
		reached = ""
		if round5Call(mux, "POST", "/api/input/text", body); reached == "" {
			t.Errorf("%s refused with a plugin tab open", body)
		}
	}
	reached = ""
	if w := round5Call(mux, "GET", "/api/browser/tabs", ""); reached == "" || w.Code != 200 {
		t.Errorf("the tab list: %d", w.Code)
	}
	// The user's own window is not limited.
	reached = ""
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/browser/new", nil))
	if reached == "" {
		t.Error("the user was refused")
	}
}

// Review round 6, findings B and D: the agent is kept away from the moment
// the workbench starts opening a plugin tab (its profile, way out and
// cookies take seconds before the tab shows), and for a few seconds after
// the last one closed, while the browser display gets the shared
// clipboard back.
func TestRound6KeptAwayWhileOpeningAndJustAfter(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5NoPlugin)
	s := round5Server(t, &tabs)
	previous := agentGateAfterPluginTab
	agentGateAfterPluginTab = 150 * time.Millisecond
	defer func() { agentGateAfterPluginTab = previous }()
	var reached string
	mux := round5Mux(s, &reached)
	var during []int
	s.pluginPlatform.testHooks.browser = func(map[string]any) error {
		// The tab is not in the list yet.
		for _, path := range []string{"/api/vnc", "/api/claude-desktop/vnc", "/api/clipboard/files/c1"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
			s.agentBrowserGate(func(http.ResponseWriter, *http.Request) { reached = path })(w, r)
			during = append(during, w.Code)
		}
		reached = ""
		during = append(during, round5Call(mux, "POST", "/api/browser/new", `{"url":"https://agent.example/"}`).Code)
		return nil
	}
	if err := s.openCredentialBrowser(context.Background(), "mesh", pluginCredential{Plugin: "mesh", ID: "c", ProfileSalt: "salt"}, "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	for i, code := range during {
		if code != http.StatusForbidden {
			t.Errorf("request %d while the plugin tab was opening: %d", i, code)
		}
	}
	if reached != "" {
		t.Fatalf("%s was reached while opening", reached)
	}
	// Opened and already closed again (or not listed yet): still kept away
	// for a while.
	if w := round5Call(mux, "POST", "/api/browser/new", `{"url":"https://agent.example/"}`); w.Code != http.StatusForbidden {
		t.Fatalf("just after the plugin tab: %d", w.Code)
	}
	time.Sleep(200 * time.Millisecond)
	reached = ""
	if round5Call(mux, "POST", "/api/browser/new", `{"url":"https://agent.example/"}`); reached == "" {
		t.Fatal("still kept away long after the plugin tab")
	}
	// A plugin tab seen in the list keeps it so as well.
	tabs.Store(round5Tabs)
	round5Call(mux, "GET", "/api/browser/tabs", "")
	tabs.Store(round5NoPlugin)
	if w := round5Call(mux, "POST", "/api/browser/new", `{"url":"https://agent.example/"}`); w.Code != http.StatusForbidden {
		t.Fatalf("just after a plugin tab was listed: %d", w.Code)
	}
}

// Review round 6, finding G: the value goes only once the credential is
// gone from the file; a file that cannot be written leaves the credential
// listed with its value, and says so.
func TestRound6ValueStaysWhenTheCredentialsFileCannotBeWritten(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]}}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"A"}}`)
	f.s.pluginPlatform.testHooks.writeCredentials = func() error { return os.ErrPermission }
	err := f.s.removePluginCredential("mesh", "k1")
	f.s.pluginPlatform.testHooks.writeCredentials = nil
	if err == nil {
		t.Fatal("the removal did not say the file was not written")
	}
	data := f.s.readPluginCredentials()
	if data.find("mesh", "k1") == nil {
		t.Fatal("the credential is gone")
	}
	if value, err := f.s.pluginSecretValue("mesh/k1"); err != nil || value != testSecret {
		t.Fatalf("the value went with the file unwritten: %q %v", value, err)
	}
	if err := f.s.removePluginCredential("mesh", "k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pluginSecretValue("mesh/k1"); err == nil {
		t.Fatal("the value outlived the credential")
	}
}
