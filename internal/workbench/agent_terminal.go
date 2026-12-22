package workbench

import (
	"context"
	"errors"
	"time"

	"al.essio.dev/pkg/shellescape"
)

// Terminals of declared agents: the terminal program of any agent but
// Claude, in a workbench tab, as a Claude terminal is. The request names
// the agent and, for one with accounts, the account: one of them, the pick
// of the app's scheduling, or the real home's sign-in. Nothing here names
// an application: what runs comes from the agent's declaration.

// agentTerminalKind is the kind of such a terminal, in requests and in the
// summaries the interface lists.
const agentTerminalKind = "agent"

// agentAccountAuto, or no account at all, asks the app's scheduling to
// pick. Besides it a request names an account by its ID, or the real
// home's sign-in by appDefaultID.
const agentAccountAuto = "auto"

// An explicit resume has an immutable history identity. Shell commands and
// "resume last" do not: never infer an ID from the project or argv.
type agentTerminalConversation struct {
	ID     string
	Source string
}

// agentLaunch is one terminal to start.
type agentLaunch struct {
	conversation agentTerminalConversation
	account      string
	workspace    string
	// command runs instead of the terminal program: an account's sign-in.
	command []string
	// resume continues the folder's most recent conversation.
	resume bool
	// args are passed to the terminal program after its declared ones: the
	// arguments that continue a conversation handed over to the account.
	args []string
	// title replaces the agent's own in the tab.
	title string
}

// defaultRecord stands for the real home's sign-in where the list has not
// joined it as an account: it has no home, window or egress of its own.
func defaultAppRecord() appAccountRecord {
	return appAccountRecord{ID: appDefaultID, Source: appDefaultID, Enabled: true, Status: "ready"}
}

func (l *appAccountList) originalAgentAccount() appAccountRecord {
	if a := l.defaultAccount(); a != nil {
		return *a
	}
	return defaultAppRecord()
}

// The account adapter may be offline while an independent CLI is available.
// Keep the real home's saved network in that case too.
func (s *Server) originalAgentAccount(p pluginApp) (appAccountRecord, error) {
	s.appAccounts.mu.Lock()
	defer s.appAccounts.mu.Unlock()
	list, err := s.loadAppAccounts(p.app.App)
	if err != nil {
		return appAccountRecord{}, err
	}
	return list.originalAgentAccount(), nil
}

// agentLoad counts the live terminals of each account of an app, for the
// balanced scheduling to prefer the idle ones.
func (m *terminalManager) agentLoad(app string) map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	load := map[string]int{}
	for _, t := range m.sessions {
		t.mu.Lock()
		if !t.closed && t.agent == app && t.agentAccountID != "" {
			load[t.agentAccountID]++
		}
		t.mu.Unlock()
	}
	return load
}

// agentTerminalAccount resolves the account a request names. picked is
// true when the scheduling chose it, for the caller to record the pick
// once the terminal has started.
func (s *Server) agentTerminalAccount(p pluginApp, requested string) (account appAccountRecord, picked bool, err error) {
	if p.accountless {
		if requested != "" && requested != agentAccountAuto && requested != appDefaultID {
			return appAccountRecord{}, false, errors.New(p.app.Title + " 没有多账号，请不要指定账号")
		}
		a, err := s.originalAgentAccount(p)
		return a, false, err
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return appAccountRecord{}, false, err
	}
	switch requested {
	case appDefaultID:
		return list.originalAgentAccount(), false, nil
	case "", agentAccountAuto:
		if list.onlyManualDefault() {
			return list.Accounts[0], false, nil
		}
		if len(list.Accounts) == 0 {
			// As Claude with no account added: the real home's sign-in.
			return defaultAppRecord(), false, nil
		}
		id := pickAppAccount(list, "", s.terminals.agentLoad(p.app.App), time.Now())
		if id == "" {
			return appAccountRecord{}, false, errors.New(p.app.Title + " 没有可自动分配的账号，请指定账号")
		}
		return *list.find(id), true, nil
	}
	a := list.find(requested)
	if a == nil {
		return appAccountRecord{}, false, errors.New("账号不存在，请刷新后重试")
	}
	return *a, false, nil
}

// agentScriptOptions are what a terminal adds to the program's own launch.
type agentScriptOptions struct {
	// browserProfile identifies the owner of a Chromium authorization tab,
	// independently from the ID of the terminal's network namespace.
	browserProfile string
	// statusID is the terminal's identifier, for the status records a
	// program reports its foreground task with.
	statusID string
	// workbench is a workbench tab, which gets the colours every tab has.
	workbench bool
	// keepShell leaves a shell in the same home once the program exits, as
	// a Claude terminal does.
	keepShell bool
}

