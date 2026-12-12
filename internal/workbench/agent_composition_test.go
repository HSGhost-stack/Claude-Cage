package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func compositionServer(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	saved := version.Version
	version.Version = "0.2.14"
	t.Cleanup(func() { version.Version = saved })
	return s
}

func addCompositionPlugin(t *testing.T, s *Server, name, contributions string) {
	t.Helper()
	dir := filepath.Join(s.hostPluginDir(), name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"name":"` + name + `","version":"1.0.0","description":"Test","kind":"guest","permissions":[],"engines":{"cage":">=0.2.14"},` + contributions + `}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := hostbridge.LoadManifest(dir); err != nil {
		t.Fatal(err)
	}
}

const piTestCLI = `"contributes":{"cliApps":[{"app":"pi","title":"Pi","npm":"@earendil-works/pi-coding-agent@1.10.0","command":["pi"],"resume":["--continue"],
"searchClient":{"mcpConfig":{"format":"json","file":"~/.pi/agent/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.pi/agent/AGENTS.md"}}}]}`

const piTestAccounts = `"roles":["accounts"],"contributes":{
"mcpServers":[{"id":"adapter","command":["python3","adapter.py"]}],
"accounts":[{"app":"pi","title":"Pi","cli":{"command":["pi"]},"login":{"kind":"cli","command":["pi","login"]},
"launch":{"env":{"PI_TEST_HOME":"${ACCOUNT_HOME}"}},"quota":{"kinds":["window"]},
"searchClient":{"mcpConfig":{"format":"json","file":"~/.other/config.json","key":["mcpServers"]},"route":{"instructions":"~/.other/RULES.md"}}}]}`

const piTestReader = `"roles":["conversations"],"contributes":{"mcpServers":[{"id":"reader","command":["python3","reader.py"]}],
"conversations":[{"app":"pi","sources":[{"id":"shell","kind":"cli"},{"id":"window","kind":"desktop"}]}]}`

func verifyPiTerminal(t *testing.T, s *Server, accounts bool) pluginApp {
	t.Helper()
	const npm = "@earendil-works/pi-coding-agent@1.10.0"
	info := listedAgents(t, s)["pi"]
	if info.Problem != "" || info.Accounts != accounts || info.NPM != npm || info.Terminal == nil || !info.Terminal.Resume ||
		info.Providers[agentCapTerminal] != "pi-cli" || info.Providers[agentCapSearch] != "pi-cli" {
		t.Fatalf("unexpected Pi: %+v", info)
	}
	if !slices.ContainsFunc(s.declaredSearchClients(), func(c hostbridge.SearchClientSpec) bool {
		return c.App == "pi" && c.MCPConfig.File == "~/.pi/agent/mcp.json"
	}) || !slices.ContainsFunc(s.mobileAgentChoices(), func(c mobileAgentChoice) bool {
		return c.ID == "pi" && c.Resume && (accounts || len(c.Accounts) == 0)
	}) {
		t.Fatal("Pi search or phone terminal lost")
	}
	p, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", Name: "pi"})
	if !ok || p.problem != "" || p.standalone == nil || p.accountless == accounts || !slices.Equal(p.app.CLI.Resume, []string{"--continue"}) {
		t.Fatalf("cage pi: %+v", p)
	}
	script := agentTerminalScript(p, "/home/test", "/project", nil, p.app.CLI.Resume, agentScriptOptions{})
	if !strings.Contains(script, "run pi-cli pi "+npm+" pi --continue") || strings.Contains(script, "PI_TEST_HOME=") != accounts {
		t.Fatalf("wrong package owner, arguments or account environment: %s", script)
	}
	return p
}

