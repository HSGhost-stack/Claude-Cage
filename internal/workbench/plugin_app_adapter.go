package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// pluginApp is an application whose accounts a plugin describes, as this
// Cage can use it now. Problem says why it cannot, if it cannot.
type pluginApp struct {
	plugin   string
	manifest hostbridge.Manifest
	app      hostbridge.AccountsApp
	// desktop is the desktop application each account opens, when there is
	// one and its plugin is installed and turned on.
	desktop *desktopAppTarget
	adapter *hostbridge.External
	problem string
	// problemCode and problemDetail say the same for the interface to
	// translate: duplicate_app, duplicate_command, app_missing,
	// adapter_stopped or tool_missing, with the name involved.
	problemCode, problemDetail string
	// accountless is an application a client declaration alone describes
	// (agents.go): it has a terminal program or a window but no accounts
	// and no adapter, and runs with the real home's sign-in. pluginApps
	// never lists one.
	accountless bool
	// standalone is a terminal-only declaration, without an MCP client.
	standalone *hostbridge.CLIApp
}

// pluginApps lists the plugin applications with accounts, in plugin then
// manifest order. Of two plugins naming the same app, the first by name
// keeps it.
func (s *Server) pluginApps() []pluginApp {
	entries, err := os.ReadDir(s.hostPluginDir())
	if err != nil {
		return nil
	}
	s.mu.Lock()
	var running []*hostbridge.External
	if s.hostTools != nil {
		running = slices.Clone(s.hostTools.plugins)
	}
	s.mu.Unlock()
	var apps []pluginApp
	for _, entry := range entries {
		manifest, ok := s.hostViewManifest(entry.Name())
		if !ok || !manifest.HasRole(accounts.Role) {
			continue
		}
		var adapter *hostbridge.External
		for _, plugin := range running {
			if plugin.Manifest.Name == manifest.Name {
				adapter = plugin
			}
		}
		for _, app := range manifest.Accounts() {
			p := pluginApp{plugin: manifest.Name, manifest: manifest, app: app, adapter: adapter}
			switch {
			case slices.ContainsFunc(apps, func(o pluginApp) bool { return o.app.App == app.App }):
				p.setProblem("duplicate_app", app.App, "另一个插件已经提供了同名应用 "+app.App)
			case slices.ContainsFunc(apps, func(o pluginApp) bool { return o.app.CommandName() == app.CommandName() }):
				p.setProblem("duplicate_command", app.CommandName(), "另一个插件已经使用了命令 "+app.CommandName())
			}
			if app.DesktopApp != "" {
				owner, id := app.DesktopAppRef(manifest.Name)
				if target, ok := s.desktopAppTarget(owner, id); ok {
					p.desktop = &target
				} else if p.problem == "" {
					p.setProblem("app_missing", owner, "应用未安装：请先安装并启用插件 "+owner)
				}
			}
			if p.problem == "" {
				code, detail, text := pluginAppAdapterProblem(adapter, app)
				p.setProblem(code, detail, text)
			}
			apps = append(apps, p)
		}
	}
	return apps
}

func (p *pluginApp) setProblem(code, detail, text string) {
	p.problemCode, p.problemDetail, p.problem = code, detail, text
}

// pluginAppAdapterProblem says why the adapter cannot be asked now.
func pluginAppAdapterProblem(adapter *hostbridge.External, app hostbridge.AccountsApp) (code, detail, text string) {
	if adapter == nil || !adapter.Running() {
		return "adapter_stopped", "", "账号插件尚未运行：请先启动环境，或在插件页查看原因"
	}
	need := slices.Clone(accounts.RequiredTools)
	for _, extension := range app.Extensions {
		need = append(need, accounts.ExtensionTools[extension]...)
	}
	for _, tool := range need {
		if !adapter.OffersRoleTool(tool) {
			return "tool_missing", tool, "账号插件缺少工具 " + tool + "，请更新插件"
		}
	}
	return "", "", ""
}

