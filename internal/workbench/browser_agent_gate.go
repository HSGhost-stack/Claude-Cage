package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
)

// A plugin credential's browser tab holds that credential's sign-in: the
// agent adapter, the user's own host-side automation, is kept away from
// it, deny by default. On the browser and input routes the agent may not
// name a plugin tab (as id, target, left, right or tab), may not act while
// one is the active tab (except opening a new tab), sees plugin tabs in the
// tab list as placeholders only, and gets no event stream. The page itself
// already protects those tabs from everyone as sign-in tabs (no cookies,
// origin and a fixed title only).

// agentBrowserGate wraps a browser or input handler.
func (s *Server) agentBrowserGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(jobInitiatorHeader) != jobInitiatorAgent {
			next(w, r)
			return
		}
		if r.URL.Path == "/api/browser/events" {
			http.Error(w, "浏览器事件流不提供给外部 Agent", http.StatusForbidden)
			return
		}
		plugins, active, err := s.pluginBrowserTabs(r.Context())
		if err != nil {
			http.Error(w, "无法确认浏览器标签，请稍后再试", http.StatusConflict)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/browser/tabs" {
			recorder := httptest.NewRecorder()
			next(recorder, r)
			for name, values := range recorder.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(placeholderPluginTabs(recorder.Body.Bytes()))
			return
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		var named map[string]any
		_ = json.Unmarshal(body, &named)
		for _, field := range []string{"id", "target", "left", "right", "tab"} {
			if id, _ := named[field].(string); id != "" && plugins[id] {
				http.Error(w, "这是插件凭据的登录标签，外部 Agent 不能操作", http.StatusForbidden)
				return
			}
		}
		if plugins[active] && r.URL.Path != "/api/browser/new" {
			http.Error(w, "当前是插件凭据的登录标签，外部 Agent 不能操作；请先切换到其他标签", http.StatusForbidden)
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
