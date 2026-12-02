package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The browser with a plugin tab p1 (holding a file request u1), a website
// n1 (active, with request u2), the browser's extensions page x1, Cage's
// settings page s1, and a finished download.
const round5Tabs = `{"active":"n1","tabs":[{"id":"p1","plugin":true,"url":"https://idp.example"},{"id":"n1","url":"https://a.example/"},` +
	`{"id":"x1","url":"chrome://extensions/"},{"id":"s1","url":"cage://settings#general"}],` +
	`"downloads":[{"id":"d1","name":"api-keys.csv","state":"saved"}],` +
	`"uploads":[{"id":"u1","tabId":"p1","kind":"chooser"},{"id":"u2","tabId":"n1","kind":"chooser"}]}`

const round5NoPlugin = `{"active":"n1","tabs":[{"id":"n1","url":"https://a.example/"},{"id":"x1","url":"chrome://extensions/"}],` +
	`"downloads":[{"id":"d1","name":"report.pdf","state":"saved"}],"uploads":[{"id":"u2","tabId":"n1"}]}`

func round5Mux(s *Server, reached *string) *http.ServeMux {
	mux := http.NewServeMux()
	for _, pattern := range []string{
		"GET /api/browser/tabs", "POST /api/browser/{action}", "POST /api/input/{kind}",
		"POST /api/input/files/{target}/{id}", "POST /api/browser/files/uploads/{id}",
		"GET /api/browser/files/downloads/{id}", "GET /api/browser/files/downloads/{id}/{action}",
		"GET /api/claude-desktop/vnc", "GET /api/claude-desktop/vnc-credentials", "GET /api/clipboard/files/{id}",
	} {
		pattern := pattern
		mux.HandleFunc(pattern, s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
			*reached = pattern
			if r.URL.Path == "/api/browser/tabs" {
				data, _ := s.pluginPlatform.testHooks.browserTabs()
				_, _ = w.Write(data)
			}
		}))
	}
	return mux
}

func round5Call(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	if body != "" && !strings.HasPrefix(body, "raw:") {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func round5Server(t *testing.T, tabs *atomic.Value) *Server {
	s := testServer(t)
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) {
		return []byte(tabs.Load().(string)), nil
	}}
	return s
}

// Review round 5, finding 1: Claude Desktop's screen shares the clipboard,
// so the agent gets neither its screen nor its password while a plugin tab
// is open; the user's own window still does.
func TestRound5ClaudeDesktopScreenWaitsForPluginTabs(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5Tabs)
	s := round5Server(t, &tabs)
	var reached string
	mux := round5Mux(s, &reached)
	for _, path := range []string{"/api/claude-desktop/vnc", "/api/claude-desktop/vnc-credentials"} {
		reached = ""
		if w := round5Call(mux, "GET", path, ""); reached != "" || w.Code != http.StatusForbidden {
			t.Errorf("%s with a plugin tab open: %d", path, w.Code)
		}
		reached = ""
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
		if reached == "" {
			t.Errorf("%s refused to the user", path)
		}
	}
	tabs.Store(round5NoPlugin)
	s.pluginPlatform.pluginTabSeen.Store(0)
	reached = ""
	if round5Call(mux, "GET", "/api/claude-desktop/vnc", ""); reached == "" {
		t.Fatal("Claude Desktop's screen refused to the agent with no plugin tab")
	}
}

// Review round 5, finding 1: the agent's screens and clipboard end the
// moment the workbench opens a plugin tab, before the tab exists.
func TestRound5OpeningAPluginTabEndsAgentStreamsAtOnce(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5NoPlugin)
	s := round5Server(t, &tabs)
	previous := agentGateWatchInterval
	agentGateWatchInterval = time.Hour
	defer func() { agentGateWatchInterval = previous }()
	var ended atomic.Int32
	var started, returned sync.WaitGroup
	// The requests return before the settings are put back.
	defer returned.Wait()
	for _, path := range []string{"/api/claude-desktop/vnc", "/api/clipboard", "/api/vnc", "/api/clipboard/files/c1"} {
		started.Add(1)
		returned.Add(1)
		gate := s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
			started.Done()
			<-r.Context().Done()
			ended.Add(1)
		})
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		go func() { defer returned.Done(); gate(httptest.NewRecorder(), r) }()
	}
	started.Wait()
	var endedBeforeOpen int32 = -1
	s.pluginPlatform.testHooks.browser = func(map[string]any) error {
		time.Sleep(50 * time.Millisecond)
		endedBeforeOpen = ended.Load()
		return nil
	}
	if err := s.openCredentialBrowser(context.Background(), "mesh", pluginCredential{Plugin: "mesh", ID: "c", ProfileSalt: "salt"}, "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	if endedBeforeOpen != 4 {
		t.Fatalf("%d of 4 agent streams had ended when the plugin tab opened", endedBeforeOpen)
	}
	s.pluginPlatform.agentStreamsMu.Lock()
	left := len(s.pluginPlatform.agentStreams)
	s.pluginPlatform.agentStreamsMu.Unlock()
	if left != 0 {
		t.Fatalf("%d streams still registered", left)
	}
}

