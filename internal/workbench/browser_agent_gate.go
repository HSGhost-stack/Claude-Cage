package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

// A plugin credential's browser tab holds that credential's sign-in: the
// agent adapter, the user's own host-side automation, is kept away from
// it, deny by default. On the browser, input, file-input and screen routes
// the agent:
//   - sees plugin tabs in the tab list as placeholders only, and gets no
//     browser event stream;
//   - may not name a plugin tab, in the body (decoded the way the handlers
//     decode it: field names in any case) or in the path;
//   - may not act on the browser while a plugin tab is the active one,
//     except to open a new tab;
//   - may not, while any plugin tab is open, reach the screens (the
//     browser's, and Claude Desktop's, whose clipboard is shared), the
//     clipboard, sound or downloads, open or act on the browser's own pages
//     (settings, extensions), or change extensions; whatever of these is
//     under way ends when one opens;
//   - may not send a file to a plugin tab's file request.
// Input aimed at the desktop or a terminal, not the browser, is not held
// back. A body with a field named twice, in any case, is refused: the
// decoder would take one of them and this check might read the other.
// The page itself already protects those tabs from everyone as sign-in tabs
// (no cookies, origin and a fixed title only).

// agentGateFields are the fields that name a tab or a target, as the
// handlers' structs read them.
type agentGateFields struct {
	ID     string `json:"id"`
	Target string `json:"target"`
	Left   string `json:"left"`
	Right  string `json:"right"`
	Tab    string `json:"tab"`
	URL    string `json:"url"`
}

// agentGateTargets are the input targets that are not the browser.
var agentGateTargets = map[string]bool{"desktop": true, "terminal": true}

var errDuplicateField = errors.New("duplicate field")

// uniqueTopLevelKeys refuses an object whose top-level field names repeat,
// ignoring case, as Go's decoder matches them.
func uniqueTopLevelKeys(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	// A body that is not a JSON object (an uploaded archive, say) names no
	// fields; the path and the tabs decide for it.
	if trimmed := bytes.TrimSpace(body); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := token.(string)
		folded := strings.ToLower(key)
		if seen[folded] {
			return errDuplicateField
		}
		seen[folded] = true
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return err
		}
	}
	return nil
}

// agentGateJSONLimit is the largest JSON body the gate reads for the agent:
// above every handler's own limit (an image is base64 in JSON), so the
// gate never cuts a body short; a longer one is refused whole.
const agentGateJSONLimit = 64 << 20

// agentGateUploadRoutes carry a file as their body: the gate decides by
// path and tabs, and passes the body on untouched, never read.
func agentGateUploadRoute(path string) bool {
	return strings.HasPrefix(path, "/api/input/files/") && strings.Count(path, "/") == 5 ||
		path == "/api/browser/extensions/upload" || strings.HasPrefix(path, "/api/browser/files/uploads/")
}

// agentGateWhileAnyPluginTab are reached by the agent only while no plugin
// tab is open at all: the screens show every tab (and Claude Desktop's
// screen carries the clipboard), an extension or the browser's own pages
// may read or change every tab, and the clipboard, sound and downloads
// carry what the user does in one. Whatever of them is under way ends when
// a plugin tab opens.
func agentGateWhileAnyPluginTab(path string) bool {
	switch path {
	case "/api/vnc", "/api/vnc-credentials", "/api/claude-desktop/vnc", "/api/claude-desktop/vnc-credentials",
		"/api/clipboard", "/api/audio",
		"/api/browser/extensions", "/api/browser/extensions/upload", "/api/browser/internal-page", "/api/browser/settings",
		"/api/browser/files/saved", "/api/browser/download-retry", "/api/browser/download-discard":
		return true
	}
	return strings.HasPrefix(path, "/api/clipboard/files/") || strings.HasPrefix(path, "/api/browser/files/downloads/")
}

// browserOwnPage reports whether a tab address is one of the browser's own
// pages (its settings, extensions, Cage's settings page), not a website.
func browserOwnPage(address string) bool {
	if address == "" || address == "about:blank" {
		return false
	}
	scheme, _, found := strings.Cut(address, ":")
	scheme = strings.ToLower(scheme)
	return !found || scheme != "http" && scheme != "https"
}

const errAgentPluginTab = "这是插件凭据的登录标签，外部 Agent 不能操作"

