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
//   - may not change extensions, nor get the screen's password, while any
//     plugin tab is open.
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
// tab is open at all: the screen shows every tab, an extension may read
// every tab, and the clipboard, sound and downloads carry what the user
// does in one. Streams among them end when a plugin tab opens.
func agentGateWhileAnyPluginTab(path string) (refused, stream bool) {
	switch {
	case path == "/api/vnc", path == "/api/clipboard", path == "/api/audio":
		return true, true
	case path == "/api/vnc-credentials", path == "/api/browser/extensions", path == "/api/browser/extensions/upload",
		path == "/api/browser/files/saved", strings.HasPrefix(path, "/api/clipboard/files/"):
		return true, false
	}
	return false, false
}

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
			if plugins, _, err := s.pluginBrowserTabs(r.Context()); err == nil && plugins[fields.ID] {
				refuse("这是插件凭据的登录标签，外部 Agent 不能操作")
				return
			}
			next(w, r)
			return
		}
		plugins, active, err := s.pluginBrowserTabs(r.Context())
		if err != nil {
			http.Error(w, "无法确认浏览器标签，请稍后再试", http.StatusConflict)
			return
		}
		if r.Method == http.MethodGet && path == "/api/browser/tabs" {
			recorder := httptest.NewRecorder()
			next(recorder, r)
			for name, values := range recorder.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(placeholderPluginTabs(recorder.Body.Bytes()))
			return
		}
		if refused, stream := agentGateWhileAnyPluginTab(path); refused {
			if len(plugins) > 0 {
				refuse("有插件凭据的登录标签打开时，外部 Agent 不能取得屏幕、剪贴板、声音、下载或更改浏览器扩展")
				return
			}
			if stream {
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				go s.endWhenPluginTabOpens(ctx, cancel)
				r = r.WithContext(ctx)
			}
			next(w, r)
			return
		}
		for _, id := range []string{fields.ID, fields.Target, fields.Left, fields.Right, fields.Tab} {
			if id != "" && plugins[id] {
				refuse("这是插件凭据的登录标签，外部 Agent 不能操作")
				return
			}
		}
		if plugins[active] && path != "/api/browser/new" {
			refuse("当前是插件凭据的登录标签，外部 Agent 不能操作；请先切换到其他标签")
			return
		}
		next(w, r)
	}
}

// agentGateWatchInterval is how often an agent's screen, clipboard or
// sound stream checks that no plugin tab has opened since.
var agentGateWatchInterval = 2 * time.Second

// endWhenPluginTabOpens cancels an agent's stream once a plugin tab opens,
// or the tabs can no longer be read.
func (s *Server) endWhenPluginTabOpens(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(agentGateWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			plugins, _, err := s.pluginBrowserTabs(ctx)
			if err != nil || len(plugins) > 0 {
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
	} `json:"tabs"`
}

// pluginBrowserTabs are the ids of plugin tabs and the active tab.
func (s *Server) pluginBrowserTabs(ctx context.Context) (map[string]bool, string, error) {
	var data []byte
	var err error
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.browserTabs != nil {
		data, err = hooks.browserTabs()
	} else {
		data, err = s.browserAction(ctx, "tabs", nil)
	}
	if err != nil {
		return nil, "", err
	}
	var state browserTabsState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, "", err
	}
	plugins := map[string]bool{}
	for _, tab := range state.Tabs {
		if tab.Plugin {
			plugins[tab.ID] = true
		}
	}
	return plugins, state.Active, nil
}

// placeholderPluginTabs keeps of each plugin tab its id and a fixed title.
func placeholderPluginTabs(data []byte) []byte {
	var state map[string]any
	if json.Unmarshal(data, &state) != nil {
		return []byte(`{"tabs":[]}`)
	}
	tabs, _ := state["tabs"].([]any)
	for i, raw := range tabs {
		if tab, ok := raw.(map[string]any); ok && tab["plugin"] == true {
			tabs[i] = map[string]any{"id": tab["id"], "plugin": true, "login": true, "title": "插件授权", "url": "", "kind": "web"}
		}
	}
	out, err := json.Marshal(state)
	if err != nil {
		return []byte(`{"tabs":[]}`)
	}
	return out
}