// declaredSearchClients are the assistant applications given the computer
// server: those plugins declare, by plugin name (an accounts plugin's
// searchClient, then contributes.clients), and then Cage's own for any
// application no plugin declared. Of two plugins declaring one application
// the first keeps it; a plugin's declaration replaces Cage's whole.
func (s *Server) declaredSearchClients() []hostbridge.SearchClientSpec {
	clients := []hostbridge.SearchClientSpec{}
	declared := map[string]string{}
	add := func(plugin string, spec hostbridge.SearchClientSpec) {
		if first, ok := declared[spec.App]; ok {
			logClientConflict(spec.App, first, plugin)
			return
		}
		declared[spec.App] = plugin
		clients = append(clients, spec)
	}
	entries, _ := os.ReadDir(s.hostPluginDir())
	for _, entry := range entries {
		manifest, ok := s.hostViewManifest(entry.Name())
		if !ok {
			continue
		}
		if manifest.HasRole(accounts.Role) {
			for _, app := range manifest.Accounts() {
				if app.SearchClient == nil {
					continue
				}
				spec := hostbridge.SearchClientSpec{App: app.App, MCPConfig: app.SearchClient.MCPConfig, Route: app.SearchClient.Route, Always: true}
				if app.DesktopApp != "" {
					spec.DesktopRecord = desktopAppRecord(app.DesktopAppRef(manifest.Name))
				}
				add(manifest.Name, spec)
			}
		}
		for _, client := range manifest.Clients() {
			add(manifest.Name, clientSpec(manifest.Name, client))
		}
		for _, cli := range manifest.CLIApps() {
			if client := cli.SearchClient; client != nil {
				// As for ordinary client declarations, only register after
				// the application itself has created its settings directory.
				add(manifest.Name, hostbridge.SearchClientSpec{App: cli.App, MCPConfig: client.MCPConfig, Route: client.Route})
			}
		}
	}
	for _, client := range builtinClients() {
		if _, ok := declared[client.App]; !ok {
			clients = append(clients, clientSpec("", client))
		}
	}
	return clients
}

// clientSpec is a declaration as the configuration program receives it.
func clientSpec(plugin string, c hostbridge.ClientDeclaration) hostbridge.SearchClientSpec {
	spec := hostbridge.SearchClientSpec{App: c.App, MCPConfig: c.MCPConfig, Route: c.Route}
	if c.DesktopApp != "" {
		spec.DesktopRecord = desktopAppRecord(c.DesktopAppRef(plugin))
	}
	return spec
}

// desktopAppRecord is where the environment keeps the installation record
// of a plugin's desktop application, which names its command once it is
// installed. The path is known whether or not that plugin is installed.
func desktopAppRecord(plugin, app string) string {
	return "/usr/local/lib/desktop-apps/" + desktopAppInstance(plugin, app) + "/app.json"
}

//go:embed clients/builtin.json
var builtinClientsJSON []byte

// builtinClients are the declarations Cage ships, for the assistant
// applications it knows without a plugin's help.
var builtinClients = sync.OnceValue(func() []hostbridge.ClientDeclaration {
	var list []hostbridge.ClientDeclaration
	if err := json.Unmarshal(builtinClientsJSON, &list); err != nil {
		diagnostics.Log("error", "host-tools", "built-in client declarations: "+err.Error())
		return nil
	}
	return slices.DeleteFunc(list, func(c hostbridge.ClientDeclaration) bool {
		if err := c.Check("built-in clients", nil); err != nil {
			diagnostics.Log("error", "host-tools", err.Error())
			return true
		}
		return false
	})
})

// clientConflicts remembers which repeated declarations were logged, so
// the check every minute does not repeat them.
var clientConflicts sync.Map

func logClientConflict(app, first, other string) {
	if _, seen := clientConflicts.LoadOrStore(app+"\x00"+first+"\x00"+other, true); !seen {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("client %s is declared by plugins %s and %s; using %s", app, first, other, first))
	}
}

func (s *Server) pluginApp(app string) (pluginApp, bool) {
	for _, p := range s.pluginApps() {
		if p.app.App == app {
			return p, true
		}
	}
	return pluginApp{}, false
}

// pluginAppByCommand finds the app whose terminal command is word.
func (s *Server) pluginAppByCommand(word string) (pluginApp, bool) {
	for _, p := range s.pluginApps() {
		if p.app.CommandName() == word {
			return p, true
		}
	}
	return pluginApp{}, false
}