func TestAgentComposition(t *testing.T) {
	s := compositionServer(t)
	addCompositionPlugin(t, s, "pi-cli", piTestCLI)
	verifyPiTerminal(t, s, false)
	addCompositionPlugin(t, s, "pi-accounts", piTestAccounts)
	addCompositionPlugin(t, s, "pi-history", piTestReader)
	addCompositionPlugin(t, s, "pi-client", `"contributes":{"clients":[{"app":"pi","desktopApp":"pi-window/main",
"mcpConfig":{"format":"json","file":"~/.pi/window.json","key":["mcpServers"]},"route":{"instructions":"~/.pi/AGENTS.md"}}]}`)
	verifyPiTerminal(t, s, false)
	if slices.ContainsFunc(s.mobileApps(), func(a mobileApp) bool { return a.ID == "pi" }) {
		t.Fatal("offered a missing desktop")
	}
	installTestDesktopAppPlugin(t, s, "pi-window", "main", "Pi Desktop")
	p := verifyPiTerminal(t, s, false)
	if p.desktop == nil || p.desktop.plugin != "pi-window" || p.desktop.app.ID != "main" || p.app.Launch != nil || p.adapter != nil {
		t.Fatal("wrong desktop target or leaked offline adapter")
	}
	if account, ok := s.pluginApp("pi"); !ok || account.problemCode != "adapter_stopped" {
		t.Fatal("account error lost")
	}
	if _, err := s.createAgentTerminal(terminalRequest{Agent: "pi", AgentResume: true}); !errors.Is(err, errTerminalNotReady) {
		t.Fatalf("expected to reach the isolated VM boundary: %v", err)
	}
	if _, err := s.createAgentTerminal(terminalRequest{Agent: "pi", AgentAccountID: strings.Repeat("1", 24)}); err == nil || !strings.Contains(err.Error(), "没有多账号") {
		t.Fatalf("explicit account silently fell back: %v", err)
	}
	if err := s.changeAppAccounts("pi", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{{ID: strings.Repeat("1", 24), Number: 1, Name: "work", Status: "ready", Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if homes := s.conversationAccounts("pi"); len(homes) != 2 || homes[1].Title != "work" {
		t.Fatalf("CLI fallback hid a reader's account home: %+v", homes)
	}
	if _, _, err := s.appCLIAccount(p, []string{"work"}); err == nil {
		t.Fatal("account selector treated as a prompt while adapter is stopped")
	}
	if a, args, err := s.appCLIAccount(p, []string{"--", "work"}); err != nil || !a.isDefault() || !slices.Equal(args, []string{"work"}) {
		t.Fatal("explicit CLI arguments lost", err)
	}
	for name, data := range map[string]string{"z-cli": piTestCLI, "z-accounts": piTestAccounts, "z-history": piTestReader} {
		addCompositionPlugin(t, s, name, data)
	}
	info := listedAgents(t, s)["pi"]
	if info.Providers[agentCapAccounts] != "pi-accounts" || info.Providers[agentCapSessions] != "pi-history" ||
		info.DesktopPlugin != "pi-window" || !has(info, agentCapSessions) || len(s.pluginApps()) != 1 || len(s.conversationApps()) != 1 || len(s.conversationApps()[0].app.Sources) != 2 {
		t.Fatalf("lost provider: %+v", info)
	}
	for _, issue := range []agentProviderIssue{
		{agentCapAccounts, "pi-accounts", "adapter_stopped", ""},
		{agentCapAccounts, "z-accounts", "duplicate_app", "pi-accounts"},
		{agentCapTerminal, "z-cli", "duplicate_app", "pi-cli"},
		{agentCapSessions, "z-history", "duplicate_app", "pi-history"},
	} {
		if !slices.Contains(info.ProviderIssues, issue) {
			t.Fatalf("missing %+v in %+v", issue, info)
		}
	}
	for _, name := range []string{"pi-history", "pi-accounts", "pi-cli"} {
		if err := s.setHostPluginOn(name, false); err != nil {
			t.Fatal(err)
		}
	}
	info = listedAgents(t, s)["pi"]
	if info.Providers[agentCapTerminal] != "z-cli" || info.Providers[agentCapSessions] != "z-history" || info.Providers[agentCapAccounts] != "z-accounts" {
		t.Fatalf("disabled providers retained: %+v", info)
	}
}

// Only a fixture process runs. No plugin executable or running VM is used.
func runPiTestAdapter(t *testing.T, s *Server) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	ctx, cancel := context.WithCancel(t.Context())
	loaded, failures := hostbridge.LoadPlugins(ctx, s.hostPluginDir(), hostbridge.LoadOptions{Guest: func(ctx context.Context, m hostbridge.Manifest, dir string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, "python3", "-I", "-c", fakeAdapter)
		cmd.Env = append(os.Environ(), "ADAPTER_STATE="+filepath.Join(dir, "state.json"), "ADAPTER_LOG="+filepath.Join(dir, "calls.log"))
		return cmd, nil
	}})
	t.Cleanup(func() {
		cancel()
		for _, a := range loaded {
			a.Close()
		}
	})
	if len(failures) != 0 || len(loaded) != 1 || loaded[0].Manifest.Name != "pi-accounts" {
		t.Fatalf("load: %v %v", loaded, failures)
	}
	s.hostTools = &hostTools{ctx: ctx, cancel: cancel, plugins: loaded, pluginProblems: map[string]string{}}
}

func TestAgentCompositionAccountLaunch(t *testing.T) {
	s := compositionServer(t)
	addCompositionPlugin(t, s, "pi-accounts", piTestAccounts)
	addCompositionPlugin(t, s, "pi-cli", piTestCLI)
	runPiTestAdapter(t, s)
	verifyPiTerminal(t, s, true)
	p, ok := s.pluginApp("pi")
	if !ok || p.plugin != "pi-accounts" || p.adapter == nil || p.standalone == nil || p.problem != "" {
		t.Fatalf("lost adapter: %+v", p)
	}
	id := strings.Repeat("1", 24)
	if err := s.changeAppAccounts("pi", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{{ID: id, Number: 1, Name: "work", Status: "ready", Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a, args, err := s.appCLIAccount(p, []string{"work", "--help"})
	if err != nil || a.ID != id || !slices.Equal(args, []string{"--help"}) {
		t.Fatal(a, args, err)
	}
	home := appAccountHome("pi", id)
	login := agentTerminalScript(p, home, "", p.app.Login.Command, nil, agentScriptOptions{})
	if !strings.Contains(login, "run pi-cli pi @earendil-works/pi-coding-agent@1.10.0 pi login") || !strings.Contains(login, "PI_TEST_HOME="+home) {
		t.Fatalf("login lost package or home: %s", login)
	}
	s.preferences.AgentPreferences = encodeAgentPreferences(map[string]agentPreference{"pi": {Command: "other --test"}})
	override, err := s.agentForLaunch(p, agentLaunch{})
	if err != nil || override.standalone != nil || override.app.CLI.Command[0] != "other" {
		t.Fatal("override still uses npm", err)
	}
	handoff, err := s.agentForLaunch(p, agentLaunch{args: []string{"--session", "selected"}})
	if err != nil || handoff.standalone == nil || handoff.app.CLI.Command[0] != "pi" {
		t.Fatal("handoff lost managed program", err)
	}
	if err := s.removeHostPlugin("pi-cli"); err != nil {
		t.Fatal(err)
	}
	p, ok = s.agentApp("pi")
	if !ok || p.accountless || p.standalone != nil || p.problem != "" || len(p.app.CLI.Resume) > 0 || p.providers[agentCapTerminal] != "pi-accounts" {
		t.Fatalf("CLI uninstall did not restore account program: %+v", p)
	}
}

func TestAgentCompositionMissingToolsAndCommandConflict(t *testing.T) {
	s := compositionServer(t)
	addCompositionPlugin(t, s, "pi-cli", piTestCLI)
	addCompositionPlugin(t, s, "pi-accounts", piTestAccounts)
	runPiTestAdapter(t, s)
	// The newly declared extension has not appeared on the running adapter.
	addCompositionPlugin(t, s, "pi-accounts", strings.Replace(piTestAccounts, `"quota":`, `"extensions":["token_stats"],"quota":`, 1))
	addCompositionPlugin(t, s, "second", `"contributes":{"clients":[{"app":"second","command":"pi","cli":{"command":["other"]},
"mcpConfig":{"format":"json","file":"~/.second/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.second/AGENTS.md"}}]}`)
	verifyPiTerminal(t, s, false)
	agents := listedAgents(t, s)
	if has(agents["pi"], agentCapTokenStats) || !slices.Contains(agents["pi"].ProviderIssues, agentProviderIssue{agentCapAccounts, "pi-accounts", "tool_missing", "account_token_stats"}) {
		t.Fatalf("missing tool affected wrong capability: %+v", agents["pi"])
	}
	if agents["second"].ProblemCode != "duplicate_command" || agents["second"].ProblemDetail != "pi" {
		t.Fatalf("duplicate command not diagnosed: %+v", agents["second"])
	}
	if err := s.removeHostPlugin("second"); err != nil {
		t.Fatal(err)
	}
	addCompositionPlugin(t, s, "pi-accounts", strings.Replace(piTestAccounts, `"cli":`, `"desktopApp":"pi-missing/main","cli":`, 1))
	verifyPiTerminal(t, s, false)
	if a, ok := s.pluginApp("pi"); !ok || a.problemCode != "app_missing" {
		t.Fatal("missing desktop not diagnosed")
	}
	addCompositionPlugin(t, s, "pi-accounts", piTestAccounts)
	verifyPiTerminal(t, s, true)
}

// Optional offline integration. Both paths must be supplied deliberately.
// Use a disposable copy of npm's cache, never the developer's home.
func TestPiMarketComposition(t *testing.T) {
	archive, cache := os.Getenv("CAGE_TEST_PI_ARCHIVE"), os.Getenv("CAGE_TEST_NPM_CACHE")
	if archive == "" || runtime.GOOS != "linux" {
		t.Skip("set CAGE_TEST_PI_ARCHIVE on Linux")
	}
	s := compositionServer(t)
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostbridge.InstallArchive(data, "pi-cli", s.hostPluginDir(), version.Version); err != nil {
		t.Fatal(err)
	}
	verifyPiTerminal(t, s, false)
	addCompositionPlugin(t, s, "pi-accounts", piTestAccounts)
	verifyPiTerminal(t, s, false)
	runPiTestAdapter(t, s)
	p := verifyPiTerminal(t, s, true)
	t.Run("offline-npm", func(t *testing.T) {
		if cache == "" {
			t.Skip("set CAGE_TEST_NPM_CACHE to a disposable offline cache")
		}
		home, private, project := t.TempDir(), t.TempDir(), t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		for _, user := range []string{private, home} {
			script := agentTerminalScript(p, user, project, nil, []string{"--version"}, agentScriptOptions{})
			// Do not source any login profile from the development machine.
			script = strings.Replace(script, "/bin/bash -lc", "/bin/bash --noprofile --norc -c", 1)
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
			cmd.Dir = project
			cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "npm_config_cache=" + cache, "npm_config_offline=true", "PI_SKIP_VERSION_CHECK=1"}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "1.10.0") {
				t.Fatalf("pi --version: %v %s", err, out)
			}
			t.Logf("pi --version: %s", out)
		}
		if _, err := os.Stat(filepath.Join(private, ".local/share/agent-cli")); !os.IsNotExist(err) {
			t.Fatal("installed program in private account")
		}
		if entries, err := os.ReadDir(filepath.Join(home, ".local/share/agent-cli/pi-cli")); err != nil || len(entries) != 1 {
			t.Fatalf("wrong package owner: %v %v", entries, err)
		}
	})
	if err := s.removeHostPlugin("pi-accounts"); err != nil {
		t.Fatal(err)
	}
	verifyPiTerminal(t, s, false)
	if _, err := os.Stat(filepath.Join(s.profile, "cli-uninstall", "pi-cli")); !os.IsNotExist(err) {
		t.Fatal("account removal queued CLI cleanup")
	}
}
