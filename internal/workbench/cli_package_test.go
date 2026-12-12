package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func TestCLIAppRegistry(t *testing.T) {
	s := testServer(t)
	built := version.Version
	version.Version = "0.2.14"
	t.Cleanup(func() { version.Version = built })
	dir := filepath.Join(s.hostPluginDir(), "example-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"name":"example-cli","version":"1.0.0","description":"CLI","engines":{"cage":">=0.2.14"},"kind":"guest","permissions":[],"contributes":{"cliApps":[{"app":"sample","title":"Example","npm":"@example/tool@1.2.3","command":["ex"],"resume":["--continue"]},{"app":"direct","title":"Direct","command":["/opt/other/tool"],"searchClient":{"mcpConfig":{"format":"json","file":"~/.direct/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.direct/AGENTS.md"}}}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	agents := listedAgents(t, s)
	if !has(agents["direct"], agentCapSearch) || !slices.ContainsFunc(s.declaredSearchClients(), func(client hostbridge.SearchClientSpec) bool {
		return client.App == "direct" && !client.Always && client.MCPConfig.File == "~/.direct/mcp.json"
	}) {
		t.Fatal("standalone agent did not register its opt-in MCP configuration")
	}
	agent := agents["sample"]
	if agent.Source != "example-cli" || agent.Accounts || agent.NPM != "@example/tool@1.2.3" || agent.Command != "sample" ||
		!has(agent, agentCapTerminal) || !has(agent, agentCapResume) || !has(agent, agentCapMobile) || has(agent, agentCapSearch) {
		t.Fatalf("unexpected standalone agent: %+v", agent)
	}
	if !slices.ContainsFunc(s.mobileAgentChoices(), func(choice mobileAgentChoice) bool { return choice.ID == "sample" && choice.Resume }) {
		t.Fatal("phone cannot start the standalone agent")
	}
	for _, id := range []string{"sample", "direct"} {
		p, ok := s.agentAppByCommand(id)
		if !ok || p.problem != "" || p.app.CLI == nil {
			t.Fatalf("missing %s", id)
		}
		script := agentTerminalScript(p, "/home/one", "/project", nil, p.app.CLI.Resume, agentScriptOptions{})
		if id == "sample" && (!strings.Contains(script, agent.NPM) || !strings.Contains(script, "--continue")) ||
			id == "direct" && (strings.Contains(script, "npm") || !strings.Contains(script, "/opt/other/tool")) {
			t.Errorf("incorrect command for %s: %s", id, script)
		}
	}
	if err := s.setHostPluginOn("example-cli", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.agentApp("sample"); ok {
		t.Fatal("disabled plugin still launches")
	}
	if err := s.removeHostPlugin("example-cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.profile, "cli-uninstall", "example-cli")); err != nil {
		t.Fatal(err)
	}
}

// Exercise the same installer used by a terminal, entirely in a private
// home. The fake npm command writes the layout of a global package.
func TestCLIPackageLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux environment helper")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	home := t.TempDir()
	npm := `#!/bin/bash
set -eu
test "$1 $2 $3" = 'install --global --prefix'
test "$PWD" = "$4"
[[ " $* " == *" --ignore-scripts "* ]]
echo "${!#}" >> "$HOME/calls"
case "${!#}" in
  tool@3.0.0) exit 1;;
  tool@4.0.0) exit 0;;
esac
dir="$4/lib/node_modules/tool"
mkdir -p "$dir" "$4/bin"
spec="${!#}"
printf '{"name":"tool","version":"%s"}' "${spec#*@}" > "$dir/package.json"
printf '#!/bin/bash\necho "%s:$PWD:$1"\n' "$spec" > "$dir/start"
chmod +x "$dir/start"
ln -s ../lib/node_modules/tool/start "$4/bin/ex"
`
	if err := os.WriteFile(filepath.Join(home, "npm"), []byte(npm), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	run := func(wantOK bool, args ...string) string {
		t.Helper()
		command := cliPackageCommand(args...)
		cmd := exec.Command(command[0], command[1:]...)
		cmd.Dir = home
		out, err := cmd.CombinedOutput()
		if (err == nil) != wantOK {
			t.Fatalf("operation %v: %v %s", args, err, out)
		}
		return string(out)
	}
	open := func(spec string, wantOK bool) {
		t.Helper()
		arg := "hello; world"
		got := run(wantOK, "run", "test-cli", "sample", spec, "ex", arg)
		if wantOK && !strings.Contains(got, spec+":"+home+":"+arg) {
			t.Fatalf("wrong execution: %s", got)
		}
	}
	// A second launch during the first download waits for the same prefix.
	first := cliPackageCommand("run", "test-cli", "sample", "tool@1.0.0", "ex")
	cmd := exec.Command(first[0], first[1:]...)
	cmd.Dir = home
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	open("tool@1.0.0", true)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	open("tool@1.0.0", true)
	open("tool@2.0.0", true)
	open("tool@3.0.0", false)
	open("tool@4.0.0", false)
	open("tool@2.0.0", true)
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil || string(calls) != "tool@1.0.0\ntool@2.0.0\ntool@3.0.0\ntool@4.0.0\n" {
		t.Fatalf("unexpected npm calls: %q %v", calls, err)
	}
	folder := filepath.Join(home, ".local", "share", "agent-cli", "test-cli")
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 {
		t.Fatalf("old versions or failed installs left: %v %v", entries, err)
	}
	run(true, "remove", "test-cli")
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("prefix not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "calls")); err != nil {
		t.Fatal("uninstall removed unrelated data")
	}
}

func TestCLIDeclarationVisibleInReview(t *testing.T) {
	before := hostbridge.Manifest{Kind: hostbridge.KindGuest}
	after := before
	after.Contributes = &hostbridge.Contributes{CLIApps: []hostbridge.CLIApp{{App: "sample", Title: "Sample", NPM: "sample@1.0.0"}}}
	if changes := devSurfaceChanges(before, after); !slices.Equal(changes, []string{"cliApps"}) {
		t.Fatalf("CLI changes missing: %v", changes)
	}
	if got := hostContributes(after.Contributes).CLIApps; len(got) != 1 || got[0].NPM != "sample@1.0.0" {
		t.Fatalf("missing package in plugin details: %v", got)
	}
}
