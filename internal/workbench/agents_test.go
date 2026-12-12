package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func listedAgents(t *testing.T, s *Server) map[string]agentInfo {
	t.Helper()
	w := request(s, "GET", "/api/agents", "", "", true)
	if w.Code != 200 {
		t.Fatalf("agents: %d %s", w.Code, w.Body.String())
	}
	var reply struct {
		Agents []agentInfo `json:"agents"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Agents) == 0 || reply.Agents[0].ID != claudeAgentID {
		t.Fatalf("Claude is not the first agent: %+v", reply.Agents)
	}
	out := map[string]agentInfo{}
	for _, agent := range reply.Agents {
		if _, repeated := out[agent.ID]; repeated {
			t.Fatalf("agent %s is listed twice", agent.ID)
		}
		out[agent.ID] = agent
	}
	return out
}

func has(agent agentInfo, capability string) bool {
	return slices.Contains(agent.Capabilities, capability)
}

// With no plugin installed the registry lists Claude and the applications
// Cage declares itself, each with what it can do and why it cannot yet.
func TestAgentRegistryWithoutPlugins(t *testing.T) {
	s := testServer(t)
	agents := listedAgents(t, s)
	claude, codex, antigravity := agents["claude"], agents["codex"], agents["antigravity"]
	if !claude.Builtin || claude.Terminal == nil || claude.Terminal.Kind != "claude" || claude.Panel != "claude-accounts" ||
		!has(claude, agentCapHandoff) || !has(claude, agentCapMobile) {
		t.Fatalf("claude: %+v", claude)
	}
	if codex.Builtin || codex.Source != "" || codex.Title != "Codex" || codex.Accounts || codex.Command != "codex" ||
		codex.Terminal == nil || codex.Terminal.Kind != agentTerminalKind || !codex.Terminal.Resume ||
		codex.DesktopPlugin != "codex-app" || codex.DesktopAppID != "codex" || codex.ProblemCode != "app_missing" ||
		!has(codex, agentCapTerminal) || !has(codex, agentCapResume) || !has(codex, agentCapDesktop) || !has(codex, agentCapSearch) ||
		has(codex, agentCapAccounts) || has(codex, agentCapHandoff) {
		t.Fatalf("codex: %+v", codex)
	}
	if antigravity.Title != "Antigravity" || antigravity.Terminal != nil || antigravity.Command != "" || has(antigravity, agentCapTerminal) ||
		!has(antigravity, agentCapDesktop) || antigravity.ProblemCode != "app_missing" {
		t.Fatalf("antigravity: %+v", antigravity)
	}
	// Its application missing, `cage codex` still reaches the agent, which
	// then says why it cannot start.
	if p, ok := s.agentAppByCommand("codex"); !ok || !p.accountless || p.problem == "" {
		t.Fatalf("codex by command: %v %+v", ok, p)
	}
	if _, ok := s.agentAppByCommand("antigravity"); ok {
		t.Fatal("an application without a terminal program took a command")
	}

	// Once the application's plugin is installed the agent is usable, with
	// no accounts plugin.
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	codex = listedAgents(t, s)["codex"]
	if codex.Problem != "" || codex.ProblemCode != "" {
		t.Fatalf("codex with its application: %+v", codex)
	}
	p, ok := s.agentApp("codex")
	if !ok || p.desktop == nil || p.problem != "" || p.app.CLI == nil || p.app.CLI.Command[0] != "/usr/lib/chatgpt/resources/codex" {
		t.Fatalf("codex app: %v %+v", ok, p)
	}
	// It is no accounts application: the account routes do not list it.
	if _, ok := s.pluginApp("codex"); ok {
		t.Fatal("an application without accounts is listed with the accounts")
	}
}

// When both declare an ordinary CLI, the active accounts provider wins.
// The client can still add an agent of its own.
func TestAgentRegistryWithPlugins(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	built := version.Version
	version.Version = "0.2.12"
	t.Cleanup(func() { version.Version = built })
	dir := filepath.Join(s.hostPluginDir(), "next-agent")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"next-agent","version":"1.0.0","description":"A newer agent.","engines":{"cage":">=0.2.12"},"kind":"guest","permissions":[],
		"contributes":{"clients":[
		{"app":"nextcode","title":"Next Code","command":"next","cli":{"command":["nextcode"],"resume":["--continue"]},
		 "mcpConfig":{"format":"json","file":"~/.nextcode/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.nextcode/RULES.md"}},
		{"app":"excli","title":"Shadowed","cli":{"command":["other"]},
		 "mcpConfig":{"format":"json","file":"~/.other/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.other/RULES.md"}}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := listedAgents(t, s)
	excli, example, next := agents["excli"], agents["example"], agents["nextcode"]
	if excli.Source != "example-accounts" || excli.Title != "Example CLI" || !excli.Accounts || excli.Panel != "app-accounts" ||
		excli.Terminal == nil || excli.Terminal.Resume || !has(excli, agentCapAccounts) || !has(excli, agentCapScheduling) || !has(excli, agentCapQuota) ||
		has(excli, agentCapAutoSwitch) {
		t.Fatalf("excli: %+v", excli)
	}
	if example.Terminal != nil || !has(example, agentCapDesktop) || !has(example, agentCapAutoSwitch) || example.DesktopPlugin != "example-app" {
		t.Fatalf("example: %+v", example)
	}
	if next.Source != "next-agent" || next.Title != "Next Code" || next.Command != "next" || next.Accounts || next.Problem != "" ||
		next.Terminal == nil || !next.Terminal.Resume {
		t.Fatalf("nextcode: %+v", next)
	}
	if p, ok := s.agentAppByCommand("next"); !ok || p.app.App != "nextcode" {
		t.Fatalf("by command: %v %+v", ok, p)
	}
	if _, ok := s.agentAppByCommand("nextcode"); ok {
		t.Fatal("the application name answered though the declaration gives another command")
	}
	// The built-in ones are still there beside the plugins'.
	if _, ok := agents["codex"]; !ok {
		t.Fatalf("codex is missing: %+v", agents)
	}
}

func TestAgentTerminalScript(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	excli, _ := f.s.pluginApp("excli")
	excli.app.Launch = &hostbridge.AccountLaunch{Args: []string{"--profile=${ACCOUNT_HOME}/p"}, Env: map[string]string{"EXCLI_HOME": "${ACCOUNT_HOME}/.excli"}}
	home := "/home/u/.local/share/workbench/apps/excli/accounts/" + strings.Repeat("a", 24) + "/home"

	// The program, its declared launch arguments, then the caller's.
	script := agentTerminalScript(excli, home, "/e/Project/demo", nil, []string{"exec", "fix it"}, agentScriptOptions{})
	for _, want := range []string{"cd -- /e/Project/demo", "HOME=" + home, "EXCLI_HOME=" + home + "/.excli", "excli --color --profile=" + home + "/p exec", "fix it"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	if strings.Contains(script, "TERM_SESSION_ID") || strings.Contains(script, "bash -i") || strings.Contains(script, "TERM=xterm") {
		t.Fatalf("a plain launch carries a workbench tab's additions: %s", script)
	}

	// A sign-in command takes the environment but none of the program's
	// arguments.
	login := agentTerminalScript(excli, home, "", []string{"excli", "login"}, nil, agentScriptOptions{workbench: true})
	if !strings.Contains(login, "excli login") || strings.Contains(login, "--profile") || strings.Contains(login, "--color") ||
		!strings.Contains(login, "EXCLI_HOME=") || !strings.Contains(login, `cd "$HOME"`) || !strings.Contains(login, "TERM=xterm-256color") {
		t.Fatalf("login script: %s", login)
	}

	// A workbench tab reports status under its identifier and keeps a shell
	// in the same home once the program exits.
	tab := agentTerminalScript(excli, home, "/e/Project/demo", nil, nil, agentScriptOptions{statusID: "status-1", workbench: true, keepShell: true})
	program, shell := strings.Index(tab, "excli --color"), strings.Index(tab, "/bin/bash -i")
	if program < 0 || shell < program || !strings.Contains(tab, "TERM_SESSION_ID=status-1") || strings.Count(tab, " HOME="+home+" ") != 2 {
		t.Fatalf("tab script: %s", tab)
	}
	// The older form still means the same launch.
	if got := appAccountTerminalScript(excli, home, "/e/Project/demo", nil); got != agentTerminalScript(excli, home, "/e/Project/demo", nil, nil, agentScriptOptions{}) {
		t.Fatalf("appAccountTerminalScript differs: %s", got)
	}
}

func TestAgentTerminalAccount(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	excli, _ := s.pluginApp("excli")
	one, two := strings.Repeat("1", 24), strings.Repeat("2", 24)

	// Before any account is added: the real home's sign-in, as Claude.
	if a, picked, err := s.agentTerminalAccount(excli, ""); err != nil || picked || !a.isDefault() || a.ID != appDefaultID {
		t.Fatalf("no accounts: %+v %v %v", a, picked, err)
	}
	if err := s.changeAppAccounts("excli", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{
			{ID: one, Number: 1, Status: "ready", Enabled: true},
			{ID: two, Number: 2, Status: "ready", Enabled: true},
		}
		l.Scheduling.Mode = "balanced"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if a, picked, err := s.agentTerminalAccount(excli, two); err != nil || picked || a.ID != two {
		t.Fatalf("named: %+v %v %v", a, picked, err)
	}
	if _, _, err := s.agentTerminalAccount(excli, strings.Repeat("9", 24)); err == nil {
		t.Fatal("an unknown account was accepted")
	}
	if a, _, err := s.agentTerminalAccount(excli, appDefaultID); err != nil || !a.isDefault() {
		t.Fatalf("default: %+v %v", a, err)
	}
	// The balanced pick avoids the account that already has a terminal.
	first, picked, err := s.agentTerminalAccount(excli, agentAccountAuto)
	if err != nil || !picked || first.ID != one {
		t.Fatalf("first pick: %+v %v %v", first, picked, err)
	}
	t.Cleanup(s.terminals.close)
	file := newControlledTerminal()
	close(file.waitRelease)
	session, err := s.terminals.startReplacing(terminalRequest{Agent: "excli", agentAccount: one, title: "Example CLI"}, nil, "/project", agentTerminalKind, claudeSelection{}, nil,
		func() (terminalPTY, error) { return file, nil })
	if err != nil {
		t.Fatal(err)
	}
	if load := s.terminals.agentLoad("excli"); load[one] != 1 || len(load) != 1 {
		t.Fatalf("load: %v", load)
	}
	summary := session.summary()
	if summary["kind"] != agentTerminalKind || summary["agent"] != "excli" || summary["agent_account_id"] != one || summary["title"] != "Example CLI 1" {
		t.Fatalf("summary: %v", summary)
	}
	if s.terminals.hasLiveShell() {
		t.Fatal("an agent's terminal counts as an ordinary shell")
	}
	if a, _, err := s.agentTerminalAccount(excli, ""); err != nil || a.ID != two {
		t.Fatalf("pick with one busy: %+v %v", a, err)
	}
	if got := pickAppAccount(appAccountList{Accounts: []appAccountRecord{{ID: one, Status: "ready", Enabled: true}, {ID: two, Status: "ready", Enabled: true}}},
		"", map[string]int{one: 2, two: 1}, time.Now()); got != two {
		t.Fatalf("pick by load: %q", got)
	}

	// An application without accounts takes no account.
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	codex, _ := s.agentApp("codex")
	if a, picked, err := s.agentTerminalAccount(codex, ""); err != nil || picked || !a.isDefault() {
		t.Fatalf("accountless: %+v %v %v", a, picked, err)
	}
	if _, _, err := s.agentTerminalAccount(codex, one); err == nil {
		t.Fatal("an application without accounts accepted one")
	}
}

// A request for an agent's terminal is refused before anything starts when
// the agent, the account or the option is wrong.
func TestAgentTerminalRequestChecks(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	for name, c := range map[string]struct{ body, want string }{
		"unknown agent":   {`{"kind":"agent","agent":"nothing"}`, "没有这个 Agent"},
		"no program":      {`{"kind":"agent","agent":"example"}`, "没有终端程序"},
		"claude option":   {`{"kind":"agent","agent":"excli","claude_account_id":"auto"}`, "只用于 Claude 终端"},
		"no resume":       {`{"kind":"agent","agent":"excli","agent_resume":true}`, "不支持继续上次对话"},
		"unknown account": {`{"kind":"agent","agent":"excli","agent_account_id":"` + strings.Repeat("9", 24) + `"}`, "账号不存在"},
		"missing app":     {`{"kind":"agent","agent":"codex"}`, "应用未安装"},
	} {
		t.Run(name, func(t *testing.T) {
			w := request(s, "POST", "/api/terminals", s.origin, c.body, true)
			if w.Code == 200 || !strings.Contains(w.Body.String(), c.want) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
	// With everything right it stops only at the environment and its
	// project, which no test has.
	w := request(s, "POST", "/api/terminals", s.origin, `{"kind":"agent","agent":"excli"}`, true)
	if body := w.Body.String(); w.Code == 200 || strings.Contains(body, "Agent") || strings.Contains(body, "账号") || strings.Contains(body, "终端类型") {
		t.Fatalf("a valid request: %d %s", w.Code, body)
	}
}

// `cage <app> ...`: a first word that is an account picks it; any other
// belongs to the terminal program.
func TestAgentCLIWords(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	excli, _ := s.pluginApp("excli")
	example, _ := s.pluginApp("example")
	one, two := strings.Repeat("1", 24), strings.Repeat("2", 24)
	for _, app := range []string{"excli", "example"} {
		if err := s.changeAppAccounts(app, func(l *appAccountList) error {
			l.Accounts = []appAccountRecord{
				{ID: one, Number: 1, Status: "ready", Enabled: true, Name: "work", Label: "Same"},
				{ID: two, Number: 2, Status: "ready", Enabled: true, Label: "Same"},
			}
			l.Scheduling.Mode = "sequential"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args []string
		id   string
		rest []string
	}{
		{[]string{"work", "exec", "x"}, one, []string{"exec", "x"}},
		{[]string{"2", "resume"}, two, []string{"resume"}},
		{[]string{"exec", "fix it"}, one, []string{"exec", "fix it"}},
		{[]string{"--", "work"}, one, []string{"work"}},
		{[]string{"-p", "hi"}, one, []string{"-p", "hi"}},
	} {
		account, rest, err := s.appCLIAccount(excli, c.args)
		if err != nil || account.ID != c.id || !slices.Equal(rest, c.rest) {
			t.Fatalf("%v: %s %v %v", c.args, account.ID, rest, err)
		}
	}
	// A word several accounts answer to is never passed on as a prompt.
	if _, _, err := s.appCLIAccount(excli, []string{"Same"}); err == nil || !strings.Contains(err.Error(), "有多个账号") {
		t.Fatalf("ambiguous: %v", err)
	}
	// An application with only a window has no program to take the word.
	if _, _, err := s.appCLIAccount(example, []string{"exec"}); err == nil || !strings.Contains(err.Error(), "没有找到账号") {
		t.Fatalf("window only: %v", err)
	}
	// One without accounts gives every word to its program.
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	codex, _ := s.agentApp("codex")
	if account, rest, err := s.appCLIAccount(codex, []string{"exec", "x"}); err != nil || !account.isDefault() || !slices.Equal(rest, []string{"exec", "x"}) {
		t.Fatalf("accountless: %+v %v %v", account, rest, err)
	}
	if app, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", Name: "codex"}); !ok || app.app.App != "codex" || !app.accountless {
		t.Fatalf("cage codex: %v %+v", ok, app)
	}
}

func TestAgentTerminalSummaryKeepsExactResume(t *testing.T) {
	var manager terminalManager
	t.Cleanup(manager.close)
	for _, tc := range []struct{ id, source string }{{"older", "desktop"}, {"", ""}, {"missing-source", ""}} {
		file := newControlledTerminal()
		close(file.waitRelease)
		request := terminalRequest{Agent: "sample", agentAccount: "joined", agentDefault: true, conversation: agentTerminalConversation{ID: tc.id, Source: tc.source}}
		session, err := manager.startReplacing(request, nil, "/project", agentTerminalKind, claudeSelection{}, nil, func() (terminalPTY, error) { return file, nil })
		if err != nil {
			t.Fatal(err)
		}
		got := session.summary()
		if got["agent_account_source"] != "default" || got["agent_account_id"] != "joined" {
			t.Fatal(got)
		}
		if tc.source != "" {
			if got["conversation"] != tc.id || got["source"] != tc.source {
				t.Fatal(got)
			}
		} else if got["conversation"] != nil || got["source"] != nil {
			t.Fatal(got)
		}
	}
}