// appIdentity and appQuota are the role tools' answers, checked.
type appIdentity struct {
	LoggedIn     bool   `json:"logged_in"`
	Email        string `json:"email"`
	Organization string `json:"organization"`
	Plan         string `json:"plan"`
	Display      string `json:"display"`
}

type appQuota struct {
	Status  string            `json:"status"`
	Scope   string            `json:"scope"`
	Windows []accounts.Window `json:"windows"`
}

type appEvent struct {
	Kind  string `json:"kind"`
	Model string `json:"model"`
	At    int64  `json:"at"`
}

// accountArgument is what every role call receives about the account.
func (s *Server) accountArgument(app, account string) (map[string]any, error) {
	home := "/home/cage"
	if account != "" {
		home = appAccountHome(app, account)
	}
	rendered, err := s.linuxTemplate(home)
	if err != nil {
		return nil, err
	}
	id := account
	if id == "" {
		id = "default"
	}
	return map[string]any{"account": map[string]any{"id": id, "home": rendered, "default": account == ""}}, nil
}

// callAccountRole calls a role tool for one account ("" is the default
// instance) and decodes its structured answer. The call runs where the
// account's traffic leaves from (see accountAdapter).
func (s *Server) callAccountRole(ctx context.Context, p pluginApp, tool, account string, out any) error {
	adapter, done, err := s.accountAdapter(ctx, p, account)
	if err != nil {
		return err
	}
	defer done()
	return s.callAdapterRole(ctx, adapter, p, tool, account, out)
}

// callAdapterRole makes one role call on the adapter given.
func (s *Server) callAdapterRole(ctx context.Context, adapter *hostbridge.External, p pluginApp, tool, account string, out any) error {
	arguments, err := s.accountArgument(p.app.App, account)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(arguments)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := adapter.CallForRole(ctx, tool, raw)
	if err != nil {
		return err
	}
	return decodeRoleResult(result, out)
}

func decodeRoleResult(result *mcp.CallToolResult, out any) error {
	if result.IsError {
		var text []string
		for _, content := range result.Content {
			if t, ok := content.(*mcp.TextContent); ok {
				text = append(text, t.Text)
			}
		}
		if len(text) == 0 {
			return errors.New("账号插件报告了错误")
		}
		return errors.New(strings.Join(text, "\n"))
	}
	if result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}
	// An adapter may answer in text only, as one JSON object.
	for _, content := range result.Content {
		if t, ok := content.(*mcp.TextContent); ok && json.Unmarshal([]byte(t.Text), out) == nil {
			return nil
		}
	}
	return errors.New("账号插件没有返回可识别的结果")
}

// checkIdentity holds an identity to Claude's standard: a plain address
// that round-trips through the mail parser, or no sign-in.
func checkIdentity(identity appIdentity) appIdentity {
	identity.Email = accounts.NormalizeEmail(identity.Email)
	clip := func(v string) string {
		v = strings.TrimSpace(v)
		if len(v) > 200 || strings.ContainsAny(v, "\x00\r\n") {
			return ""
		}
		return v
	}
	identity.Organization, identity.Plan, identity.Display = clip(identity.Organization), clip(identity.Plan), clip(identity.Display)
	if identity.Email == "" {
		identity.LoggedIn = false
	}
	return identity
}

var appQuotaStatuses = []string{accounts.StatusReported, accounts.StatusPartial, accounts.StatusUnavailable, accounts.StatusNotApplicable, accounts.StatusError}

// appQuotaSkew is how far ahead of the workbench's clock an adapter's
// reading may be stamped, as the environment's clock can drift from the
// host's: such a reading counts as taken now.
const appQuotaSkew = 2 * time.Minute

