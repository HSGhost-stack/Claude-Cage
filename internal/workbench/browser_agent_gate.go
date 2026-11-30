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

// agentBrowserGate wraps a browser, input or screen handler.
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
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		var fields agentGateFields
		if len(bytes.TrimSpace(body)) > 0 {
			if uniqueTopLevelKeys(body) != nil {
				refuse("请求里有重复或只是大小写不同的字段")
				return
			}
			// The same decoding as the handlers': names match in any case.
			_ = json.Unmarshal(body, &fields)
		}
		// File uploads name their target in the path.
		if target := r.PathValue("target"); target != "" {
			fields.Target, fields.ID = target, r.PathValue("id")
		}
		input := strings.HasPrefix(path, "/api/input")
		if input && agentGateTargets[fields.Target] {
			// Aimed at the desktop or a terminal: not the browser's business.
			next(w, r)
			return
		}
		plugins, active, err := s.pluginBrowserTabs(r.Context())
		if err != nil {
			http.Error(w, "无法确认浏览器标签，请稍后再试", http.StatusConflict)
			return
		}
		switch {
		case r.Method == http.MethodGet && path == "/api/browser/tabs":
			recorder := httptest.NewRecorder()
			next(recorder, r)
			for name, values := range recorder.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(placeholderPluginTabs(recorder.Body.Bytes()))
			return
		case path == "/api/vnc-credentials" || path == "/api/vnc" || path == "/api/browser/extensions" || path == "/api/browser/extensions/upload":
			// The screen shows, and an extension may read, every tab.
			if len(plugins) > 0 {
				refuse("有插件凭据的登录标签打开时，外部 Agent 不能取得屏幕密码或更改浏览器扩展")
				return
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
