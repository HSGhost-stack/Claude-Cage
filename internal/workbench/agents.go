package workbench

import (
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The agent registry: every agent tool the workbench knows, in one list.
//
// Claude is the first agent and keeps its own code. Every other agent is
// described by data, never by code that names it: a client declaration
// (Cage's own in clients/builtin.json, or a plugin's contributes.clients)
// says where the application keeps its MCP servers and instructions and,
// with cli, what its terminal program is; an accounts plugin
// (contributes.accounts) adds several accounts, their quota and their
// scheduling. The registry joins the three by application name, so the
// rest of the workbench, the interface included, asks one question, "which
// agents are there and what can each do", instead of testing for a name.
//
// Adding an agent is adding a declaration. A feature Claude has that the
// registry does not yet offer the others is a capability missing from
// their list below, not a place to add another special case.

// Capabilities an agent may have. The interface shows a feature for the
// agents that list it.
const (
	// agentTerminal: its terminal program opens in a workbench tab and by
	// `cage <command>`.
	agentCapTerminal = "terminal"
	// agentCapResume: a new terminal can continue the folder's most recent
	// conversation.
	agentCapResume = "resume"
	// agentCapDesktop: it has a desktop application in the environment.
	agentCapDesktop = "desktop"
	// agentCapAccounts: several accounts side by side, each with its own
	// sign-in.
	agentCapAccounts = "accounts"
	// agentCapQuota: what is left of each account's quota is read.
	agentCapQuota = "quota"
	// agentCapScheduling: new work is given an account by the scheduling
	// the user chose.
	agentCapScheduling = "scheduling"
	// agentCapAutoSwitch: work moves on to another account once one is
	// confirmed used up.
	agentCapAutoSwitch = "auto_switch"
	// agentCapHandoff: the conversation itself moves with the switch.
	agentCapHandoff = "handoff"
	// agentCapEgress: each account may leave by a proxy node of its own.
	agentCapEgress = "egress"
	// agentCapSearch: it is given the computer server and asked to search
	// projects with the search tools.
	agentCapSearch = "project_search"
	// agentCapSearchHook: its own search tools are intercepted, not only
	// discouraged by instructions.
	agentCapSearchHook = "search_hook"
	// agentCapProjectServers: forwarded MCP servers are registered for one
	// project only.
	agentCapProjectServers = "project_servers"
	// agentCapSessions: its conversations are listed, archived and resumed
	// from the workbench.
	agentCapSessions = "sessions"
	// agentCapMobile: a paired phone can use it: Claude's conversations,
	// another agent's terminal.
	agentCapMobile = "mobile"
	// agentCapTokenStats: its local token counts are collected.
	agentCapTokenStats = "token_stats"
)

// claudeAgentID names the built-in agent.
const claudeAgentID = "claude"

// agentTerminalInfo is how a new terminal of the agent is asked for: the
// kind to post to /api/terminals, with the agent's id when the kind is
// agentTerminalKind.
type agentTerminalInfo struct {
	Kind string `json:"kind"`
	// Resume: the request may ask to continue the most recent conversation.
	Resume bool `json:"resume,omitempty"`
}

// agentInfo is one agent as the interface and `cage agent` see it.
type agentInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Builtin is Claude: Cage's own adapter, with routes and pages of its
	// own.
	Builtin bool `json:"builtin"`
	// Source is the plugin that describes the agent; empty for Cage's own
	// declarations.
	Source string `json:"source,omitempty"`
	// Command is the word after `cage` that starts its terminal program.
	Command         string `json:"command,omitempty"`
	NPM             string `json:"npm,omitempty"`
	CommandShadowed bool   `json:"command_shadowed,omitempty"`
	// Accounts: the agent keeps several accounts, listed by
	// /api/claude-accounts for Claude and /api/app-accounts for the others.
	Accounts bool `json:"accounts"`
	// Panel is the page that manages its accounts.
	Panel    string             `json:"panel,omitempty"`
	Terminal *agentTerminalInfo `json:"terminal,omitempty"`
	// DesktopPlugin and DesktopAppID name its desktop application.
	DesktopPlugin string   `json:"desktop_plugin,omitempty"`
	DesktopAppID  string   `json:"desktop_app_id,omitempty"`
	Capabilities  []string `json:"capabilities"`
	// Problem says why the agent cannot be used now, as an accounts
	// application's does.
	Problem       string `json:"problem,omitempty"`
	ProblemCode   string `json:"problem_code,omitempty"`
	ProblemDetail string `json:"problem_detail,omitempty"`
}

