package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/cagecmd"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

//go:embed app-account.py
var appAccountHelper string

type appAccountInput struct {
	App          string                `json:"app"`
	Action       string                `json:"action"`
	ID           string                `json:"id"`
	Label        *string               `json:"label,omitempty"`
	Name         *string               `json:"name,omitempty"`
	Enabled      *bool                 `json:"enabled,omitempty"`
	HandoffGroup *string               `json:"handoff_group,omitempty"`
	Order        []string              `json:"order,omitempty"`
	Scheduling   *appAccountScheduling `json:"scheduling,omitempty"`
	Workspace    string                `json:"workspace,omitempty"`
	// Target is the account a handoff moves the conversation to.
	Target       string `json:"target,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Source       string `json:"source,omitempty"`
	// Identity is the address the user saw when joining the default window.
	Identity string `json:"identity,omitempty"`
	// ProxyNodeID changes the account's egress node; "" follows the
	// environment's.
	ProxyNodeID *string `json:"proxy_node_id,omitempty"`
	// LaunchArgs sets per-account custom desktop launch arguments.
	LaunchArgs *[]string `json:"launch_args,omitempty"`
}

// POST /api/app-accounts changes the accounts of an app a plugin
// describes. Claude's accounts keep their own routes.
func (s *Server) mutateAppAccounts(w http.ResponseWriter, r *http.Request) {
	var input appAccountInput
	if !readJSON(w, r, &input) {
		return
	}
	s.startAppAccountMonitor()
	p, ok := s.pluginApp(input.App)
	if !ok {
		http.Error(w, "没有这个应用，或提供它的插件没有启用", http.StatusNotFound)
		return
	}
	var reply any = map[string]bool{"ok": true}
	var err error
	switch input.Action {
	case "add":
		reply, err = s.addAppAccount(r.Context(), p, input.Workspace)
	case "prefer_desktop", "default_launch_args":
		if p.desktop == nil {
			err = errors.New(p.app.Title + " 没有桌面应用")
			break
		}
		err = s.changeAppAccounts(p.app.App, input.apply)
	case "update", "scheduling":
		if input.Action == "update" && input.ProxyNodeID != nil {
			err = s.setAppAccountNode(r.Context(), p, input.ID, *input.ProxyNodeID)
			if err != nil {
				break
			}
		}
		err = s.changeAppAccounts(p.app.App, func(list *appAccountList) error { return input.apply(list) })
	case "refresh":
		err = s.refreshAppAccounts(r.Context(), p, input.ID, true)
	case "join", "configure_default":
		var id string
		id, err = s.joinAppDefault(r.Context(), p, input)
		reply = map[string]any{"ok": true, "id": id}
	case "delete":
		err = s.deleteAppAccount(r.Context(), p, input.ID)
	case "open", "stop":
		if p.desktop == nil {
			err = errors.New(p.app.Title + " 没有桌面应用")
			break
		}
		var target desktopAppTarget
		if target, err = s.appAccountDesktopTarget(p, input.ID); err == nil {
			action := map[string]string{"open": "start", "stop": "stop"}[input.Action]
			reply, _, err = s.desktopAppOps.start(s, target, action, func(ctx context.Context) error {
				return s.runDesktopAppSession(ctx, target, action)
			})
		}
	case "terminal":
		reply, err = s.startAppAccountTerminal(r.Context(), p, input.ID, input.Workspace, nil)
	case "handoff":
		// An older title bar only supplies a project. Its latest conversation
		// may belong to a different tab. Never copy it on a manual request.
		err = errors.New("请从项目历史选择要交接的会话")
	case "handoff_by_id":
		if !s.mobileUnlocked(w, r) {
			return
		}
		reply, err = s.handoffAppAccountByID(r.Context(), p, input)
	default:
		err = errors.New("未知的操作")
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, reply)
}

// changeAppAccounts loads, changes and saves an app's accounts.
func (s *Server) changeAppAccounts(app string, change func(*appAccountList) error) error {
	s.appAccounts.mu.Lock()
	defer s.appAccounts.mu.Unlock()
	list, err := s.loadAppAccounts(app)
	if err != nil {
		return err
	}
	if list.newer {
		return errAppAccountsNewer
	}
	if err := change(&list); err != nil {
		return err
	}
	return s.saveAppAccounts(app, list)
}

func (in appAccountInput) apply(list *appAccountList) error {
	if in.Action == "prefer_desktop" {
		if in.ID == "" || in.ID == appDefaultID {
			list.PreferredDesktop = ""
			return nil
		}
		a := list.find(in.ID)
		if a == nil || !a.Enabled {
			return errors.New("账号不存在或已停用，请刷新后重试")
		}
		list.PreferredDesktop = a.ID
		list.checkPreferredDesktop()
		return nil
	}
	if in.Action == "default_launch_args" {
		if in.LaunchArgs == nil {
			return errors.New("缺少启动参数")
		}
		args, err := validateDesktopLaunchArgs(*in.LaunchArgs)
		if err == nil {
			list.DefaultLaunchArgs = args
		}
		return err
	}
	if in.Action == "scheduling" {
		sch := in.Scheduling
		if sch == nil || sch.Mode != accounts.ModeBalanced && sch.Mode != accounts.ModeSequential || !slices.Contains([]string{"ask", "allow", "wait"}, sch.SwitchPolicy) {
			return errors.New("调度设置无效")
		}
		list.Scheduling = *sch
		return nil
	}
	if in.Order != nil {
		if len(in.Order) != len(list.Accounts) {
			return errors.New("账号顺序无效，请刷新后重试")
		}
		ordered := make([]appAccountRecord, 0, len(in.Order))
		for _, id := range in.Order {
			a := list.find(id)
			if a == nil || slices.ContainsFunc(ordered, func(o appAccountRecord) bool { return o.ID == id }) {
				return errors.New("账号顺序无效，请刷新后重试")
			}
			ordered = append(ordered, *a)
		}
		list.Accounts = ordered
	}
	if in.ID == "" {
		return nil
	}
	a := list.find(in.ID)
	if a == nil {
		return errors.New("账号不存在，请刷新后重试")
	}
	if in.Label != nil {
		label := strings.TrimSpace(*in.Label)
		if utf8.RuneCountInString(label) > 40 || strings.ContainsAny(label, "\x00\r\n") {
			return errors.New("备注最多 40 个字")
		}
		a.Label = label
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if !cagecmd.ValidAccountName(name) {
			return errors.New("命令名只能用字母、数字和 - _ .，不能是 Cage 自己的命令词")
		}
		for _, o := range list.Accounts {
			if o.ID != a.ID && cagecmd.AccountNameKey(o.Name) == cagecmd.AccountNameKey(name) {
				return errors.New("这个命令名已被其他账号使用")
			}
		}
		a.Name = name
	}
	if in.Enabled != nil {
		a.Enabled = *in.Enabled
		a.ManualDefault = false
	}
	if in.HandoffGroup != nil {
		group := strings.TrimSpace(*in.HandoffGroup)
		if utf8.RuneCountInString(group) > 40 || strings.ContainsAny(group, "\x00\r\n") {
			return errors.New("接续分组名最多 40 个字")
		}
		a.HandoffGroup = group
	}
	if in.LaunchArgs != nil {
		cleaned, err := validateDesktopLaunchArgs(*in.LaunchArgs)
		if err != nil {
			return err
		}
		if a.isDefault() {
			list.DefaultLaunchArgs = cleaned
		} else {
			a.LaunchArgs = cleaned
		}
	}
	return nil
}

// addAppAccount records a new account, makes its home and starts its
// sign-in: its own window of the desktop application, or a terminal with
// the sign-in command.
func (s *Server) addAppAccount(ctx context.Context, p pluginApp, workspace string) (map[string]any, error) {
	if p.problem != "" {
		return nil, errors.New(p.problem)
	}
	// Do not persist a pending sign-in when maintenance prevents its window from opening.
	if p.app.Login.Kind == hostbridge.LoginDesktop && p.desktop != nil && !desktopAppSessionAllowedDuringJob(s.jobs.snapshot(), desktopAppTargetKey(*p.desktop)) {
		return nil, errJobBusy
	}
	var id string
	if err := s.changeAppAccounts(p.app.App, func(list *appAccountList) error {
		id = newAppAccountID(*list)
		list.Accounts = append(list.Accounts, appAccountRecord{ID: id, Status: "pending", Enabled: true})
		return nil
	}); err != nil {
		return nil, err
	}
	reply := map[string]any{"id": id}
	switch p.app.Login.Kind {
	case hostbridge.LoginDesktop:
		target, err := s.appAccountDesktopTarget(p, id)
		if err != nil {
			return reply, err
		}
		op, _, err := s.desktopAppOps.start(s, target, "start", func(ctx context.Context) error {
			return s.runDesktopAppSession(ctx, target, "start")
		})
		reply["desktop"] = op
		return reply, err
	default:
		terminal, err := s.startAppAccountTerminal(ctx, p, id, workspace, p.app.Login.Command)
		reply["terminal"] = terminal
		return reply, err
	}
}

// deleteAppAccount stops the account's instance, sets its home aside in
// the environment and forgets it. The default window's sign-in only leaves
// the list: its window, home and sign-in stay as they are.
func (s *Server) deleteAppAccount(ctx context.Context, p pluginApp, id string) error {
	if !s.op.TryLock() {
		return errBrowserBusy
	}
	defer s.op.Unlock()
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	a := list.find(id)
	if a == nil {
		return errors.New("账号不存在，请刷新后重试")
	}
	if s.accountDesktopsSupported() && s.vmRunning() {
		units, err := s.busyDesktopUnits(ctx)
		if err != nil {
			return errors.New("无法确认账号浏览器状态，暂未删除账号")
		}
		if units["desktop-"+agentBrowserInstance(p.plugin, p.app.App, id)+".service"] {
			return errors.New("请先关闭该账号的浏览器，再删除账号")
		}
	}
	if a.isDefault() {
		if !s.appAccounts.routeMu.TryLock() {
			return errBrowserBusy
		}
		defer s.appAccounts.routeMu.Unlock()
		if a.ProxyNodeID != "" {
			if err := s.checkAppRouteChange(ctx, p, *a); err != nil {
				return err
			}
		}
		return s.forgetAppAccount(p, id)
	}
	if p.desktop != nil {
		target, err := s.appAccountDesktopTarget(p, id)
		if err != nil {
			return err
		}
		s.desktopAppOps.cancelAndWait(target.id)
		if s.vmRunning() {
			if err := s.runDesktopAppSession(ctx, target, "stop"); err != nil {
				return err
			}
		}
	}
	if a.ProxyNodeID != "" && s.vmRunning() {
		if err := s.checkAccountNetworkIdle(ctx, id, "无法确认账号进程状态，暂未删除账号", "该账号仍有后台进程，请结束后再删除账号"); err != nil {
			return err
		}
	}
	if s.vmRunning() {
		if _, err := s.runAppAccountHelper(ctx, "remove", map[string]any{"app": p.app.App, "id": id}); err != nil {
			return err
		}
	}
	return s.forgetAppAccount(p, id)
}

func (s *Server) forgetAppAccount(p pluginApp, id string) error {
	routed := false
	err := s.changeAppAccounts(p.app.App, func(list *appAccountList) error {
		if old := list.find(id); old != nil {
			routed = old.ProxyNodeID != ""
		}
		list.Accounts = slices.DeleteFunc(list.Accounts, func(a appAccountRecord) bool { return a.ID == id })
		if list.LastPick == id {
			list.LastPick = ""
		}
		return nil
	})
	if err == nil && routed {
		s.stopAccountNetworkLink(id)
	}
	return err
}

// appAccountDesktopTarget is an account's own instance of the app's
// desktop application, or the default one for the default window's sign-in.
func (s *Server) appAccountDesktopTarget(p pluginApp, id string) (desktopAppTarget, error) {
	if p.desktop == nil {
		return desktopAppTarget{}, errors.New(p.app.Title + " 没有桌面应用")
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return desktopAppTarget{}, err
	}
	a := list.find(id)
	if !validClaudeID(id) || a == nil {
		return desktopAppTarget{}, errors.New("账号不存在，请刷新后重试")
	}
	// The default window's sign-in opens the default window itself.
	if a.isDefault() {
		return *p.desktop, nil
	}
	home, err := s.linuxTemplate(appAccountHome(p.app.App, id))
	if err != nil {
		return desktopAppTarget{}, err
	}
	target := *p.desktop
	target.account = &appAccountLaunch{app: p.app.App, id: id, record: p.desktop.id, home: home, spec: p, node: a.ProxyNodeID, userArgs: slices.Clone(a.LaunchArgs)}
	target.id = appAccountInstance(p.desktop.plugin, p.desktop.app.ID, id)
	target.account.args, target.account.env = appAccountLaunchValues(p.app.Launch, home)
	return target, nil
}

// appAccountLaunchValues puts the account's home into what the plugin
// declared; the manifest check allows no other variable.
func appAccountLaunchValues(launch *hostbridge.AccountLaunch, home string) ([]string, map[string]string) {
	args, env := []string{}, map[string]string{}
	if launch == nil {
		return args, env
	}
	for _, value := range launch.Args {
		args = append(args, strings.ReplaceAll(value, hostbridge.AccountHomeVariable, home))
	}
	for name, value := range launch.Env {
		env[name] = strings.ReplaceAll(value, hostbridge.AccountHomeVariable, home)
	}
	return args, env
}

// serveAppAccountDesktop serves the display, clipboard, input and state of
// an account's own instance, as /api/desktop-apps serves the default one.
func (s *Server) serveAppAccountDesktop(w http.ResponseWriter, r *http.Request) {
	p, ok := s.pluginApp(r.PathValue("app"))
	if !ok || p.desktop == nil {
		http.Error(w, "没有这个应用，或提供它的插件没有启用", http.StatusNotFound)
		return
	}
	target, err := s.appAccountDesktopTarget(p, r.PathValue("account"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	action := r.PathValue("action")
	get := map[string]bool{"status": true, "vnc": true, "vnc-credentials": true, "clipboard": true, "input": true}
	post := map[string]bool{"start": true, "stop": true, "resize": true}
	if r.Method == http.MethodGet && !get[action] || r.Method == http.MethodPost && !post[action] {
		http.NotFound(w, r)
		return
	}
	s.serveDesktopApp(w, r, target, action)
}

// runAppAccountHelper runs app-account.py in the environment.
func (s *Server) runAppAccountHelper(ctx context.Context, command string, spec map[string]any) (map[string]any, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var output, errors_ bytes.Buffer
	var runErr error
	if s.appAccounts.helper != nil {
		var out []byte
		out, runErr = s.appAccounts.helper(ctx, command, data)
		output.Write(out)
	} else {
		script := "exec python3 -I - " + command + " " + base64.StdEncoding.EncodeToString(data)
		cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", script)
		cmd.Stdin = strings.NewReader(appAccountHelper)
		cmd.Stdout, cmd.Stderr = &output, &errors_
		runErr = cmd.Run()
	}
	var reply map[string]any
	if json.Unmarshal(output.Bytes(), &reply) != nil {
		if runErr == nil {
			runErr = errors.New("no answer")
		}
		return nil, executionFailure("准备账号目录", runErr, errors_.String())
	}
	if ok, _ := reply["ok"].(bool); !ok {
		message, _ := reply["error"].(string)
		return nil, fmt.Errorf("准备账号目录失败：%s", message)
	}
	return reply, nil
}

// prepareAppAccountHome makes the account's home and its links before
// anything of the account starts, and records what the user should know.
func (s *Server) prepareAppAccountHome(ctx context.Context, p pluginApp, id string) error {
	shared, passthrough := []map[string]string{}, []string{}
	if p.app.Home != nil {
		for _, item := range p.app.Home.Shared {
			shared = append(shared, map[string]string{"path": item.Path, "kind": item.Kind})
		}
		passthrough = append(passthrough, p.app.Home.Passthrough...)
	}
	reply, err := s.runAppAccountHelper(ctx, "prepare", map[string]any{"app": p.app.App, "id": id, "shared": shared, "passthrough": passthrough})
	if err != nil {
		return err
	}
	s.registerAccountClients(ctx)
	var notices []appAccountNotice
	if raw, err := json.Marshal(reply["notices"]); err == nil {
		_ = json.Unmarshal(raw, &notices)
	}
	if len(notices) == 0 {
		return nil
	}
	return s.changeAppAccounts(p.app.App, func(list *appAccountList) error {
		if a := list.find(id); a != nil {
			a.Notices = append(a.Notices, notices...)
			if len(a.Notices) > 20 {
				a.Notices = a.Notices[len(a.Notices)-20:]
			}
		}
		return nil
	})
}

// appAccountTerminalScript runs the app's terminal program, or command, in
// the account's home, from the project folder, and ends with it. See
// agentTerminalScript, which every terminal of an agent shares.
func appAccountTerminalScript(p pluginApp, home, workspace string, command []string) string {
	return agentTerminalScript(p, home, workspace, command, nil, agentScriptOptions{})
}

// appAccountTerminalHome prepares an account's home and names it as the
// environment writes it. The default window's sign-in keeps the real home,
// which is never prepared: it is the user's own.
func (s *Server) appAccountTerminalHome(ctx context.Context, p pluginApp, a appAccountRecord) (string, error) {
	if a.isDefault() {
		return s.linuxTemplate("/home/cage")
	}
	if err := s.prepareAppAccountHome(ctx, p, a.ID); err != nil {
		return "", err
	}
	return s.linuxTemplate(appAccountHome(p.app.App, a.ID))
}

// startAppAccountTerminal opens a workbench terminal running the app's
// terminal program, or command, for an account: an agent's terminal, as
// the terminal menu opens (agent_terminal.go).
func (s *Server) startAppAccountTerminal(ctx context.Context, p pluginApp, id, workspace string, command []string) (map[string]any, error) {
	if id == "" {
		return nil, errors.New("账号不存在，请刷新后重试")
	}
	// Starting a new chat from an account card follows the same preference
	// as the project menu. The adapter's sign-in command is independent.
	if command == nil && s.cliDisabled(p.app.App) {
		return nil, errors.New("此 CLI 已在设置中停用，请选择其他来源")
	}
	launch := agentLaunch{account: id, workspace: workspace, command: command}
	if command != nil {
		launch.title = p.app.Title + " 登录"
	}
	session, err := s.startAgentTerminal(ctx, p, launch)
	if err != nil {
		return nil, err
	}
	return session.summary(), nil
}

// registerAccountClients gives a home just prepared the search tools at
// once, before the app starts in it, instead of at the next refresh. The
// app starts anyway if this fails; the refresh tries again.
func (s *Server) registerAccountClients(ctx context.Context) {
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	if tools == nil || !tools.serving || s.appAccounts.helper != nil {
		return
	}
	token, err := s.hostToolsToken()
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		err = s.writeHostToolsConfigFor(ctx, token, "add", tools)
	}
	if err != nil {
		diagnostics.Log("warn", "app-accounts", "search tools for a new account: "+err.Error())
	}
}