// Review round 5, finding 3: while a plugin tab is open the agent's tab
// list carries no downloads and no file request of a plugin tab, and no
// download, its file or its retry is reached.
func TestRound5DownloadsWaitForPluginTabs(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5Tabs)
	s := round5Server(t, &tabs)
	var reached string
	mux := round5Mux(s, &reached)
	list := round5Call(mux, "GET", "/api/browser/tabs", "").Body.String()
	if strings.Contains(list, "api-keys.csv") || strings.Contains(list, `"u1"`) || strings.Contains(list, "idp.example") {
		t.Fatalf("the agent's tab list: %s", list)
	}
	if !strings.Contains(list, `"u2"`) {
		t.Fatalf("a website's file request was dropped: %s", list)
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/browser/files/downloads/d1", ""},
		{"GET", "/api/browser/files/downloads/d1/content", ""},
		{"POST", "/api/browser/download-retry", `{"id":"d1"}`},
		{"POST", "/api/browser/download-discard", `{"id":"d1"}`},
	} {
		reached = ""
		if w := round5Call(mux, c.method, c.path, c.body); reached != "" || w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a plugin tab open: %d", c.method, c.path, w.Code)
		}
	}
	// With no plugin tab, downloads are the agent's as before.
	tabs.Store(round5NoPlugin)
	s.pluginPlatform.pluginTabSeen.Store(0)
	if list := round5Call(mux, "GET", "/api/browser/tabs", "").Body.String(); !strings.Contains(list, "report.pdf") {
		t.Fatalf("downloads hidden with no plugin tab: %s", list)
	}
	reached = ""
	if round5Call(mux, "GET", "/api/browser/files/downloads/d1/content", ""); reached == "" {
		t.Fatal("a download refused with no plugin tab")
	}
}

// Review round 5, finding 4: a file request is mapped to its tab: the agent
// sends no file to a plugin tab's chooser, by any route.
func TestRound5NoFileForAPluginTabsChooser(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5Tabs)
	s := round5Server(t, &tabs)
	var reached string
	mux := round5Mux(s, &reached)
	for _, c := range []struct{ path, body string }{
		{"/api/browser/files/uploads/u1?name=a.txt", "raw:file bytes"},
		{"/api/input/files/browser/u1?name=a.txt", "raw:file bytes"},
		{"/api/browser/upload-finish", `{"id":"u1"}`},
		{"/api/browser/upload-cancel", `{"id":"u1"}`},
	} {
		reached = ""
		if w := round5Call(mux, "POST", c.path, c.body); reached != "" || w.Code != http.StatusForbidden {
			t.Errorf("%s for the plugin tab's request: %d", c.path, w.Code)
		}
	}
	// Round 6: a website's request is refused too while a plugin tab is
	// open; with none open it takes the agent's file.
	reached = ""
	if round5Call(mux, "POST", "/api/browser/files/uploads/u2?name=a.txt", "raw:file bytes"); reached != "" {
		t.Fatal("a file for a website's chooser with a plugin tab open")
	}
	tabs.Store(round5NoPlugin)
	s.pluginPlatform.pluginTabSeen.Store(0)
	if round5Call(mux, "POST", "/api/browser/files/uploads/u2?name=a.txt", "raw:file bytes"); reached == "" {
		t.Fatal("a file for a website's chooser was refused")
	}
}

// Review round 5, finding 8: while a plugin tab is open the agent opens no
// browser page of its own (extensions, settings) and does not act on one
// already open; with none open it may.
func TestRound5BrowserOwnPagesWaitForPluginTabs(t *testing.T) {
	var tabs atomic.Value
	tabs.Store(round5Tabs)
	s := round5Server(t, &tabs)
	var reached string
	mux := round5Mux(s, &reached)
	for _, c := range []struct{ path, body string }{
		{"/api/browser/internal-page", `{"mode":"extensions"}`},
		{"/api/browser/internal-page", `{"mode":"permissions"}`},
		{"/api/browser/settings", `{"mode":"general"}`},
		{"/api/browser/new", `{"url":"chrome://extensions/"}`},
		{"/api/browser/new", `{"URL":"CHROME://extensions/"}`},
		{"/api/browser/navigate", `{"id":"n1","url":"chrome://settings/content"}`},
		{"/api/browser/activate", `{"id":"x1"}`},
		{"/api/browser/close", `{"id":"s1"}`},
		{"/api/input/text", `{"target":"x1","text":"a"}`},
	} {
		reached = ""
		if w := round5Call(mux, "POST", c.path, c.body); reached != "" || w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a plugin tab open: %d", c.path, c.body, w.Code)
		}
	}
	// The extensions page in front: nothing may be done in it.
	tabs.Store(strings.Replace(round5Tabs, `"active":"n1"`, `"active":"x1"`, 1))
	reached = ""
	if w := round5Call(mux, "POST", "/api/input/text", `{"target":"browser","text":"a"}`); reached != "" || w.Code != http.StatusForbidden {
		t.Errorf("typing into the extensions page in front: %d", w.Code)
	}
	// Round 6: websites are refused too while a plugin tab is open.
	reached = ""
	if round5Call(mux, "POST", "/api/browser/new", `{"url":"https://b.example/"}`); reached != "" {
		t.Error("a new website tab with a plugin tab open")
	}
	tabs.Store(round5Tabs)
	reached = ""
	if round5Call(mux, "POST", "/api/browser/navigate", `{"id":"n1","url":"https://b.example/"}`); reached != "" {
		t.Error("navigating a website tab with a plugin tab open")
	}
	tabs.Store(round5NoPlugin)
	s.pluginPlatform.pluginTabSeen.Store(0)
	for _, c := range []struct{ path, body string }{
		{"/api/browser/internal-page", `{"mode":"extensions"}`},
		{"/api/browser/activate", `{"id":"x1"}`},
	} {
		reached = ""
		if round5Call(mux, "POST", c.path, c.body); reached == "" {
			t.Errorf("%s refused with no plugin tab", c.path)
		}
	}
}

