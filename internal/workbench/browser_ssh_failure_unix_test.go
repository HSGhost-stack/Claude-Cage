//go:build !windows

package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// standInSSH replaces the OpenSSH client of browser control with a Bash
// script for the rest of the test. Each start appends a line to the
// returned count file.
func standInSSH(t *testing.T, body string) (count string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	dir := t.TempDir()
	count = filepath.Join(dir, "starts")
	script := filepath.Join(dir, "ssh")
	content := "#!" + bash + "\necho start >> '" + count + "'\n" + body + "\n"
	if err := os.WriteFile(script, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	previous := browserSSHProgram
	browserSSHProgram = func() string { return script }
	t.Cleanup(func() { browserSSHProgram = previous })
	return count
}

func starts(t *testing.T, count string) int {
	t.Helper()
	data, err := os.ReadFile(count)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "start")
}

func browserSSHTestServer(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	s.ready, s.credentials.Token = true, "guest-token"
	t.Cleanup(func() { s.browserClient().close() })
	return s
}

func wheel() *browserInput { return &browserInput{X: 1, Y: 1, DeltaY: 10} }

// A failed SSH handshake or forward reaches the user as a short, fixed reason
// with a code, through the product's browser entry, instead of a bare EOF.
// Nothing OpenSSH printed is passed on, and the connection is not retried.
func TestBrowserSSHFailureNamesItsReason(t *testing.T) {
	cases := []struct {
		name, stderr, code, reason string
	}{
		{"refused", "ssh: connect to host 127.0.0.1 port 60022: Connection refused", "browser.ssh.refused", "拒绝连接"},
		{"auth", "cage@127.0.0.1: Permission denied (publickey).", "browser.ssh.auth", "拒绝了 SSH 认证"},
		{"host key", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nHost key verification failed.", "browser.ssh.host_key", "主机密钥"},
		{"forward", "channel 0: open failed: connect failed: Connection refused\nstdio forwarding failed", "browser.ssh.forward", "浏览器组件没有接受转发"},
		{"handshake", "kex_exchange_identification: Connection closed by remote host\nConnection closed by 127.0.0.1 port 60022", "browser.ssh.handshake", "建立连接时断开"},
		{"unknown", "secret-host-name /home/secret/.ssh/id_ed25519 something odd", "browser.ssh.failed", "未返回可识别的原因"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := ""
			for _, line := range strings.Split(tc.stderr, "\n") {
				lines += "printf '%s\\n' '" + line + "' >&2\n"
			}
			count := standInSSH(t, lines+"exit 255")
			s := browserSSHTestServer(t)
			started := time.Now()
			_, err := s.browserAction(t.Context(), "wheel", wheel())
			if err == nil {
				t.Fatal("a failed SSH connection reported success")
			}
			if elapsed := time.Since(started); elapsed > 4*time.Second {
				t.Fatalf("the failure took %s to report", elapsed)
			}
			message := err.Error()
			if code := usererror.Code(err); code != tc.code {
				t.Fatalf("code = %q, want %q: %s", code, tc.code, message)
			}
			if !strings.Contains(message, tc.reason) || len(message) > 600 {
				t.Fatalf("reason not named or not short: %s", message)
			}
			for _, private := range []string{"EOF", "127.0.0.1", "60022", "cage@", "secret", "id_ed25519", "channel 0", "Permission denied"} {
				if strings.Contains(message, private) {
					t.Fatalf("message passes on %q: %s", private, message)
				}
			}
			if n := starts(t, count); n != 1 {
				t.Fatalf("SSH started %d times for one request", n)
			}
		})
	}
}

// A working connection answers as before, with its authentication, and the
// SSH process ending after the answer is an ordinary end, not an error.
func TestBrowserSSHNormalEndIsNotAFailure(t *testing.T) {
	count := standInSSH(t, `auth=
while IFS= read -r line; do
  case "$line" in "Authorization: Bearer guest-token"*) auth=1;; esac
  [ "$line" = $'\r' ] && break
done
if [ -z "$auth" ]; then
  printf 'HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\nConnection: close\r\n\r\n'
  exit 0
fi
printf 'HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\nConnection: close\r\n\r\n{"ok":true}'
exit 0`)
	s := browserSSHTestServer(t)
	for i := range 2 {
		data, err := s.browserAction(t.Context(), "wheel", wheel())
		if err != nil || string(data) != `{"ok":true}` {
			t.Fatalf("request %d: data=%q err=%v", i, data, err)
		}
	}
	if n := starts(t, count); n != 2 {
		t.Fatalf("SSH started %d times for two requests", n)
	}
	// The second connection's end is seen after its answer; it must not
	// surface on the next request either.
	time.Sleep(100 * time.Millisecond)
	if data, err := s.browserAction(t.Context(), "wheel", wheel()); err != nil || string(data) != `{"ok":true}` {
		t.Fatalf("after ordinary ends: data=%q err=%v", data, err)
	}
}

// Cancelling a request stops its SSH process and reports the cancellation,
// not an SSH failure, even though the stopped process exits abnormally.
func TestBrowserSSHCancelIsNotAFailure(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	standInSSH(t, "echo $$ > '"+pidFile+"'\necho 'Connection reset by peer' >&2\nexec sleep 30")
	s := browserSSHTestServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	started := time.Now()
	_, err := s.browserAction(ctx, "wheel", wheel())
	if err == nil || !errors.Is(err, context.Canceled) || usererror.Code(err) != "" || strings.Contains(err.Error(), "SSH") {
		t.Fatalf("cancellation reported as %v (code %q)", err, usererror.Code(err))
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for processExists(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("SSH process %d survived the cancelled request", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Closing the client while a connection is open is an ordinary end: no
// failure is recorded on it and its process stops.
func TestBrowserSSHCloseDuringReadDoesNotHang(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	standInSSH(t, "echo $$ > '"+pidFile+"'\nexec sleep 30")
	s := browserSSHTestServer(t)
	conn, err := s.dialGuestBrowser(t.Context(), s.browserClient().ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 3)
	go func() { _, err := conn.Read(make([]byte, 1)); done <- err }()
	go func() { _, err := conn.Write([]byte("GET / HTTP/1.1\r\n\r\n")); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stand-in SSH did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	go func() { done <- conn.Close() }()
	for range 3 {
		select {
		case err := <-done:
			var failure *browserSSHFailure
			if errors.As(err, &failure) {
				t.Fatalf("closing reported an SSH failure: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("close, read or write hung")
		}
	}
	data, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	deadline = time.Now().Add(5 * time.Second)
	for pid > 0 && processExists(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("SSH process %d survived closing", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestClassifyBrowserSSHOrdinaryEnds(t *testing.T) {
	if f := classifyBrowserSSH("connection closed by remote host", nil); f != nil {
		t.Fatalf("a clean exit was classified: %v", f)
	}
	killed := exec.Command("bash", "-c", "kill -9 $$")
	if err := killed.Run(); err == nil {
		t.Skip("could not produce a stopped process")
	} else if f := classifyBrowserSSH("", err); f != nil {
		t.Fatalf("a stopped process was classified: %v", f)
	}
}