// claudeAgentInfo describes the built-in agent. Its features are served by
// Claude's own code; the list says which, so that the interface treats it
// as it treats every other agent.
func claudeAgentInfo() agentInfo {
	return agentInfo{ID: claudeAgentID, Title: "Claude", Builtin: true, Command: claudeAgentID, Accounts: true, Panel: "claude-accounts",
		Terminal: &agentTerminalInfo{Kind: "claude", Resume: true},
		Capabilities: []string{agentCapTerminal, agentCapResume, agentCapDesktop, agentCapAccounts, agentCapQuota, agentCapScheduling,
			agentCapAutoSwitch, agentCapHandoff, agentCapEgress, agentCapSearch, agentCapSearchHook, agentCapProjectServers,
			agentCapSessions, agentCapMobile, agentCapTokenStats}}
}

// declaredAgentApps are the applications a client declaration alone makes
// agents: declared by a plugin (by plugin name) or by Cage, and not taken
// by an accounts plugin, whose application of the same name replaces the
// declaration whole. They have no accounts: their terminal program runs
// with the real home's sign-in.
func (s *Server) declaredAgentApps(taken []pluginApp) []pluginApp {
	var apps []pluginApp
	known := func(app string) bool {
		return slices.ContainsFunc(taken, func(p pluginApp) bool { return p.app.App == app }) ||
			slices.ContainsFunc(apps, func(p pluginApp) bool { return p.app.App == app })
	}
	add := func(plugin string, c hostbridge.ClientDeclaration, standalone *hostbridge.CLIApp) {
		if known(c.App) {
			return
		}
		p := pluginApp{plugin: plugin, accountless: true, standalone: standalone,
			app: hostbridge.AccountsApp{App: c.App, Title: c.DisplayTitle(), Command: c.Command, DesktopApp: c.DesktopApp, CLI: c.CLI}}
		if c.DesktopApp != "" {
			owner, id := c.DesktopAppRef(plugin)
			if target, ok := s.desktopAppTarget(owner, id); ok {
				p.desktop = &target
			} else if c.CLI == nil || strings.HasPrefix(c.CLI.Command[0], "/") {
				// A terminal program named by its path comes with the
				// application; one found on the PATH may be there without.
				p.setProblem("app_missing", owner, "应用未安装：请先安装并启用插件 "+owner)
			}
		}
		if p.problem == "" && c.CLI != nil {
			command := c.CommandName()
			used := func(o pluginApp) bool { return o.app.CLI != nil && o.app.CommandName() == command }
			if slices.ContainsFunc(taken, used) || slices.ContainsFunc(apps, used) {
				p.setProblem("duplicate_command", command, "另一个插件已经使用了命令 "+command)
			}
		}
		apps = append(apps, p)
	}
	entries, _ := os.ReadDir(s.hostPluginDir())
	for _, entry := range entries {
		manifest, ok := s.hostViewManifest(entry.Name())
		if !ok {
			continue
		}
		for _, client := range manifest.Clients() {
			add(manifest.Name, client, nil)
		}
		for _, cli := range manifest.CLIApps() {
			add(manifest.Name, hostbridge.ClientDeclaration{App: cli.App, Title: cli.Title, CLI: &cli.AccountCLI}, &cli)
		}
	}
	for _, client := range builtinClients() {
		add("", client, nil)
	}
	return apps
}