// Review round 5, finding 7: a read of the tabs that fails is tried again
// before the agent is refused or its stream ended; an environment that is
// not running is refused at once; a file archive under way ends too.
func TestRound5TabReadsAreRetried(t *testing.T) {
	var failures, reads atomic.Int32
	var notReady, alternate, pluginOpen atomic.Bool
	withPlugin := strings.Replace(round5NoPlugin, `"tabs":[`, `"tabs":[{"id":"p1","plugin":true},`, 1)
	s := testServer(t)
	// The hook is set once: the watcher reads it while the test runs.
	s.pluginPlatform.testHooks = &platformTestHooks{browserTabs: func() ([]byte, error) {
		if pluginOpen.Load() {
			return []byte(withPlugin), nil
		}
		if alternate.Load() && reads.Add(1)%2 == 1 {
			return nil, errors.New("browser busy")
		}
		if notReady.Load() {
			return nil, fmt.Errorf("read: %w", errBrowserNotReady)
		}
		if failures.Load() > 0 {
			failures.Add(-1)
			return nil, errors.New("browser busy")
		}
		return []byte(round5NoPlugin), nil
	}}
	previousDelay := agentGateRetryDelay
	agentGateRetryDelay = time.Millisecond
	defer func() { agentGateRetryDelay = previousDelay }()
	reached := false
	gate := s.agentBrowserGate(func(http.ResponseWriter, *http.Request) { reached = true })
	call := func(path string) int {
		reached = false
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		w := httptest.NewRecorder()
		gate(w, r)
		return w.Code
	}
	failures.Store(int32(agentGateReadAttempts - 1))
	if call("/api/clipboard"); !reached {
		t.Fatal("two failed reads refused the clipboard")
	}
	failures.Store(int32(agentGateReadAttempts))
	if code := call("/api/clipboard"); reached || code != http.StatusConflict {
		t.Fatalf("tabs never read: %d reached=%v", code, reached)
	}
	failures.Store(0)
	notReady.Store(true)
	if code := call("/api/audio"); reached || code != http.StatusConflict {
		t.Fatalf("with the environment not running the tabs are unknown, and refused: %d", code)
	}
	notReady.Store(false)

	previousInterval := agentGateWatchInterval
	agentGateWatchInterval = 5 * time.Millisecond
	defer func() { agentGateWatchInterval = previousInterval }()
	ended := make(chan struct{})
	stream := s.agentBrowserGate(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(ended)
	})
	r := httptest.NewRequest("GET", "/api/clipboard/files/c1", nil)
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	returned := make(chan struct{})
	go func() { defer close(returned); stream(httptest.NewRecorder(), r) }()
	// The request returns before the settings are put back.
	defer func() { <-returned }()
	// Every other read fails: never enough in a row to end the archive.
	time.Sleep(10 * time.Millisecond)
	alternate.Store(true)
	time.Sleep(100 * time.Millisecond)
	select {
	case <-ended:
		t.Fatal("a single failed read ended the agent's file archive")
	default:
	}
	alternate.Store(false)
	pluginOpen.Store(true)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent's file archive outlived a plugin tab opening")
	}
}

// Review round 5, finding 5: removing a credential takes its value under
// the credentials' lock, so one added again under the id keeps its value.
func TestRound5RemovingACredentialKeepsANewValueOfTheId(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]}}`)
	for i := 0; i < 40; i++ {
		f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"A"}}`)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = f.s.removePluginCredential("mesh", "k1") }()
		go func() {
			defer wg.Done()
			// The removal may end this request; either way the files agree.
			f.answer(platformAnswer{Allow: true, Value: testSecret})
			f.call(t, "POST", "/v1/secrets/request", `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"A"}}`, nil)
		}()
		wg.Wait()
		data := f.s.readPluginCredentials()
		listed := data.find("mesh", "k1") != nil
		value, err := f.s.pluginSecretValue("mesh/k1")
		if listed && (err != nil || value == "") {
			t.Fatalf("round %d: the credential is listed without its value (%v)", i, err)
		}
		if listed {
			_ = f.s.removePluginCredential("mesh", "k1")
		}
	}
}
