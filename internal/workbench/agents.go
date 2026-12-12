package workbench

import (
	"net/http"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/kballard/go-shellquote"
)

// The agent registry: every agent tool the workbench knows, in one list.
//
// Claude is the first agent and keeps its own code. Every other agent is
// described by data, never by code that names it: a client declaration
// (Cage's own in clients/builtin.json, or a plugin's contributes.clients)
// says where the application keeps its MCP servers and instructions and,
// with cli, what its terminal program is; an accounts plugin
// (contributes.accounts) adds several accounts, their quota and their
// scheduling. Standalone CLI packages and conversation readers join
// these declarations by application name (agent_composition.go), so the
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
	agentCapTerminal     = "terminal"
	agentCapPrivateLogin = "private_login"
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
	// agentCapHandoffByID: the accounts adapter can copy and resume the
	// specific conversation selected in a project's history.
	agentCapHandoffByID = "handoff_by_id"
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
	Command string `json:"command"`
	Kind    string `json:"kind"`
	// Resume: the request may ask to continue the most recent conversation.
	Resume bool `json:"resume,omitempty"`
}

// agentInfo is one agent as the interface and `cage agent` see it.
type agentInfo struct {
	LoginURLs []string `json:"login_urls,omitempty"`
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	// Builtin is Claude: Cage's own adapter, with routes and pages of its
	// own.
	Builtin bool `json:"builtin"`
	// Source is the plugin that describes the agent; empty for Cage's own
	// declarations.
	Source         string               `json:"source,omitempty"`
	Providers      map[string]string    `json:"providers,omitempty"`
	ProviderIssues []agentProviderIssue `json:"provider_issues,omitempty"`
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
	DesktopTitle  string   `json:"desktop_title,omitempty"`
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
	return agentInfo{ID: claudeAgentID, Title: "Claude", DesktopTitle: "Claude Desktop", Builtin: true, Command: claudeAgentID, Accounts: true, Panel: "claude-accounts",
		Terminal: &agentTerminalInfo{Kind: claudeAgentID, Command: claudeAgentID, Resume: true},
		Capabilities: []string{agentCapTerminal, agentCapResume, agentCapDesktop, agentCapAccounts, agentCapQuota, agentCapScheduling,
			agentCapAutoSwitch, agentCapHandoff, agentCapPrivateLogin, agentCapEgress, agentCapSearch, agentCapSearchHook, agentCapProjectServers,
			agentCapSessions, agentCapMobile, agentCapTokenStats}}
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
		Providers: p.providers, ProviderIssues: p.issues,
		Problem: p.problem, ProblemCode: p.problemCode, ProblemDetail: p.problemDetail,
	}
	if p.standalone != nil {
		info.NPM = p.standalone.NPM
	}
	if p.app.SearchClient != nil {
		info.Capabilities = append(info.Capabilities, agentCapSearch)
	}
	if p.app.CLI != nil {
		info.Command = p.app.CommandName()
		info.Terminal = &agentTerminalInfo{Kind: agentTerminalKind, Command: shellquote.Join(p.app.CLI.Command...), Resume: len(p.app.CLI.Resume) > 0}
		info.Capabilities = append(info.Capabilities, agentCapTerminal, agentCapMobile)
		if info.Terminal.Resume {
			info.Capabilities = append(info.Capabilities, agentCapResume)
		}
	}
	if urls := s.agentLoginURLs(p); len(urls) > 0 {
		info.LoginURLs = urls
		info.Capabilities = append(info.Capabilities, agentCapPrivateLogin)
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
		if handoffByIDSupported(p) {
			info.Capabilities = append(info.Capabilities, agentCapHandoffByID)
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
	registry := s.agentRegistry()
	for _, p := range registry.agents {
		agents = append(agents, s.agentInfoOf(p))
	}
	// Conversation readers are independent of a terminal or an accounts
	// provider. A read-only adapter still supports Cage's own metadata.
	for _, reader := range registry.readers {
		id := reader.app.App
		i := slices.IndexFunc(agents, func(a agentInfo) bool { return a.ID == id })
		if i < 0 {
			i = len(agents)
			agents = append(agents, agentInfo{ID: id, Title: id, Source: reader.plugin, Providers: map[string]string{}})
		}
		a := &agents[i]
		a.Providers[agentCapSessions] = reader.plugin
		a.ProviderIssues = append(a.ProviderIssues, reader.issues...)
		a.Capabilities = append(a.Capabilities, agentCapSessions)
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
