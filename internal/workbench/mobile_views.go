package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// What plugins add to the phone (contributes.mobileViews): pages, cards and
// quick actions. A page or card is the plugin's own HTML, which the phone
// shows in a sandbox with no origin of its own (as the desktop shows a
// plugin's view) and which reaches only its server's tools, through the
// phone's page and /api/mobile/views/call. A quick action calls one tool.
// A tool a page or action calls goes through the plugin's approval as a
// model's call does.

type mobileViewInfo struct {
	Unavailable bool     `json:"unavailable,omitempty"`
	Plugin      string   `json:"plugin"`
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Kind        string   `json:"kind"`
	Icon        bool     `json:"icon,omitempty"`
	Server      bool     `json:"server,omitempty"`
	Height      int      `json:"height,omitempty"`
	OpenURLs    []string `json:"open_urls,omitempty"`
	Agent       string   `json:"agent,omitempty"`
	Confirm     string   `json:"confirm,omitempty"`
	Workspace   bool     `json:"workspace,omitempty"`
	// Entry is the page's file name, the first file the phone asks for.
	Entry string `json:"entry,omitempty"`
}

// mobileViewsOf lists the turned-on plugins' mobile views.
func (s *Server) mobileViewsOf() []mobileViewInfo {
	entries, err := os.ReadDir(s.hostPluginDir())
	if err != nil {
		return []mobileViewInfo{}
	}
	views := []mobileViewInfo{}
	for _, entry := range entries {
		manifest, ok := s.hostViewManifest(entry.Name())
		if !ok {
			continue
		}
		for _, view := range manifest.MobileViews() {
			info := mobileViewInfo{Plugin: manifest.Name, ID: view.ID, Title: view.Title, Kind: view.KindOrPage(), Icon: view.Icon != "",
				Server: view.Server != "", Height: view.Height, OpenURLs: view.OpenURLs, Agent: view.Agent, Confirm: view.Confirm, Workspace: view.Workspace}
			if view.Agent != "" && view.Server != "" {
				running := s.runningPlugin(manifest.Name)
				info.Unavailable = running == nil || running.Manifest.Kind != hostbridge.KindGuest
			}
			if view.Entry != "" {
				info.Entry = path.Base(view.Entry)
			}
			views = append(views, info)
		}
	}
	return views
}

func (s *Server) mobileView(plugin, id string) (hostbridge.Manifest, hostbridge.MobileView, bool) {
	manifest, ok := s.hostViewManifest(plugin)
	if !ok {
		return hostbridge.Manifest{}, hostbridge.MobileView{}, false
	}
	for _, view := range manifest.MobileViews() {
		if view.ID == id {
			return manifest, view, true
		}
	}
	return hostbridge.Manifest{}, hostbridge.MobileView{}, false
}

// pluginFile reads a file inside a plugin's folder: every step a real
// folder, the last a plain file, none a link that could lead out.
func (s *Server) pluginFile(plugin, name string) ([]byte, error) {
	if name == "" || name != path.Clean(name) || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") {
		return nil, os.ErrNotExist
	}
	root := filepath.Join(s.hostViewProfile(), "plugins", plugin)
	if info, err := os.Lstat(root); err != nil || info.Mode().Type() != os.ModeDir {
		return nil, os.ErrNotExist
	}
	file := root
	steps := strings.Split(name, "/")
	for index, part := range steps {
		file = filepath.Join(file, part)
		info, err := os.Lstat(file)
		last := index == len(steps)-1
		if err != nil || (!last && info.Mode().Type() != os.ModeDir) || (last && (!info.Mode().IsRegular() || info.Size() > hostViewFileLimit)) {
			return nil, os.ErrNotExist
		}
	}
	return os.ReadFile(file)
}