// agentTerminalScript runs an agent's terminal program in a home, from the
// project folder: the program, the launch arguments of its declaration,
// then extra. With command it runs that instead, a sign-in, which takes
// the launch environment but none of the program's arguments.
func agentTerminalScript(p pluginApp, home, workspace string, command, extra []string, options agentScriptOptions) string {
	args, env := appAccountLaunchValues(p.app.Launch, home)
	if command == nil && p.app.CLI != nil {
		command = append(append(append([]string{}, p.app.CLI.Command...), args...), extra...)
	}
	// A sign-in command can also name the package's binary. Other
	// executables (including user overrides) must never use its prefix.
	cli := p.standalone
	managed := cli != nil && cli.NPM != "" && len(command) > 0 && command[0] == cli.Command[0]
	if managed {
		command = append(cliPackageCommand("run", p.providers[agentCapTerminal], cli.App, cli.NPM), command...)
	}
	words := []string{"/usr/bin/env", "-u", "XDG_CONFIG_HOME", "-u", "XDG_DATA_HOME", "-u", "XDG_CACHE_HOME", "-u", "XDG_STATE_HOME", "HOME=" + home}
	for _, name := range sortedKeys(env) {
		words = append(words, name+"="+env[name])
	}
	if options.browserProfile != "" {
		words = append(words, "WORKBENCH_AGENT_BROWSER="+options.browserProfile)
	}
	if options.workbench {
		words = append(words, "TERM=xterm-256color", "COLORTERM=truecolor")
	}
	if options.statusID != "" {
		words = append(words, "TERM_SESSION_ID="+options.statusID)
	}
	run := shellescape.QuoteCommand(words)
	if managed {
		// Expand before env switches HOME. All accounts share the package
		// prefix that the plugin uninstaller cleans in the original home.
		run += ` CAGE_CLI_HOME="$HOME"`
	}
	run += " " + shellescape.QuoteCommand(command)
	if options.statusID != "" {
		// Mark only the process entering the agent. A child inherits the
		// marker but not its PID. The shell kept after exit has neither.
		run = `WORKBENCH_AGENT_PID=$BASHPID exec ` + run
		if options.keepShell {
			run = "(" + run + ")"
		}
	} else if !options.keepShell {
		run = "exec " + run
	}
	if options.keepShell {
		run += "; exec " + shellescape.QuoteCommand(append(append([]string{}, words...), "/bin/bash", "-i"))
	}
	if workspace != "" {
		run = "cd -- " + shellescape.Quote(workspace) + " && " + run
	} else {
		run = "cd \"$HOME\" && " + run
	}
	return "exec /bin/bash -lc " + shellescape.Quote(run)
}

// createAgentTerminal serves a terminal request of agentTerminalKind.
func (s *Server) createAgentTerminal(input terminalRequest) (*terminalSession, error) {
	if input.ClaudeAccountID != "" || input.AutoHandoff != nil || input.BackgroundLogin || input.LoginProxyNode != nil {
		return nil, errors.New("这些选项只用于 Claude 终端")
	}
	p, ok := s.agentApp(input.Agent)
	if !ok {
		return nil, errors.New("没有这个 Agent，或提供它的插件没有启用")
	}
	return s.startAgentTerminal(s.operationContext(), p, agentLaunch{account: input.AgentAccountID, workspace: input.Workspace, resume: input.AgentResume})
}

// startAgentTerminal opens a workbench terminal that runs an agent's
// terminal program, or a sign-in command, for an account.
func (s *Server) startAgentTerminal(ctx context.Context, p pluginApp, in agentLaunch) (*terminalSession, error) {
	if p.app.CLI == nil && in.command == nil {
		return nil, errors.New(p.app.Title + " 没有终端程序")
	}
	if p.problem != "" {
		return nil, errors.New(p.problem)
	}
	var extra []string
	if in.resume {
		if in.command != nil || p.app.CLI == nil || len(p.app.CLI.Resume) == 0 {
			return nil, errors.New(p.app.Title + " 不支持继续上次对话")
		}
		extra = p.app.CLI.Resume
	}
	if len(in.args) > 0 {
		if in.command != nil || p.app.CLI == nil {
			return nil, errors.New(p.app.Title + " 没有终端程序")
		}
		extra = in.args
	}
	p, err := s.agentForLaunch(p, in)
	if err != nil {
		return nil, err
	}
	account, picked, err := s.agentTerminalAccount(p, in.account)
	if err != nil {
		return nil, err
	}
	if !s.op.TryLock() {
		return nil, errTerminalBusy
	}
	defer s.op.Unlock()
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return nil, errTerminalsClosed
	}
	if !s.vmRunning() || s.busy() {
		return nil, errTerminalNotReady
	}
	if err := s.terminals.canStart(); err != nil {
		return nil, err
	}
	folder, err := s.connectProject(in.workspace, false)
	if err != nil {
		return nil, err
	}
	home, err := s.appAccountTerminalHome(ctx, p, account)
	if err != nil {
		return nil, err
	}
	cwd := ""
	if folder != "" {
		cwd = guestPath(folder)
	}
	request := terminalRequest{Agent: p.app.App, agentAccount: account.ID, title: p.app.Title, conversation: in.conversation, agentDefault: account.isDefault()}
	if in.title != "" {
		request.title = in.title
	}
	if in.command == nil && s.supportsAgentAwake() {
		request.programStatusID = randomToken()[:32]
	}
	script, err := s.routeAppAccountScript(ctx, account, agentTerminalScript(p, home, cwd, in.command, extra,
		agentScriptOptions{browserProfile: agentLoginProfile(p, account), statusID: request.programStatusID, workbench: true, keepShell: in.command == nil}))
	if err != nil {
		return nil, err
	}
	cmd := s.sshCommand(s.lifetimeContext(), "-tt", s.sshTarget(), "--", script)
	session, err := s.terminals.startReplacing(request, cmd, folder, agentTerminalKind, claudeSelection{}, nil, func() (terminalPTY, error) { return startTerminal(cmd, 100, 30) })
	if err != nil {
		return nil, err
	}
	if picked {
		_ = s.changeAppAccounts(p.app.App, func(l *appAccountList) error { l.LastPick = account.ID; return nil })
	}
	return session, nil
}