// agentApps lists every agent besides Claude: the applications with
// accounts, then the declared ones without.
func (s *Server) agentApps() []pluginApp {
	apps := s.pluginApps()
	return append(apps, s.declaredAgentApps(apps)...)
}

// agentApp finds an agent other than Claude by its application name.
func (s *Server) agentApp(app string) (pluginApp, bool) {
	for _, p := range s.agentApps() {
		if p.app.App == app {
			return p, true
		}
	}
	return pluginApp{}, false
}

// agentAppByCommand finds the agent whose terminal command is word: an
// accounts application (which may open a window instead of a terminal
// program), or a declared one with a terminal program.
func (s *Server) agentAppByCommand(word string) (pluginApp, bool) {
	for _, p := range s.agentApps() {
		if p.app.CommandName() == word && (!p.accountless || p.app.CLI != nil) && p.problemCode != "duplicate_command" {
			return p, true
		}
	}
	return pluginApp{}, false
}

// agentInfoOf describes an agent other than Claude.
func (s *Server) agentInfoOf(p pluginApp) agentInfo {
	info := agentInfo{ID: p.app.App, Title: p.app.Title, Source: p.plugin, Accounts: !p.accountless,
		Problem: p.problem, ProblemCode: p.problemCode, ProblemDetail: p.problemDetail,
	}
	if p.standalone != nil {
		info.NPM = p.standalone.NPM
	}
	if p.standalone == nil || p.standalone.SearchClient != nil {
		info.Capabilities = append(info.Capabilities, agentCapSearch)
	}
	if p.app.CLI != nil {
		info.Command = p.app.CommandName()
		info.Terminal = &agentTerminalInfo{Kind: agentTerminalKind, Resume: len(p.app.CLI.Resume) > 0}
		info.Capabilities = append(info.Capabilities, agentCapTerminal, agentCapMobile)
		if info.Terminal.Resume {
			info.Capabilities = append(info.Capabilities, agentCapResume)
		}
	}
	if p.app.DesktopApp != "" {
		info.Capabilities = append(info.Capabilities, agentCapDesktop)
		owner, id := p.app.DesktopAppRef(p.plugin)
		info.DesktopPlugin, info.DesktopAppID = owner, id
	}
	if !p.accountless {
		info.Panel = "app-accounts"
		info.Command = p.app.CommandName()
		info.Capabilities = append(info.Capabilities, agentCapAccounts, agentCapScheduling)
		if p.app.Quota != nil {
			info.Capabilities = append(info.Capabilities, agentCapQuota)
			if p.app.DesktopApp != "" {
				info.Capabilities = append(info.Capabilities, agentCapAutoSwitch)
			}
		}
		if s.accountDesktopsSupported() {
			info.Capabilities = append(info.Capabilities, agentCapEgress)
		}
		// What the plugin's adapter adds, by the extensions it declares.
		if slices.Contains(p.app.Extensions, accounts.ExtensionHandoff) {
			info.Capabilities = append(info.Capabilities, agentCapHandoff)
		}
		if slices.Contains(p.app.Extensions, accounts.ExtensionTokenStats) {
			info.Capabilities = append(info.Capabilities, agentCapTokenStats)
		}
	}
	if info.Command != "" {
		if roster, err := s.cliAccountRoster(); err == nil {
			_, shadowed := roster.byCLIName(info.Command)
			info.CommandShadowed = shadowed == nil
		}
	}
	return info
}

// agentInfos lists every agent, Claude first.
func (s *Server) agentInfos() []agentInfo {
	agents := []agentInfo{claudeAgentInfo()}
	for _, p := range s.agentApps() {
		agents = append(agents, s.agentInfoOf(p))
	}
	return agents
}

// GET /api/agents lists the agents, for the interface to offer each where
// its capabilities say it belongs. Accounts stay with the account routes.
func (s *Server) listAgents(w http.ResponseWriter, _ *http.Request) {
	jsonReply(w, struct {
		Agents []agentInfo    `json:"agents"`
		CLI    cliPreferences `json:"cli"`
	}{s.agentInfos(), s.cliPreferences()})
}
