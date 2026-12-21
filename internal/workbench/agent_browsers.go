package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

var (
	errBrowserEngine  = errors.New("请选择 Chromium、Firefox 或 Chrome")
	errBrowserNetwork = errors.New("环境联网检查尚未通过，请先恢复网络。")
	errChromeMissing  = errors.New("请先启用 Google Chrome 插件并安装应用，或选择其他浏览器。")
	errFirefoxMissing = errors.New("此环境尚未安装 Firefox ESR，请在设置的“版本与组件”中更新环境工具，或选择 Chromium。")
	errBrowserOwner   = errors.New("找不到该 Agent 的账号，请刷新后重试")
)

func validBrowserEngine(engine string) bool {
	return engine == "chromium" || engine == "firefox" || engine == "chrome"
}

func (s *Server) preferredBrowserEngine() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preferences.BrowserEngine == "" {
		return "chromium"
	}
	return s.preferences.BrowserEngine
}

// Changing the preference never tears down a running display. The guest
// checks its actual engine before forwarding any new address.
func (s *Server) browserEngine(w http.ResponseWriter, r *http.Request) {
	if requestInitiator(r) == jobInitiatorAgent {
		http.Error(w, "外部 Agent 不能切换浏览器内核", 403)
		return
	}
	if r.Method == http.MethodPost {
		var input struct {
			Engine string `json:"engine"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		s.saveBrowserEngine(w, r, input.Engine)
		return
	}
	jsonReply(w, map[string]any{"engine": s.preferredBrowserEngine(), "independent": s.accountDesktopsSupported(), "chrome_available": s.chromeAvailable(r.Context())})
}

func (s *Server) saveBrowserEngine(w http.ResponseWriter, r *http.Request, engine string) {
	if requestInitiator(r) == jobInitiatorAgent {
		http.Error(w, "外部 Agent 不能切换浏览器内核", 403)
		return
	}
	if !validBrowserEngine(engine) {
		requestError(w, errBrowserEngine)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, errBrowserBusy.Error(), 409)
		return
	}
	defer s.op.Unlock()
	s.mu.Lock()
	next, ready, closing := s.preferences, s.ready, s.closing
	s.mu.Unlock()
	if closing {
		http.Error(w, "服务正在关闭", 503)
		return
	}
	if engine == "chrome" && !s.chromeAvailable(r.Context()) {
		requestError(w, errChromeMissing)
		return
	}
	if engine == "firefox" {
		if !s.accountDesktopsSupported() {
			http.Error(w, "此环境不支持独立浏览器窗口，请选择 Chromium。", 501)
			return
		}
		if ready {
			if err := s.checkFirefox(r.Context()); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
		}
	}
	next.BrowserEngine = engine
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
		http.Error(w, "保存浏览器内核失败，请重试", 500)
		return
	}
	s.mu.Lock()
	s.preferences = next
	s.mu.Unlock()
	jsonReply(w, map[string]any{"browser_engine": engine, "engine": engine, "independent": s.accountDesktopsSupported()})
}

func (s *Server) checkFirefox(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	data, err := s.guest(ctx, "if test -x /usr/bin/firefox-esr; then printf 'installed'; fi")
	if err != nil {
		return errors.New("无法确认 Firefox 安装状态，请重新连接环境")
	}
	if string(data) != "installed" {
		return errFirefoxMissing
	}
	return nil
}

// One home per provider, app and account. The display ID never doubles as
// the network ID. Plugin accounts must use the same net-<id> as their CLI.
func agentBrowserInstance(provider, app, id string) string {
	sum := sha256.Sum256([]byte("agent-browser\x00" + provider + "\x00" + app + "\x00" + id))
	return hex.EncodeToString(sum[:12])
}

// Dedicated authorization tabs remain under the Chromium login controller.
// Use the same owner key for a link opened automatically and for a click in
// the terminal. An account ID alone is not unique across apps or providers.
func agentLoginProfile(p pluginApp, account appAccountRecord) string {
	provider := p.plugin
	if provider == "" {
		provider = p.providers[agentCapTerminal]
	}
	return agentBrowserInstance(provider, p.app.App, account.ID)
}

type agentBrowserTarget struct {
	instance   string
	owner      claudeAccount
	standalone bool
}

func independentBrowser(provider, app, id, node string) agentBrowserTarget {
	instance := agentBrowserInstance(provider, app, id)
	return agentBrowserTarget{instance, claudeAccount{ID: id, DesktopInstanceID: instance, BrowserProfile: true, ProxyNodeID: node}, true}
}

// Resolve against the current roster for every request, including streams.
// Neither a guest path, a display ID nor an egress node is accepted as input.
func (s *Server) resolveAgentBrowser(ctx context.Context, app, id string, create bool) (agentBrowserTarget, error) {
	var none agentBrowserTarget
	if app == "shared" && id == "default" {
		return independentBrowser("", "shared", "default", ""), nil
	}
	if !validClaudeID(id) {
		return none, errBrowserOwner
	}
	if app == "claude" {
		if s.claudeComponentRemoved(claudeAccountsComponent) {
			return none, errBrowserOwner
		}
		s.claudeAccounts.mu.Lock()
		defer s.claudeAccounts.mu.Unlock()
		list, err := s.loadClaudeAccounts()
		if err != nil {
			return none, err
		}
		a := list.find(id)
		if a == nil {
			return none, errBrowserOwner
		}
		if a.DesktopDedicatedNetwork {
			return none, errors.New("此账号使用旧版 Desktop 专属网络，请先为账号设置独立出口。")
		}
		if a.Source == "default" || a.DesktopInstanceID == "default" {
			return independentBrowser("", "claude", id, a.ProxyNodeID), nil
		}
		// Keep the existing Chromium home and authorization callback, even
		// if the account's display ID is different from its registry ID.
		if !a.BrowserProfile && create {
			if _, err = s.configureAccountBrowser(ctx, &list, id, "", ""); err != nil {
				return none, err
			}
			if err = s.saveClaudeAccounts(list); err != nil {
				return none, err
			}
		}
		if !a.BrowserProfile || !validClaudeID(a.DesktopInstanceID) {
			return none, errBrowserOwner
		}
		return agentBrowserTarget{a.DesktopInstanceID, *a, false}, nil
	}
	p, ok := s.pluginApp(app)
	if !ok || p.problem != "" {
		return none, errBrowserOwner
	}
	s.appAccounts.mu.Lock()
	defer s.appAccounts.mu.Unlock()
	list, err := s.loadAppAccounts(app)
	if err != nil {
		return none, err
	}
	var a *appAccountRecord
	for i := range list.Accounts {
		if list.Accounts[i].ID == id {
			if a != nil {
				return none, errBrowserOwner
			}
			a = &list.Accounts[i]
		}
	}
	if a == nil || a.isDefault() && a.ProxyNodeID != "" {
		return none, errBrowserOwner
	}
	return independentBrowser(p.plugin, app, id, a.ProxyNodeID), nil
}

// Like the shared controller, wait for a current network grant before
// loading external pages. Node-bound profiles also require their own probe.
func (s *Server) browserNetworkReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready && !s.closing && s.networkOpenLocked(time.Now())
}

func (s *Server) agentBrowser(w http.ResponseWriter, r *http.Request) {
	if requestInitiator(r) == jobInitiatorAgent {
		http.Error(w, "外部 Agent 不能访问独立浏览器", 403)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境不支持独立浏览器窗口，请选择 Chromium。", 501)
		return
	}
	action, app, id := r.PathValue("action"), r.PathValue("app"), r.PathValue("account")
	open, stop := action == "open", action == "stop"
	var size displaySize
	var scale string
	var input struct {
		Engine string `json:"engine"`
		URL    string `json:"url"`
	}
	switch {
	case r.Method == http.MethodPost && (open || stop):
		if !readJSON(w, r, &input) {
			return
		}
		if input.Engine != "" && !validBrowserEngine(input.Engine) {
			requestError(w, errBrowserEngine)
			return
		}
		if input.URL != "" && input.URL != "about:blank" {
			if _, err := validateBrowserHome(input.URL); err != nil || strings.ContainsAny(input.URL, " \\") || strings.TrimSpace(input.URL) != input.URL {
				http.Error(w, "网页地址无效", 400)
				return
			}
		}
		if !s.op.TryLock() {
			http.Error(w, errBrowserBusy.Error(), 409)
			return
		}
		defer s.op.Unlock()
	case r.Method == http.MethodPost && action == "resize":
		var ok bool
		if size, scale, ok = readDisplaySize(w, r); !ok {
			return
		}
	case r.Method == http.MethodGet && (action == "vnc" || action == "vnc-credentials" || action == "input" || action == "clipboard"):
	default:
		http.NotFound(w, r)
		return
	}
	if ready, _ := s.isReady(); (!ready && !stop) || !s.vmRunning() {
		http.Error(w, errBrowserNotReady.Error(), 409)
		return
	}
	engine := s.preferredBrowserEngine()
	if input.Engine != "" {
		engine = input.Engine
	}
	if open && app == "shared" && id == "default" && engine == "chromium" {
		http.Error(w, "请从工作台的 Chromium 标签栏打开共享浏览器", 400)
		return
	}
	if open && !s.browserNetworkReady() {
		http.Error(w, errBrowserNetwork.Error(), http.StatusConflict)
		return
	}
	if open && engine == "chrome" && !s.chromeAvailable(r.Context()) {
		http.Error(w, errChromeMissing.Error(), 409)
		return
	}
	if open && engine == "firefox" {
		if err := s.checkFirefox(r.Context()); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	target, err := s.resolveAgentBrowser(r.Context(), app, id, open)
	if err != nil {
		requestError(w, err)
		return
	}
	if !open && !stop {
		s.serveAccountDisplay(w, r, target.instance, action, size, scale, target.standalone)
		return
	}
	if stop && !target.standalone {
		// A managed browser may share a unit with a running Desktop.
		// That lifecycle belongs to the existing Desktop confirmation UI.
		http.Error(w, "请从账号窗口关闭浏览器和 Desktop。", 409)
		return
	}
	op := "browser"
	if stop {
		op = "stop"
	}
	err = s.runAccountDisplay(r.Context(), s.jobs.execution(), target.instance, target.owner, op, target.standalone, engine)
	if err == nil && open && input.URL == "" {
		s.mu.Lock()
		home := s.preferences.BrowserHomeURL
		if !target.standalone || app == "shared" {
			home = browserHomeURL(s.preferences)
		}
		s.mu.Unlock()
		if home != "" {
			err = s.sendAccountBrowserAddress(r.Context(), target.owner, home, true)
		}
	} else if err == nil && open && (input.URL != "" || !target.standalone) {
		err = s.sendAccountBrowser(r.Context(), target.owner, input.URL)
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	jsonReply(w, map[string]any{"id": target.instance, "app": app, "account_id": id, "engine": engine, "standalone": target.standalone, "running": open, "proxy_node_id": target.owner.ProxyNodeID})
}
