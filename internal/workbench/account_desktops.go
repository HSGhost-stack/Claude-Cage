package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

//go:embed browser_frames.py
var browserFrames string

// Account browsers and plugin apps both use private 24-bit Xvnc displays.
// Run the encoder over the authenticated SSH stream, with stdin left for RFB.
// The display path always comes from the authorized session, never the URL.
func (s *Server) streamAccountDisplay(w http.ResponseWriter, r *http.Request, run string) {
	if r.URL.Query().Get("frames") == "copy" {
		command := "cd " + shellescape.Quote(run) + " && exec /usr/bin/python3 -I /dev/fd/3 3<<'PY'\n" + browserFrames + "\nPY\n"
		s.streamDesktopCommand(w, r, command)
		return
	}
	s.streamDesktopSocket(w, r, run+"/vnc.sock")
}

//go:embed linux-account-desktop.sh
var linuxAccountDesktopBody string

var linuxAccountDesktop = "stop_default_desktop() {\n" + stopDefaultDesktop + "\n}\n" +
	strings.Replace(linuxAccountDesktopBody, "@desktop_start_seconds@", fmt.Sprint(int(cage.ClaudeDesktopStartTimeout/time.Second)), 1)

type desktopEntry struct {
	Generation     int    `json:"generation,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
	ID             string `json:"id"`
	Number         uint32 `json:"number"`
	Label          string `json:"label"`
	Running        bool   `json:"running"`
	Dedicated      bool   `json:"dedicated"`
	BrowserProfile bool   `json:"browser_profile,omitempty"`
	AccountBound   bool   `json:"account_bound,omitempty"`
	ProxyNodeID    string `json:"proxy_node_id,omitempty"`
	BrowserEngine  string `json:"browser_engine,omitempty"`
	BrowserOnly    bool   `json:"browser_only,omitempty"`
}

func (s *Server) accountDesktopsSupported() bool {
	return !containerenv.Configured(s.profile)
}

func (s *Server) accountDesktop(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if (action == "browser-resume" || action == "browser-new") && requestInitiator(r) == jobInitiatorAgent {
		http.Error(w, "请在工作台打开账号浏览器", http.StatusForbidden)
		return
	}
	browser := action == "browser" || action == "browser-ip" || action == "browser-claude" || action == "browser-new" || action == "browser-resume"
	if !validClaudeID(id) || !(r.Method == "GET" && (action == "vnc" || action == "vnc-credentials" || action == "clipboard" || action == "input") || r.Method == "POST" && (action == "start" || action == "stop" || action == "resize" || browser)) {
		http.NotFound(w, r)
		return
	}
	var page string
	var size displaySize
	var scale string
	if action == "resize" {
		var ok bool
		if size, scale, ok = readDisplaySize(w, r); !ok {
			return
		}
	} else if action == "browser-new" {
		var input struct {
			URL string `json:"url"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if input.URL != "" {
			var err error
			if page, err = validateBrowserHome(input.URL); err != nil || strings.ContainsAny(input.URL, " \\") || strings.TrimSpace(input.URL) != input.URL {
				http.Error(w, "网页地址无效", 400)
				return
			}
		} else {
			s.mu.Lock()
			page = browserHomeURL(s.preferences)
			s.mu.Unlock()
		}
	} else if r.Method == "POST" {
		var input struct{}
		if !readJSON(w, r, &input) {
			return
		}
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", http.StatusNotImplemented)
		return
	}
	if action == "start" && s.claudeComponentRemoved(claudeDesktopComponent) {
		http.Error(w, claudeDesktopRemovedMessage, 409)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	s.claudeAccounts.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	if list.desktopOwner(id) == nil && list.PendingDesktop != id && (list.find(id) == nil || list.DesktopRedirects[id] != "") {
		http.NotFound(w, r)
		return
	}
	if action == "input" || action == "clipboard" || action == "vnc" || action == "vnc-credentials" || action == "resize" {
		s.serveAccountDisplay(w, r, id, action, size, scale, false)
		return
	}
	execute := func(e *jobExecution) error {
		// Reload inside the job's operation lock. A draft can be removed or
		// its dedicated-network selection can change between admission and execution.
		s.claudeAccounts.mu.Lock()
		current, err := s.loadClaudeAccounts()
		if err != nil {
			s.claudeAccounts.mu.Unlock()
			return err
		}
		selected := current.desktopOwner(id)
		// Older callers can launch an existing account by its registry ID.
		if selected == nil && current.PendingDesktop != id && current.DesktopRedirects[id] == "" {
			if a := current.find(id); a != nil && a.DesktopInstanceID == "" && action == "start" {
				a.DesktopInstanceID = id
				err = s.saveClaudeAccounts(current)
				selected = a
			}
		}
		var owner claudeAccount
		if selected != nil {
			owner = *selected
		}
		s.claudeAccounts.mu.Unlock()
		if err != nil {
			return err
		}
		if selected == nil && current.PendingDesktop != id {
			return errors.New("Desktop 归属已变化，请刷新列表")
		}
		ctx := e.ctx
		if browser {
			if action == "browser-resume" {
				return s.resumeAccountBrowserLogin(ctx, owner)
			}
			if action == "browser-ip" {
				page = accountBrowserIPPage
			} else if action == "browser-claude" {
				page = accountBrowserClaudePage
			}
			return s.openAccountBrowserPage(ctx, owner, page)
		}
		return s.changeAccountDesktopFor(ctx, e, id, owner, action)
	}
	kind := "desktop-instance-" + action
	if browser {
		if !s.browserNetworkReady() {
			http.Error(w, errBrowserNetwork.Error(), http.StatusConflict)
			return
		}
		s.launchRequest(w, r, kind, func() error { return execute(s.jobs.execution()) })
		return
	}
	job, err := s.submitDesktopSession(requestInitiator(r), kind, execute)
	writeJobReply(w, job, err)
}