// agentBrowserGate wraps a browser, input, clipboard, sound or screen
// handler.
func (s *Server) agentBrowserGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(jobInitiatorHeader) != jobInitiatorAgent {
			next(w, r)
			return
		}
		refuse := func(message string) { http.Error(w, message, http.StatusForbidden) }
		path := r.URL.Path
		if path == "/api/browser/events" {
			refuse("浏览器事件流不提供给外部 Agent")
			return
		}
		var fields agentGateFields
		upload := agentGateUploadRoute(path)
		if upload {
			// The target is in the path; the file passes on as it came.
			fields.Target, fields.ID = r.PathValue("target"), r.PathValue("id")
		} else if r.Body != nil && r.Method != http.MethodGet {
			body, err := io.ReadAll(io.LimitReader(r.Body, agentGateJSONLimit+1))
			if err != nil {
				http.Error(w, "读取请求失败", http.StatusBadRequest)
				return
			}
			if len(body) > agentGateJSONLimit {
				http.Error(w, "请求过大", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if len(bytes.TrimSpace(body)) > 0 {
				if uniqueTopLevelKeys(body) != nil {
					refuse("请求里有重复或只是大小写不同的字段")
					return
				}
				// The same decoding as the handlers': names match in any case.
				_ = json.Unmarshal(body, &fields)
			}
		}
		input := strings.HasPrefix(path, "/api/input")
		if input && agentGateTargets[fields.Target] {
			// Aimed at the desktop or a terminal: not the browser's business.
			// Their displays (:78 and the terminals) never show the browser,
			// and the id is read as theirs. An id that is a plugin tab's is
			// refused all the same; with no browser running there is none.
			if view, err := s.agentTabView(r.Context()); err == nil && view.plugin(fields.ID) {
				refuse(errAgentPluginTab)
				return
			}
			next(w, r)
			return
		}
		view, err := s.agentTabView(r.Context())
		if err != nil {
			http.Error(w, "无法确认浏览器标签，请稍后再试", http.StatusConflict)
			return
		}
		pluginOpen := len(view.plugins) > 0
		if r.Method == http.MethodGet && path == "/api/browser/tabs" {
			recorder := httptest.NewRecorder()
			next(recorder, r)
			for name, values := range recorder.Header() {
				w.Header()[name] = values
			}
			w.Header().Del("Content-Length")
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(placeholderPluginTabs(recorder.Body.Bytes()))
			return
		}
		if agentGateWhileAnyPluginTab(path) {
			if pluginOpen {
				refuse("有插件凭据的登录标签打开时，外部 Agent 不能取得屏幕、剪贴板、声音、下载，也不能打开浏览器设置或更改扩展")
				return
			}
			ctx, release := s.watchAgentRequest(r.Context())
			defer release()
			next(w, r.WithContext(ctx))
			return
		}
		for _, id := range []string{fields.ID, fields.Target, fields.Left, fields.Right, fields.Tab} {
			if id == "" {
				continue
			}
			if view.plugin(id) {
				refuse(errAgentPluginTab)
				return
			}
			if pluginOpen && view.internal[id] {
				refuse("有插件凭据的登录标签打开时，外部 Agent 不能操作浏览器自己的页面")
				return
			}
		}
		if pluginOpen && browserOwnPage(fields.URL) {
			refuse("有插件凭据的登录标签打开时，外部 Agent 不能打开浏览器自己的页面")
			return
		}
		if view.plugins[view.active] && path != "/api/browser/new" {
			refuse("当前是插件凭据的登录标签，外部 Agent 不能操作；请先切换到其他标签")
			return
		}
		if pluginOpen && view.internal[view.active] && path != "/api/browser/new" {
			refuse("有插件凭据的登录标签打开时，外部 Agent 不能操作浏览器自己的页面；请先切换到网页标签")
			return
		}
		next(w, r)
	}
}

// agentGateWatchInterval is how often an agent's screen, clipboard, sound
// or download checks that no plugin tab has opened since;
// agentGateReadAttempts how many reads of the tabs in a row may fail before
// it is ended all the same, and agentGateRetryDelay the pause between them.
var (
	agentGateWatchInterval = 2 * time.Second
	agentGateReadAttempts  = 3
	agentGateRetryDelay    = 150 * time.Millisecond
)

// agentStream is one agent request that a plugin tab ends.
type agentStream struct{ cancel context.CancelFunc }

// watchAgentRequest ends the request once a plugin tab opens: at once when
// the workbench opens one, and when a check finds one otherwise (the user
// may open one in the browser). release must be called when it is done.
func (s *Server) watchAgentRequest(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	stream := &agentStream{cancel: cancel}
	p := &s.pluginPlatform
	p.agentStreamsMu.Lock()
	if p.agentStreams == nil {
		p.agentStreams = map[*agentStream]struct{}{}
	}
	p.agentStreams[stream] = struct{}{}
	p.agentStreamsMu.Unlock()
	go s.endWhenPluginTabOpens(ctx, cancel)
	return ctx, func() {
		p.agentStreamsMu.Lock()
		delete(p.agentStreams, stream)
		p.agentStreamsMu.Unlock()
		cancel()
	}
}

