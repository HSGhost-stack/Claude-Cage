package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// removeFixture runs the removal script against programs that only record
// what they were asked: nothing of the machine running the test is touched.
type removeFixture struct {
	t                    *testing.T
	dir, state, log, bin string
	script               string
}

func newRemoveFixture(t *testing.T, state string) *removeFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the script runs in the Linux guest; the fixture needs POSIX executables")
	}
	dir := t.TempDir()
	f := &removeFixture{t: t, dir: dir, state: filepath.Join(dir, "state"), log: filepath.Join(dir, "log"), bin: filepath.Join(dir, "bin")}
	for _, folder := range []string{f.bin, filepath.Join(dir, "home"), filepath.Join(dir, "run")} {
		if err := os.MkdirAll(folder, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.state, []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		// Runs what it is given, except removals, which it only records.
		"sudo": `printf 'sudo %s\n' "$*" >> "$TEST_LOG"
case "$1" in rm) exit 0 ;; esac
exec "$@"`,
		"systemctl": `if [ "$1" = is-active ]; then
  for unit in $TEST_ACTIVE; do [ "$unit" = "$3" ] && exit 0; done
  exit 3
fi
exit 0`,
		"dpkg-query": `test -s "$TEST_STATE" || exit 1
cat "$TEST_STATE"`,
		"apt-get": `printf 'apt-get %s\n' "$*" >> "$TEST_LOG"
test -t 0 && exit 97
case "$TEST_APT" in
  fail) exit 100 ;;
  keeps) exit 0 ;;
esac
: > "$TEST_STATE"`,
		"find":  `printf 'find %s\n' "$*" >> "$TEST_LOG"`,
		"flock": `exit "${TEST_LOCKED:-0}"`,
	} {
		if err := os.WriteFile(filepath.Join(f.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// The script looks at the windows under /run; the fixture's stand in.
	f.script = strings.ReplaceAll(claudeDesktopRemove, "/run/", filepath.Join(dir, "run")+"/")
	if f.script == claudeDesktopRemove {
		t.Fatal("the script no longer looks under /run")
	}
	return f
}

func (f *removeFixture) window(name string, browserOnly bool) {
	f.t.Helper()
	folder := filepath.Join(f.dir, "run", name)
	if err := os.MkdirAll(folder, 0755); err != nil {
		f.t.Fatal(err)
	}
	if browserOnly {
		if err := os.WriteFile(filepath.Join(folder, "browser-only"), nil, 0644); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *removeFixture) run(env ...string) (string, string, error) {
	f.t.Helper()
	// As the workbench runs it: the script is the shell's standard input.
	cmd := exec.Command("bash", "-se")
	cmd.Stdin = strings.NewReader(f.script)
	cmd.Env = append([]string{"PATH=" + f.bin + ":" + os.Getenv("PATH"), "HOME=" + filepath.Join(f.dir, "home"),
		"TEST_STATE=" + f.state, "TEST_LOG=" + f.log}, env...)
	out, err := cmd.CombinedOutput()
	log, _ := os.ReadFile(f.log)
	return string(out), string(log), err
}

const (
	removePurge   = "apt-get -o DPkg::Lock::Timeout=60 purge -y claude-desktop\n"
	removeSources = "sudo rm -f /etc/apt/sources.list.d/claude-desktop.list /usr/share/keyrings/claude-desktop-archive-keyring.asc\n"
	removeCache   = "find /var/cache/apt/archives -maxdepth 1 -type f -name claude-desktop_*.deb -delete\n"
)

func TestClaudeDesktopRemoveScriptIsValidShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(claudeDesktopRemove)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// The same lock as installation, so the two never run together.
	if !strings.Contains(claudeDesktopRemove, `"$HOME/.config/workbench/desktop-install.lock"`) {
		t.Fatal("the script does not take the installation's lock")
	}
	// The user's own files stay.
	for _, kept := range []string{".config/Claude", "$HOME/.claude", "autoremove"} {
		if strings.Contains(claudeDesktopRemove, kept) {
			t.Fatalf("the script touches %s", kept)
		}
	}
}

func TestClaudeDesktopRemoveScriptRemovesAnInstalledApplication(t *testing.T) {
	for _, state := range []string{"install ok installed", "deinstall ok config-files", "install ok half-installed", "install ok unpacked"} {
		f := newRemoveFixture(t, state)
		// Other applications' windows and a browser-only one do not hold it back.
		f.window("desktop-"+strings.Repeat("a", 24), false)
		f.window("desktop-"+strings.Repeat("b", 24), true)
		f.window("desktop-session", false)
		f.window("desktop-not-an-instance", false)
		out, log, err := f.run("TEST_ACTIVE=desktop-" + strings.Repeat("b", 24) + ".service desktop-not-an-instance.service")
		if err != nil {
			t.Fatalf("%s: %v %s", state, err, out)
		}
		for _, want := range []string{removePurge, removeSources, removeCache} {
			if !strings.Contains(log, want) {
				t.Fatalf("%s: log lacks %q:\n%s", state, want, log)
			}
		}
		if strings.Index(log, removePurge) > strings.Index(log, removeSources) {
			t.Fatalf("%s: the source went before the package:\n%s", state, log)
		}
		if !strings.Contains(out, "Claude Desktop 已卸载") {
			t.Fatalf("%s: %s", state, out)
		}
	}
}

func TestClaudeDesktopRemoveScriptWithoutThePackageOnlyClearsTheSource(t *testing.T) {
	for _, state := range []string{"", "unknown ok not-installed"} {
		f := newRemoveFixture(t, state)
		out, log, err := f.run()
		if err != nil {
			t.Fatalf("%q: %v %s", state, err, out)
		}
		if strings.Contains(log, "apt-get") || !strings.Contains(log, removeSources) {
			t.Fatalf("%q:\n%s", state, log)
		}
	}
}

func TestClaudeDesktopRemoveScriptRefusesWhileAWindowIsOpen(t *testing.T) {
	account := "desktop-" + strings.Repeat("c", 24)
	for name, active := range map[string]string{"default": "desktop-session.service", "account": account + ".service"} {
		f := newRemoveFixture(t, "install ok installed")
		f.window(account, false)
		out, log, err := f.run("TEST_ACTIVE=" + active)
		if err == nil || !strings.Contains(out, claudeDesktopRemoveWhileOpen) {
			t.Fatalf("%s: %v %s", name, err, out)
		}
		if log != "" {
			t.Fatalf("%s: something was changed:\n%s", name, log)
		}
	}
}

func TestClaudeDesktopRemoveScriptStopsWhenItCannotFinish(t *testing.T) {
	// Installation or an update holds the lock.
	f := newRemoveFixture(t, "install ok installed")
	if out, log, err := f.run("TEST_LOCKED=1"); err == nil || log != "" || !strings.Contains(out, "正在安装或更新") {
		t.Fatalf("locked: %v %s\n%s", err, out, log)
	}
	// apt failed: the source stays, so that the package can still be repaired.
	f = newRemoveFixture(t, "install ok installed")
	if out, log, err := f.run("TEST_APT=fail"); err == nil || strings.Contains(log, "sudo rm") {
		t.Fatalf("apt failure: %v %s\n%s", err, out, log)
	}
	// apt said it was done and the package is still there.
	f = newRemoveFixture(t, "install ok installed")
	if out, _, err := f.run("TEST_APT=keeps"); err == nil || !strings.Contains(out, "卸载没有完成") {
		t.Fatalf("package kept: %v %s", err, out)
	}
}

func TestClaudeDesktopRemoveControlBoundary(t *testing.T) {
	s := testServer(t)
	const path = "/api/claude-desktop/remove"
	if w := request(s, "POST", path, s.origin, "{}", false); w.Code != 401 {
		t.Fatalf("without session: %d", w.Code)
	}
	if w := request(s, "POST", path, "https://claude.ai", "{}", true); w.Code != 403 {
		t.Fatalf("cross-origin: %d", w.Code)
	}
	if w := request(s, "POST", path, s.origin, `{"command":"touch /tmp/untrusted"}`, true); w.Code != 400 {
		t.Fatalf("accepted arbitrary command: %d", w.Code)
	}
	if w := request(s, "POST", path, s.origin, "{}", true); w.Code != 409 {
		t.Fatalf("must require running VM: %d", w.Code)
	}
	if w := request(s, "GET", path, s.origin, "", true); w.Code == 200 {
		t.Fatalf("removal answered a read: %d", w.Code)
	}
	if w := request(s, "POST", "/api/claude-desktop/purge", s.origin, "{}", true); w.Code != 404 {
		t.Fatalf("unknown action: %d", w.Code)
	}
}

func TestClaudeDesktopRemoveRunsTheScriptAndRefreshesTheCatalog(t *testing.T) {
	s := testServer(t)
	var ran []string
	s.claudeDesktopHooks = &claudeDesktopTestHooks{maintenance: func(_ context.Context, script string) error {
		ran = append(ran, script)
		return nil
	}}
	before := s.desktopCatalogRevision.Load()
	if err := s.removeClaudeDesktop(); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || ran[0] != claudeDesktopRemove {
		t.Fatalf("ran %d scripts", len(ran))
	}
	if s.desktopCatalogRevision.Load() <= before {
		t.Fatal("the catalog was not refreshed")
	}
	// Other applications stay usable while it runs, as during its installation.
	if !desktopAppSessionAllowedDuringJob(Job{Running: true, Kind: "claude-desktop-remove"}, "antigravity/antigravity") {
		t.Fatal("removing Claude Desktop blocks other applications")
	}
	if title := jobName("claude-desktop-remove"); title != "卸载 Claude Desktop" {
		t.Fatalf("job title %q", title)
	}
}