// checkQuota drops what does not hold: an unknown status is an error, a
// window must be valid, of a kind the manifest names, and observed no
// later than now (within appQuotaSkew, then counted as now).
func checkQuota(reading appQuota, kinds []string, now time.Time) appQuota {
	if !slices.Contains(appQuotaStatuses, reading.Status) {
		return appQuota{Status: accounts.StatusError}
	}
	var windows []accounts.Window
	for _, w := range reading.Windows {
		if len(windows) == 32 || !w.Valid() || !slices.Contains(kinds, w.Kind) || w.Key == "" || len(w.Key) > 80 || len(w.Label) > 80 ||
			w.ObservedAt <= 0 || w.ObservedAt > now.Add(appQuotaSkew).Unix() || math.IsInf(w.Remaining, 0) {
			continue
		}
		w.ObservedAt = min(w.ObservedAt, now.Unix())
		windows = append(windows, w)
	}
	reading.Windows = windows
	if len(reading.Scope) > 80 {
		reading.Scope = ""
	}
	return reading
}

// pluginAppAdapter is an app plugin's adapter: the manifest says what the
// app is, the accounts role answers who is signed in and what is left.
type pluginAppAdapter struct {
	s *Server
	p pluginApp
}

func (a pluginAppAdapter) info() appAccountInfo {
	login := []string{"terminal"}
	if a.p.app.Login.Kind == hostbridge.LoginDesktop {
		login = []string{"desktop"}
	}
	extensions := a.p.app.Extensions
	if extensions == nil {
		extensions = []string{}
	}
	info := appAccountInfo{App: a.p.app.App, Title: a.p.app.Title, Command: a.p.app.CommandName(), Panel: "app-accounts",
		Login: login, Extensions: extensions, Plugin: a.p.plugin, Desktop: a.p.app.DesktopApp != "", CLI: a.p.app.CLI != nil,
		Problem: a.p.problem, ProblemCode: a.p.problemCode, ProblemDetail: a.p.problemDetail, Egress: a.s.accountDesktopsSupported()}
	if a.p.desktop != nil {
		info.DesktopPlugin, info.DesktopAppID = a.p.desktop.plugin, a.p.desktop.app.ID
	}
	if roster, err := a.s.cliAccountRoster(); err == nil {
		_, shadowed := roster.byCLIName(info.Command)
		info.CommandShadowed = shadowed == nil
	}
	return info
}

func (a pluginAppAdapter) snapshot(context.Context) (appAccountsEntry, error) {
	a.s.appAccounts.mu.Lock()
	list, err := a.s.loadAppAccounts(a.p.app.App)
	reading, read := a.s.appAccounts.defaults[a.p.app.App]
	a.s.appAccounts.mu.Unlock()
	if err != nil {
		return appAccountsEntry{}, err
	}
	entry := appAccountsEntry{appAccountInfo: a.info(), Scheduling: list.Scheduling, Accounts: make([]appAccountView, len(list.Accounts)),
		UnknownFields: list.unknownFields(), LastSwitch: list.LastSwitch}
	if a.p.desktop != nil {
		entry.DesktopLaunchArgs = a.s.desktopAppLaunchArgs(desktopAppTargetKey(*a.p.desktop))
	}
	if read {
		reading.Windows = slices.Clone(reading.Windows)
		if reading.Windows == nil {
			reading.Windows = []accounts.Window{}
		}
		// One account per window: while the joined one is listed, another
		// sign-in there is not offered too.
		reading.Listed = list.bySubject(reading.subject) != nil || list.defaultAccount() != nil
		entry.Default = &reading
	}
	for i, c := range list.Accounts {
		view := appAccountView{ID: c.ID, Number: c.Number, Name: c.Name, Label: c.Label, Enabled: c.Enabled, Status: c.Status,
			Email: c.Email, Organization: c.Organization, Plan: c.Plan, HandoffGroup: c.HandoffGroup, Windows: c.Windows,
			UsageStatus: c.UsageStatus, UsageCheckedAt: c.UsageCheckedAt, Scope: c.Scope, Notices: c.Notices, Source: c.Source, ProxyNodeID: c.ProxyNodeID, LaunchArgs: slices.Clone(c.LaunchArgs)}
		if view.Windows == nil {
			view.Windows = []accounts.Window{}
		}
		if a.p.desktop != nil {
			view.DesktopInstanceID = appAccountInstanceOf(a.p, c)
		}
		entry.Accounts[i] = view
	}
	return entry, nil
}