// endAgentStreams ends every agent request that a plugin tab ends; called
// before the workbench opens one.
func (s *Server) endAgentStreams() {
	p := &s.pluginPlatform
	p.agentStreamsMu.Lock()
	defer p.agentStreamsMu.Unlock()
	for stream := range p.agentStreams {
		stream.cancel()
		delete(p.agentStreams, stream)
	}
}

// endWhenPluginTabOpens cancels an agent's request once a plugin tab opens,
// or the tabs can no longer be read, a few times in a row.
func (s *Server) endWhenPluginTabOpens(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(agentGateWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			view, err := s.agentTabView(ctx)
			if err != nil || len(view.plugins) > 0 {
				cancel()
				return
			}
		}
	}
}

type browserTabsState struct {
	Active string `json:"active"`
	Tabs   []struct {
		ID     string `json:"id"`
		Plugin bool   `json:"plugin"`
		URL    string `json:"url"`
	} `json:"tabs"`
	Uploads []struct {
		ID    string `json:"id"`
		TabID string `json:"tabId"`
		Tab   string `json:"tab"`
	} `json:"uploads"`
}

// agentTabs is what the gate knows of the browser's tabs.
type agentTabs struct {
	plugins  map[string]bool
	internal map[string]bool
	// uploads are the file requests of the pages, by request id: a file
	// sent for one goes to its tab.
	uploads map[string]string
	active  string
}

// plugin reports whether the id is a plugin tab's, or a file request of one.
func (v agentTabs) plugin(id string) bool {
	return v.plugins[id] || v.plugins[v.uploads[id]]
}

// agentTabView reads the tabs, trying again a few times when the browser
// does not answer.
func (s *Server) agentTabView(ctx context.Context) (agentTabs, error) {
	var view agentTabs
	var err error
	for attempt := 0; attempt < agentGateReadAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return view, ctx.Err()
			case <-time.After(agentGateRetryDelay):
			}
		}
		if view, err = s.readAgentTabs(ctx); err == nil {
			return view, nil
		}
		// Not running: nothing those routes serve works either, and an
		// unknown state is never taken for no plugin tab.
		if errors.Is(err, errBrowserNotReady) {
			return view, err
		}
	}
	return view, err
}

func (s *Server) readAgentTabs(ctx context.Context) (agentTabs, error) {
	var data []byte
	var err error
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.browserTabs != nil {
		data, err = hooks.browserTabs()
	} else {
		data, err = s.browserAction(ctx, "tabs", nil)
	}
	if err != nil {
		return agentTabs{}, err
	}
	var state browserTabsState
	if err := json.Unmarshal(data, &state); err != nil {
		return agentTabs{}, err
	}
	view := agentTabs{plugins: map[string]bool{}, internal: map[string]bool{}, uploads: map[string]string{}, active: state.Active}
	for _, tab := range state.Tabs {
		if tab.Plugin {
			view.plugins[tab.ID] = true
		} else if browserOwnPage(tab.URL) {
			view.internal[tab.ID] = true
		}
	}
	for _, upload := range state.Uploads {
		tab := upload.TabID
		if tab == "" {
			tab = upload.Tab
		}
		view.uploads[upload.ID] = tab
	}
	return view, nil
}

// placeholderPluginTabs keeps of each plugin tab its id and a fixed title.
// While one is open the downloads are left out, and so are the file
// requests of plugin tabs.
func placeholderPluginTabs(data []byte) []byte {
	var state map[string]any
	if json.Unmarshal(data, &state) != nil {
		return []byte(`{"tabs":[]}`)
	}
	tabs, _ := state["tabs"].([]any)
	plugins := map[any]bool{}
	for i, raw := range tabs {
		if tab, ok := raw.(map[string]any); ok && tab["plugin"] == true {
			plugins[tab["id"]] = true
			tabs[i] = map[string]any{"id": tab["id"], "plugin": true, "login": true, "title": "插件授权", "url": "", "kind": "web"}
		}
	}
	if len(plugins) > 0 {
		if _, ok := state["downloads"]; ok {
			state["downloads"] = []any{}
		}
		if uploads, ok := state["uploads"].([]any); ok {
			kept := []any{}
			for _, raw := range uploads {
				if upload, ok := raw.(map[string]any); ok && (plugins[upload["tabId"]] || plugins[upload["tab"]]) {
					continue
				}
				kept = append(kept, raw)
			}
			state["uploads"] = kept
		}
	}
	out, err := json.Marshal(state)
	if err != nil {
		return []byte(`{"tabs":[]}`)
	}
	return out
}
