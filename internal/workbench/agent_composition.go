package workbench

import (
	"os"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Issues are scoped. A broken account adapter must remain visible on its
// account page without disabling an independently installed terminal.
type agentProviderIssue struct {
	Capability string `json:"capability"`
	Plugin     string `json:"plugin"`
	Code       string `json:"code"`
	Detail     string `json:"detail,omitempty"`
}

type agentRegistry struct {
	agents, accounts []pluginApp
	readers          []conversationApp
	clients          []hostbridge.SearchClientSpec
}

func (s *Server) agentApps() []pluginApp              { return s.agentRegistry().agents }
func (s *Server) pluginApps() []pluginApp             { return s.agentRegistry().accounts }
func (s *Server) conversationApps() []conversationApp { return s.agentRegistry().readers }
func (s *Server) declaredSearchClients() []hostbridge.SearchClientSpec {
	return s.agentRegistry().clients
}

// Build from enabled manifests on every lookup. Removing a provider reveals
// the next declaration without changing preferences or account records.
func (s *Server) agentRegistry() agentRegistry {
	running := map[string]*hostbridge.External{}
	s.mu.Lock()
	if s.hostTools != nil {
		for _, adapter := range s.hostTools.plugins {
			running[adapter.Manifest.Name] = adapter
		}
	}
	s.mu.Unlock()

	var registry agentRegistry
	var order []string
	byID := map[string]*agentParts{}
	parts := func(id string) *agentParts {
		if byID[id] == nil {
			byID[id] = &agentParts{}
			order = append(order, id)
		}
		return byID[id]
	}
	addClient := func(plugin string, c hostbridge.ClientDeclaration) {
		group := parts(c.App)
		group.clients = append(group.clients, pluginApp{plugin: plugin, accountless: true,
			app: hostbridge.AccountsApp{App: c.App, Title: c.DisplayTitle(), Command: c.Command, CLI: c.CLI, DesktopApp: c.DesktopApp,
				SearchClient: &hostbridge.SearchClient{MCPConfig: c.MCPConfig, Route: c.Route}}})
	}
	entries, _ := os.ReadDir(s.hostPluginDir()) // sorted by plugin name
	for _, entry := range entries {
		m, ok := s.hostViewManifest(entry.Name())
		if !ok {
			continue
		}
		adapter := running[m.Name]
		if m.HasRole(accounts.Role) {
			for _, app := range m.Accounts() {
				group := parts(app.App)
				if group.account != nil {
					group.issues = append(group.issues, agentProviderIssue{agentCapAccounts, m.Name, "duplicate_app", group.account.plugin})
					continue
				}
				p := &pluginApp{plugin: m.Name, manifest: m, app: app, adapter: adapter}
				p.setProblem(pluginAppAdapterProblem(adapter, app))
				group.account = p
			}
		}
		for _, cli := range m.CLIApps() {
			group := parts(cli.App)
			group.terminals = append(group.terminals, pluginApp{plugin: m.Name, accountless: true, standalone: &cli,
				app: hostbridge.AccountsApp{App: cli.App, Title: cli.Title, CLI: &cli.AccountCLI, SearchClient: cli.SearchClient}})
		}
		for _, c := range m.Clients() {
			addClient(m.Name, c)
		}
		if m.HasRole(conversations.Role) {
			for _, app := range m.Conversations() {
				registry.addReader(app, m.Name, adapter)
			}
		}
	}
	for _, c := range builtinClients() {
		addClient("", c)
	}

	// Preserve command precedence for account applications over clients.
	commands := map[string]string{}
	for _, withAccounts := range []bool{true, false} {
		for _, id := range order {
			group := byID[id]
			if id != claudeAgentID && (group.account != nil) == withAccounts {
				registry.addAgent(group.compose(s), group.account, commands)
			}
		}
	}
	return registry
}

func (r *agentRegistry) addAgent(p pluginApp, account *pluginApp, commands map[string]string) {
	if !p.accountless || p.app.CLI != nil {
		word := p.app.CommandName()
		if owner, exists := commands[word]; exists {
			p.setProblem("duplicate_command", word, "应用 "+owner+" 已经使用了命令 "+word)
			p.issues = append(p.issues, agentProviderIssue{"command", p.plugin, p.problemCode, owner})
		} else {
			commands[word] = p.app.App
		}
	}
	r.agents = append(r.agents, p)
	if account != nil {
		// Keep failures on the account routes, even if the independent CLI
		// works. A healthy account card launches the same CLI as the menu.
		if account.problem == "" {
			account = &p
		}
		r.accounts = append(r.accounts, *account)
	}
	if client := p.app.SearchClient; client != nil {
		spec := hostbridge.SearchClientSpec{App: p.app.App, MCPConfig: client.MCPConfig, Route: client.Route, Always: account != nil}
		if p.app.DesktopApp != "" {
			spec.DesktopRecord = desktopAppRecord(p.app.DesktopAppRef(p.plugin))
		}
		r.clients = append(r.clients, spec)
	}
}

// Existing read/send routes address one history by (app, account, id).
// Keep all sources of that reader together; never dispatch an identifier
// to a different adapter based on which one happens to be running.
func (r *agentRegistry) addReader(app hostbridge.ConversationsApp, plugin string, adapter *hostbridge.External) {
	if app.App == claudeAgentID {
		return
	}
	for i := range r.readers {
		reader := &r.readers[i]
		if reader.app.App == app.App {
			reader.issues = append(reader.issues, agentProviderIssue{agentCapSessions, plugin, "duplicate_app", reader.plugin})
			return
		}
	}
	reader := conversationApp{plugin: plugin, app: app, adapter: adapter}
	if adapter == nil || !adapter.Running() {
		reader.adapter = nil
		reader.issues = append(reader.issues, agentProviderIssue{agentCapSessions, plugin, "adapter_stopped", ""})
	}
	r.readers = append(r.readers, reader)
}

type agentParts struct {
	account            *pluginApp
	terminals, clients []pluginApp
	issues             []agentProviderIssue
}

// A cliApps entry owns its whole invocation, including package, executable
// and resume arguments. An accounts adapter owns the account homes, login,
// launch environment and role calls. A desktop reference is resolved
// relative to the declaration that supplied it, never to the CLI owner.
func (g *agentParts) compose(s *Server) pluginApp {
	providers := map[string]string{}
	candidates := slices.Clone(g.terminals)
	if a := g.account; a != nil {
		providers[agentCapAccounts] = a.plugin
		candidates = append(candidates, *a)
	}
	candidates = append(candidates, g.clients...)
	desktop, target := g.resolveDesktop(s, candidates, providers)

	// Prefer an independent declaration over a stopped account adapter.
	// Start from a clean value so its launch arguments and environment
	// cannot leak into the user's real home.
	var cli, search *pluginApp
	for i := range candidates {
		c := &candidates[i]
		if c.app.SearchClient != nil {
			if search == nil {
				search = c
				providers[agentCapSearch] = c.plugin
			} else if c.plugin != "" {
				logClientConflict(c.app.App, search.plugin, c.plugin)
				g.issues = append(g.issues, agentProviderIssue{agentCapSearch, c.plugin, "duplicate_app", search.plugin})
			}
		}
		if c.app.CLI == nil || !c.accountless && g.account.problem != "" {
			continue
		}
		if cli == nil {
			cli = c
		} else if c.plugin != "" {
			g.issues = append(g.issues, agentProviderIssue{agentCapTerminal, c.plugin, "duplicate_app", cli.plugin})
		}
	}
	p := candidates[0]
	if a := g.account; a != nil {
		p = *a
		if a.problem != "" {
			g.issues = append(g.issues, agentProviderIssue{agentCapAccounts, a.plugin, a.problemCode, a.problemDetail})
			if cli != nil {
				p = *cli
			} else if target != nil {
				p = pluginApp{accountless: true, plugin: target.plugin, app: hostbridge.AccountsApp{App: a.app.App, Title: a.app.Title}}
			}
		}
	} else if cli != nil {
		p = *cli
	}
	if cli != nil {
		p.app.CLI, p.standalone, p.app.Command = cli.app.CLI, cli.standalone, cli.app.Command
		providers[agentCapTerminal] = cli.plugin
	} else if p.app.CLI != nil {
		providers[agentCapTerminal] = p.plugin
	}
	if search != nil {
		p.app.SearchClient = search.app.SearchClient
	}
	p.app.DesktopApp, p.desktop = desktop, target
	p.providers, p.issues = providers, g.issues
	if p.problem == "" && desktop != "" && target == nil {
		// Only a program shipped inside the missing desktop depends on it.
		if cli == nil || cli.app.DesktopApp != "" && strings.HasPrefix(cli.app.CLI.Command[0], "/") {
			owner := providers[agentCapDesktop]
			p.setProblem("app_missing", owner, "应用未安装：请先安装并启用插件 "+owner)
		} else {
			p.app.DesktopApp = ""
		}
	}
	return p
}

func (g *agentParts) resolveDesktop(s *Server, candidates []pluginApp, providers map[string]string) (string, *desktopAppTarget) {
	var desktop string
	var target *desktopAppTarget
	for _, c := range candidates {
		if c.app.DesktopApp == "" {
			continue
		}
		owner, id := c.app.DesktopAppRef(c.plugin)
		ref := owner + "/" + id
		if ref == desktop {
			continue
		}
		if target != nil {
			if c.plugin != "" {
				g.issues = append(g.issues, agentProviderIssue{agentCapDesktop, c.plugin, "duplicate_app", desktop})
			}
			continue
		}
		if t, ok := s.desktopAppTarget(owner, id); ok {
			target = &t
			if !c.accountless {
				g.account.desktop = target
			}
		} else {
			g.issues = append(g.issues, agentProviderIssue{agentCapDesktop, owner, "app_missing", id})
			if !c.accountless {
				g.account.setProblem("app_missing", owner, "应用未安装：请先安装并启用插件 "+owner)
			}
			if desktop != "" {
				continue
			}
		}
		desktop, providers[agentCapDesktop] = ref, owner
	}
	return desktop, target
}