func servePluginBytes(w http.ResponseWriter, name string, data []byte) {
	kind := hostViewTypes[strings.ToLower(path.Ext(name))]
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

// GET /api/mobile/views lists what plugins add to the phone.
func (s *Server) mobileViewsRoute(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	jsonReply(w, map[string]any{"views": s.mobileViewsOf()})
}

// GET /api/mobile/views/icon/{plugin}/{view}
func (s *Server) mobileViewIcon(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	_, view, ok := s.mobileView(r.PathValue("plugin"), r.PathValue("view"))
	if !ok || view.Icon == "" {
		http.NotFound(w, r)
		return
	}
	data, err := s.pluginFile(r.PathValue("plugin"), view.Icon)
	if err != nil || len(data) > hostbridge.IconLimit {
		http.NotFound(w, r)
		return
	}
	servePluginBytes(w, view.Icon, data)
}

// GET /api/mobile/views/files/{plugin}/{view}/{path...}: a file of a page
// or card, from the folder of its entry.
func (s *Server) mobileViewFile(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	plugin := r.PathValue("plugin")
	_, view, ok := s.mobileView(plugin, r.PathValue("view"))
	if !ok || view.Entry == "" {
		http.NotFound(w, r)
		return
	}
	rest := r.PathValue("path")
	if rest == "" || rest != path.Clean(rest) || strings.HasPrefix(rest, "../") || rest == ".." {
		http.NotFound(w, r)
		return
	}
	name := path.Join(path.Dir(view.Entry), rest)
	data, err := s.pluginFile(plugin, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	servePluginBytes(w, name, data)
}

// runningPlugin is the started program of a plugin.
func (s *Server) runningPlugin(name string) *hostbridge.External {
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	if tools == nil {
		return nil
	}
	for _, loaded := range tools.plugins {
		if loaded.Manifest.Name == name {
			return loaded
		}
	}
	return nil
}

// mobileViewPlugin is the running plugin a page or action of the phone may
// call: one of the environment, since a phone is no trusted desktop window.
func (s *Server) mobileViewPlugin(w http.ResponseWriter, plugin string, view hostbridge.MobileView) *hostbridge.External {
	running := s.runningPlugin(plugin)
	if view.Server == "" || running == nil {
		hostCallError(w, http.StatusConflict, hostCallUnavailable, "插件没有在运行，或这个页面没有可调用的服务")
		return nil
	}
	if running.Manifest.Kind != hostbridge.KindGuest {
		hostCallError(w, http.StatusForbidden, hostCallNotAllowed, "这个插件运行在电脑上，只能在电脑的 Cage 窗口里使用")
		return nil
	}
	return running
}

func writeToolCallError(w http.ResponseWriter, err error) {
	var refused *hostbridge.RefusedError
	switch {
	case errors.Is(err, hostbridge.ErrNotForPage):
		hostCallError(w, http.StatusForbidden, hostCallNotAllowed, "这个工具不提供给页面使用")
	case errors.Is(err, hostbridge.ErrCallTimedOut):
		hostCallError(w, http.StatusGatewayTimeout, hostCallTimedOut, "工具在 60 秒内没有返回结果")
	case errors.As(err, &refused):
		hostCallError(w, http.StatusForbidden, hostCallRefused, "没有获得允许："+refused.Error())
	default:
		hostCallError(w, http.StatusBadGateway, hostCallFailed, "工具执行出错："+err.Error())
	}
}

// POST /api/mobile/views/call lists or calls the tools of a page's server,
// for that page, as /api/host-tools/call does for a desktop view.
func (s *Server) mobileViewCall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Plugin    string          `json:"plugin"`
		View      string          `json:"view"`
		Method    string          `json:"method"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if !readJSON(w, r, &body, 64<<10) || !s.mobileUnlocked(w, r) {
		return
	}
	_, view, ok := s.mobileView(body.Plugin, body.View)
	if !ok || view.KindOrPage() == hostbridge.MobileViewAction {
		hostCallError(w, http.StatusForbidden, hostCallNotAllowed, "这个页面不属于已启用的插件")
		return
	}
	plugin := s.mobileViewPlugin(w, body.Plugin, view)
	if plugin == nil {
		return
	}
	switch body.Method {
	case "tools/list":
		list := []map[string]any{}
		for _, tool := range plugin.PageTools() {
			list = append(list, map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
		}
		jsonReply(w, map[string]any{"tools": list})
	case "tools/call":
		if len(body.Arguments) > 0 && !json.Valid(body.Arguments) {
			hostCallError(w, http.StatusBadRequest, -32602, "参数无效")
			return
		}
		result, err := plugin.CallFromView(r.Context(), body.Name, body.Arguments, hostViewCallWait)
		if err != nil {
			writeToolCallError(w, err)
			return
		}
		jsonReply(w, result)
	default:
		hostCallError(w, http.StatusBadRequest, -32601, "没有这个方法")
	}
}

// POST /api/mobile/views/action runs a quick action: its tool, with its
// arguments and, when it asks, the project the phone shows.
func (s *Server) mobileViewAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Plugin    string `json:"plugin"`
		View      string `json:"view"`
		Workspace string `json:"workspace"`
	}
	if !readJSON(w, r, &body) || !s.mobileUnlocked(w, r) {
		return
	}
	_, view, ok := s.mobileView(body.Plugin, body.View)
	if !ok || view.KindOrPage() != hostbridge.MobileViewAction {
		hostCallError(w, http.StatusForbidden, hostCallNotAllowed, "这个快捷操作不属于已启用的插件")
		return
	}
	plugin := s.mobileViewPlugin(w, body.Plugin, view)
	if plugin == nil {
		return
	}
	arguments := map[string]any{}
	if len(view.Arguments) > 0 {
		_ = json.Unmarshal(view.Arguments, &arguments)
	}
	if view.Workspace {
		folders, ok := s.conversationFolders(body.Workspace)
		if !ok {
			hostCallError(w, http.StatusForbidden, hostCallNotAllowed, "项目未授权或已不可用")
			return
		}
		arguments["workspace"] = folders[0]
	}
	raw, _ := json.Marshal(arguments)
	result, err := plugin.CallFromView(r.Context(), view.Tool, raw, hostViewCallWait)
	if err != nil {
		writeToolCallError(w, err)
		return
	}
	jsonReply(w, result)
}

func (s *Server) mobileViewRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/mobile/views", s.mobileViewsRoute)
	mux.HandleFunc("GET /api/mobile/views/icon/{plugin}/{view}", s.mobileViewIcon)
	mux.HandleFunc("GET /api/mobile/views/files/{plugin}/{view}/{path...}", s.mobileViewFile)
	mux.HandleFunc("POST /api/mobile/views/call", s.mobileViewCall)
	mux.HandleFunc("POST /api/mobile/views/action", s.mobileViewAction)
}