// id comes from the authenticated account registry, never from display input.
func (s *Server) serveAccountDisplay(w http.ResponseWriter, r *http.Request, id, action string, size displaySize, scale string, standalone bool) {
	run := "/run/desktop-" + id
	switch action {
	case "input":
		// The private HOME is chosen from the authorized instance, never from
		// input text. Its IBus socket is outside the service's private /tmp.
		s.streamDesktopCommand(w, r, `exec env HOME="$HOME/.local/share/desktop-profiles/`+id+`/home" /usr/local/libexec/native-input --relay`)
		return
	case "clipboard":
		s.sharedDesktopClipboard(w, r, id)
		return
	case "vnc":
		s.streamAccountDisplay(w, r, run)
		return
	case "vnc-credentials":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		// A session with a settings manager renders at the density its viewer
		// names. One started by an earlier version keeps 96 DPI: its viewer
		// sizes the display in CSS pixels.
		b, err := s.guest(ctx, "systemctl is-active --quiet desktop-"+id+".service && cat "+run+`/password && `+cage.NativeInputProbe(`$HOME/.local/share/desktop-profiles/`+id+`/home`)+` && if test -f `+run+`/xsettings.pid; then printf ' %s' "$(cat `+run+`/base-display-scale 2>/dev/null)"; fi; if test -f `+run+`/fine-wheel; then printf " fine"; fi`)
		reply, ok := accountDesktopCredentials(b)
		if err != nil || !ok {
			// A standalone browser exits with its last native tab. Only a
			// confirmed unit exit is final; a missing password or SSH error
			// alone can also mean the display is still starting.
			if standalone {
				state, probeErr := s.guest(ctx, "systemctl show --property=ActiveState --value desktop-"+id+".service")
				if probeErr == nil {
					switch strings.TrimSpace(string(state)) {
					case "inactive", "failed":
						w.Header().Set("Cache-Control", "no-store")
						http.Error(w, "浏览器已关闭", http.StatusGone)
						return
					}
				}
			}
			http.Error(w, "此 Desktop 尚未启动", 409)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonReply(w, reply)
		return
	case "resize":
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		output, err := s.guestQuick(ctx, accountDesktopResizeScript(id, size.Width, size.Height, scale))
		if err != nil {
			http.Error(w, "Desktop 画面尺寸未能调整", 502)
			return
		}
		displayResizeReply(w, size, scale, output)
		return
	}
}

// accountDesktopCredentials reads the password, whether native input is
// available and, for a session that follows its viewer, a space and the
// configured density.
func accountDesktopCredentials(b []byte) (map[string]any, bool) {
	divisor := 0
	if bytes.HasSuffix(b, []byte(" fine")) {
		divisor = cage.BrowserWheelDivisor
		b = bytes.TrimSuffix(b, []byte(" fine"))
	}
	if len(b) < 9 || (b[8] != '0' && b[8] != '1') || len(b) > 9 && b[9] != ' ' {
		return nil, false
	}
	dynamic, density := len(b) > 9, 1.0
	if dynamic {
		density = 2
		if strings.TrimSpace(string(b[10:])) == "1.5" {
			density = 1.5
		}
	}
	return map[string]any{"browser_wheel_divisor": divisor, "password": string(b[:8]), "native_input": b[8] == '1', "display_scale": density, "dynamic_scale": dynamic}, true
}

// A rootless container may not be able to re-enter its own namespaces.
// With PrivateTmp the abstract X socket is still reachable on a shared
// network. Never infer reachability from a display number across networks.
func accountDesktopResizeScript(id string, wid, hei int, scale string) string {
	return instanceResizeScript(id, wid, hei, scale, "")
}

// instanceResizeScript is accountDesktopResizeScript with hold, as
// displayResizeScript takes it (desktopAppResizeScript holds for a phone).
func instanceResizeScript(id string, wid, hei int, scale, hold string) string {
	run := "/run/desktop-" + id
	prelude := `pid=$(systemctl show --property=MainPID --value desktop-` + id + `.service)
test "${pid:-0}" -gt 1
display=$(cat ` + run + `/display)
case $display in ''|*[!0-9]*) exit 1 ;; esac
on_display() {
  if test "/proc/$pid/ns/net" -ef /proc/self/ns/net &&
     { test "/proc/$pid/ns/mnt" -ef /proc/self/ns/mnt ||
       grep -q " @/tmp/[.]X11-unix/X$display$" /proc/net/unix 2>/dev/null; }; then
    "$@"
  else
    sudo -n nsenter --target "$pid" --mount --net --setuid "$(id -u)" --setgid "$(id -g)" -- "$@"
  fi
}
`
	enter := `on_display /usr/bin/env DISPLAY=":$display" XAUTHORITY=` + run + `/Xauthority /bin/bash -se`
	return displayResizeScript(run, prelude, hold, enter, wid, hei, scale)
}

func (s *Server) changeAccountDesktop(parent context.Context, instance string, account claudeAccount, action string) error {
	return s.changeAccountDesktopFor(parent, s.jobs.execution(), instance, account, action)
}
func (s *Server) changeAccountDesktopFor(parent context.Context, e *jobExecution, instance string, account claudeAccount, action string) error {
	return s.runAccountDisplay(parent, e, instance, account, action, false, "")
}

// Only the managed Claude account that owns this persistent display may
// consume its pending import. Standalone agent browsers share this launcher.
func desktopImportOwner(instance string, account claudeAccount, action string, standalone bool) string {
	if action == "start" && !standalone && account.Source == "managed" && account.BrowserProfile &&
		validClaudeID(account.ID) && validClaudeID(account.guestID()) && validClaudeID(instance) &&
		account.DesktopInstanceID == instance && !account.DesktopDedicatedNetwork && account.ProxyNodeID == "" &&
		!account.CodeUnlinked && account.DesktopStatus != "identity_conflict" {
		return account.ID
	}
	return "none"
}

func (s *Server) runAccountDisplay(parent context.Context, e *jobExecution, instance string, account claudeAccount, action string, standalone bool, engine string) error {
	// Toolbar and login actions name a managed window, not a new engine.
	// Resolve reuse under the guest's launch lock, never from a cached catalog.
	policy := "exact"
	if engine == "" {
		engine = s.preferredBrowserEngine()
		if action == "browser" && !standalone {
			policy = "reuse"
		}
	}
	if !validBrowserEngine(engine) {
		return errBrowserEngine
	}
	// A queued job can outlive its grant. CLI and terminal logins also
	// reach this point without passing through either HTTP open handler.
	if action == "browser" && !s.browserNetworkReady() {
		return errBrowserNetwork
	}
	if s.desktopAction != nil {
		return s.desktopAction(parent, instance, account, action)
	}
	var err error
	scope := "stop"
	if action == "delete" {
		scope = "delete"
	}
	starting := action == "start" || action == "browser"
	importOwner := desktopImportOwner(instance, account, action, standalone)
	var key []byte
	if starting {
		if account.BrowserProfile && engine == "chrome" && !s.chromeAvailable(parent) {
			// No plugin command or silent profile fallback. A warm reuse can
			// still be a live Firefox or Chromium after a preference change.
			if policy != "reuse" {
				return errChromeMissing
			}
			engine = "unavailable"
		}
		scope = "shared"
		if account.DesktopDedicatedNetwork {
			scope = "dedicated"
		}
		if account.ProxyNodeID != "" {
			if err = s.ensureAccountNetwork(parent, account.ID, account.ProxyNodeID); err != nil {
				return err
			}
			if account.BrowserProfile {
				if err = s.checkAccountBrowserNode(parent, account.ProxyNodeID); err != nil {
					return err
				}
			}
			scope = "node-" + account.ID
		}
		key, err = s.account.desktopKey()
		if err != nil && action == "browser" {
			return errors.New("请先登录 Cage，再打开浏览器。")
		}
		if err != nil {
			return err
		}
		defer clear(key)
		support := cage.DesktopFileSupportScript() + cage.AccountBrowserSupportScript()
		if importOwner != "none" {
			support += cage.DesktopAuthorizationImportScript()
		}
		if err = s.runDesktopScriptFor(parent, e, "set -euo pipefail\n"+support, 20*time.Second); err != nil {
			return err
		}
	}
	code := account.guestID()
	if code == "" {
		code = "default"
	}
	if starting && action != "browser" && validClaudeID(instance) && s.hostToolsServing() {
		prep := fmt.Sprintf("umask 077\nmkdir -p \"$HOME/.local/share/desktop-profiles/%s/data\"", instance)
		if code == "default" {
			prep += fmt.Sprintf(" \"$HOME/.local/share/desktop-profiles/%s/code\"", instance)
		}
		if prepErr := s.runDesktopScriptFor(parent, e, "set -euo pipefail\n"+prep+"\n", 15*time.Second); prepErr == nil {
			s.syncHostToolsConfigNow(parent)
		}
	}
	timeout := 100 * time.Second
	if action == "start" {
		timeout = cage.ClaudeDesktopOpenTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	envPrefix := ""
	if starting && account.ProxyNodeID != "" {
		tz, lang := s.accountRegionOverrides(account.ProxyNodeID)
		if tz != "" {
			envPrefix += "CAGE_ACCOUNT_TZ=" + shellescape.Quote(tz) + " "
		}
		if lang != "" {
			envPrefix += "CAGE_ACCOUNT_LANGUAGE=" + shellescape.Quote(lang) + " "
		}
	}
	profile := "legacy"
	if account.BrowserProfile {
		profile = "persistent"
		if standalone {
			profile, code = "standalone", "default"
		}
	}
	command := fmt.Sprintf("exec env %s/bin/bash -c %s -- %s %s %s %s %s %s %s %s", envPrefix, shellescape.Quote(linuxAccountDesktop), instance, code, scope, profile, action, engine, policy, importOwner)
	cmd := s.sshProgram(ctx, sshExecutable(), "-oLogLevel=ERROR", false, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = bytes.NewReader(key)
	// Node checks and guest preparation can take tens of seconds.
	if action == "browser" && !s.browserNetworkReady() {
		return errBrowserNetwork
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		// The profile store redacts sensitive values before bounding the event.
		_ = diagnostics.New(s.profile).Record("warn", "account-desktop", fmt.Sprintf("action=%s err=%v output=%s", action, errors.Join(ctx.Err(), err), bytes.TrimSpace(output)))
		if action == "delete" {
			return errors.New("无法清理客机内的 Desktop 实例数据，暂未删除记录，请重试")
		}
		msg := "Desktop 操作失败，请确认已安装 Claude Desktop 并检查客机服务"
		if action == "browser" {
			msg = "账号浏览器未能打开，请检查浏览器组件和账号出口。"
			switch {
			case bytes.Contains(output, []byte("Google Chrome 未安装")):
				return errChromeMissing
			case bytes.Contains(output, []byte("Firefox ESR 未安装")):
				return errFirefoxMissing
			case bytes.Contains(output, []byte("浏览器内核不一致")):
				return errors.New("此账号正在使用另一内核，请先关闭该账号的浏览器或 Desktop，再切换内核。")
			case bytes.Contains(output, []byte("浏览器实例已变化")):
				return errors.New("账号窗口或出口已变化，请先关闭原窗口再重试。")
			}
		}
		if bytes.Contains(output, []byte("专属网络尚未就绪")) {
			msg = "此账号的专属网络尚未就绪"
		}
		return errors.New(msg)
	}
	if action == "start" {
		s.watchDesktopLogins()
	}
	return nil
}
