//go:build !windows

package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeDesktopUnit stands in for systemd and the session: start launches a
// session that opens the unlock channel after a delay, reads the key and
// becomes active, or fails like systemd's TimeoutStartSec when it has not
// become active in time.
const fakeDesktopSystemctl = `#!/bin/bash
state="$UNIT_DIR/state"
[ -f "$state" ] || echo inactive > "$state"
cmd=$1; shift
[ "$cmd" = --quiet ] && { cmd=$1; shift; }
[ "${1:-}" = --quiet ] && shift
case "$cmd" in
  is-active) [ "$(cat "$state")" = active ] ;;
  is-failed) [ "$(cat "$state")" = failed ] ;;
  reset-failed) echo inactive > "$state" ;;
  start)
    [ "$(cat "$state")" = inactive ] || exit 0
    echo activating > "$state"
    nohup bash -c '
      end=$((SECONDS + UNIT_TIMEOUT))
      until [ "$SECONDS" -ge "$CHANNEL_DELAY" ]; do
        [ "$SECONDS" -ge "$end" ] && { echo failed > "$UNIT_DIR/state"; exit 1; }
        sleep .1
      done
      mkfifo -m 0600 "$RUNTIME/unlock"
      read -r key < "$RUNTIME/unlock"
      rm -f "$RUNTIME/unlock"
      printf %s "$key" > "$UNIT_DIR/key"
      echo active > "$UNIT_DIR/state"
      exec sleep 600
    ' >/dev/null 2>&1 &
    echo $! > "$UNIT_DIR/session.pid"
    ;;
  stop)
    echo stop >> "$UNIT_DIR/calls"
    if [ -f "$UNIT_DIR/session.pid" ]; then kill "$(cat "$UNIT_DIR/session.pid")" 2>/dev/null || :; fi
    rm -f "$RUNTIME/unlock"
    echo inactive > "$state"
    ;;
esac
`

type fakeDesktop struct {
	t       *testing.T
	dir     string
	runtime string
	script  string
	env     []string
}

// The start script runs only in the Debian guest. The tests need POSIX FIFOs
// and signals, so they run on the macOS and Linux hosts only.
func newFakeDesktop(t *testing.T, channelDelay, unitTimeout int) *fakeDesktop {
	t.Helper()
	for _, tool := range []string{"bash", "mkfifo", "timeout", "seq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	dir := t.TempDir()
	f := &fakeDesktop{t: t, dir: dir, runtime: filepath.Join(dir, "run")}
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{bin, f.runtime} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(fakeDesktopSystemctl), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\nexec \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	f.script = strings.ReplaceAll(claudeDesktopStart, "/run/cage-desktop", f.runtime)
	f.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "UNIT_DIR="+dir, "RUNTIME="+f.runtime,
		"CHANNEL_DELAY="+strconv.Itoa(channelDelay), "UNIT_TIMEOUT="+strconv.Itoa(unitTimeout))
	t.Cleanup(func() {
		if pid, ok := f.sessionPID(); ok {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return f
}

func (f *fakeDesktop) command(key string) *exec.Cmd {
	cmd := exec.Command("bash", "-c", f.script, "cage-claude-start")
	cmd.Env = f.env
	cmd.Stdin = strings.NewReader(key)
	return cmd
}

func (f *fakeDesktop) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, name))
	return strings.TrimSpace(string(b))
}

func (f *fakeDesktop) sessionPID() (int, bool) {
	pid, err := strconv.Atoi(f.read("session.pid"))
	return pid, err == nil && pid > 0
}

func (f *fakeDesktop) sessionAlive() bool {
	pid, ok := f.sessionPID()
	return ok && syscall.Kill(pid, 0) == nil
}

// Issue #1216: on a slow guest the session opens the unlock channel after
// more than 15 s, while the unit may still start for 45 s. Opening Desktop
// must wait for it and succeed instead of reporting a channel timeout.
func TestClaudeDesktopStartWaitsForSlowUnlockChannel(t *testing.T) {
	t.Parallel()
	f := newFakeDesktop(t, 17, 45)
	out, err := f.command("test-only-key").CombinedOutput()
	if err != nil {
		t.Fatalf("opening a slowly starting Desktop failed: %v %s", err, out)
	}
	if got := f.read("state"); got != "active" {
		t.Fatalf("unit state %q, want active", got)
	}
	if got := f.read("key"); got != "test-only-key" {
		t.Fatalf("session received key %q", got)
	}
	if strings.Contains(f.read("calls"), "stop") {
		t.Fatal("a successful start stopped the unit")
	}
}

// An interrupted open must not leave a session waiting for a key that will
// never come: the requested start is stopped and the next open starts clean.
func TestClaudeDesktopStartInterruptedLeavesNoWaitingSession(t *testing.T) {
	t.Parallel()
	f := newFakeDesktop(t, 600, 600)
	cmd := f.command("test-only-key")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !f.sessionAlive() {
		if time.Now().After(deadline) {
			t.Fatal("session never started")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err == nil {
		t.Fatal("interrupted open reported success")
	}
	if got := f.read("state"); got != "inactive" {
		t.Fatalf("unit left %q after the open was interrupted", got)
	}
	deadline = time.Now().Add(5 * time.Second)
	for f.sessionAlive() {
		if time.Now().After(deadline) {
			t.Fatal("session still waiting for the key after the open was interrupted")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// When the unit gives up, the error names the failed session and nothing
// keeps running.
func TestClaudeDesktopStartReportsFailedSession(t *testing.T) {
	t.Parallel()
	f := newFakeDesktop(t, 600, 1)
	out, err := f.command("test-only-key").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "图形会话未能启动") {
		t.Fatalf("failed session not reported: %v %s", err, out)
	}
	if f.sessionAlive() {
		t.Fatal("failed session still running")
	}
}

// A Desktop that is already running without Cage's keyring is the user's
// own; refusing to reuse it must not stop it.
func TestClaudeDesktopStartKeepsUnmanagedRunningDesktop(t *testing.T) {
	t.Parallel()
	f := newFakeDesktop(t, 0, 45)
	if err := os.WriteFile(filepath.Join(f.dir, "state"), []byte("active\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := f.command("test-only-key").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "请先保存并关闭现有 Claude Desktop") {
		t.Fatalf("unmanaged Desktop not reported: %v %s", err, out)
	}
	if got := f.read("state"); got != "active" || strings.Contains(f.read("calls"), "stop") {
		t.Fatalf("unmanaged Desktop was stopped: state %q", got)
	}
}
