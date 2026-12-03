package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestClaudeDesktopSnapshotFailureReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("snapshot executes in the Linux guest; fixture requires POSIX executables")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	for name, script := range map[string]string{
		"dpkg-query": "#!/bin/sh\nprintf 'install ok installed\\n4.4212.0\\n'\n",
		"systemctl":  "#!/bin/sh\nif [ \"$1\" = is-active ]; then printf '%s\\n' \"$TEST_ACTIVE\"; else printf '%s\\n' \"$TEST_RESULT\"; fi\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ active, result, want string }{
		{"failed", "oom-kill", "oom-kill"}, {"failed", "exit-code", ""}, {"active", "oom-kill", ""},
	} {
		cmd := exec.Command("sh", "-c", claudeDesktopSnapshot)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "TEST_ACTIVE="+tc.active, "TEST_RESULT="+tc.result)
		out, err := cmd.CombinedOutput()
		var state claudeDesktopState
		if err != nil || json.Unmarshal(out, &state) != nil {
			t.Fatalf("snapshot: %v %s", err, out)
		}
		if state.FailureReason != tc.want || state.Failed != (tc.active == "failed") || state.Running != (tc.active == "active") {
			t.Fatalf("%+v: %+v", tc, state)
		}
	}
}

func TestClaudeDesktopControlBoundary(t *testing.T) {
	s := testServer(t)
	for _, path := range []string{"/api/claude-desktop/install", "/api/claude-desktop/update", "/api/claude-desktop/start", "/api/claude-desktop/stop"} {
		if w := request(s, "POST", path, s.origin, "{}", false); w.Code != 401 {
			t.Fatalf("%s without session: %d", path, w.Code)
		}
		if w := request(s, "POST", path, "https://claude.ai", "{}", true); w.Code != 403 {
			t.Fatalf("%s cross-origin: %d", path, w.Code)
		}
		if w := request(s, "POST", path, s.origin, `{"command":"touch /tmp/untrusted"}`, true); w.Code != 400 {
			t.Fatalf("%s accepted arbitrary command: %d", path, w.Code)
		}
		if w := request(s, "POST", path, s.origin, "{}", true); w.Code != 409 {
			t.Fatalf("%s must require running VM: %d", path, w.Code)
		}
	}
	for _, body := range []string{`{"width":1,"height":1000}`, `{"width":8193,"height":1000}`, `{"width":1000,"height":8193}`, `{"width":"1024;command","height":768}`,
		`{"width":1000,"height":800,"scale":0.5}`, `{"width":1000,"height":800,"scale":4.5}`, `{"width":1000,"height":800,"scale":"2;command"}`} {
		if w := request(s, "POST", "/api/claude-desktop/resize", s.origin, body, true); w.Code != 400 {
			t.Fatalf("invalid geometry: %d", w.Code)
		}
	}
}

func TestClaudeDesktopUpdateStopsAndRestartsRunningInstances(t *testing.T) {
	acctA := strings.Repeat("a", 24)
	acctBrowserOnly := strings.Repeat("b", 24)
	acctStopped := strings.Repeat("c", 24)

	setupServer := func(t *testing.T) (*Server, *[]string) {
		t.Helper()
		s := testServer(t)
		accounts := []claudeAccount{
			{ID: acctA, Label: "工作", DesktopInstanceID: acctA},
			{ID: acctBrowserOnly, Label: "浏览器", DesktopInstanceID: acctBrowserOnly, BrowserProfile: true},
			{ID: acctStopped, Label: "备用", DesktopInstanceID: acctStopped},
		}
		if err := s.saveClaudeAccounts(claudeAccountList{Accounts: accounts}); err != nil {
			t.Fatal(err)
		}
		var trace []string
		s.desktopAction = func(_ context.Context, instance string, _ claudeAccount, action string) error {
			trace = append(trace, action+":"+instance)
			return nil
		}
		s.claudeDesktopHooks = &claudeDesktopTestHooks{
			inspect: func(context.Context) (map[string]desktopObservation, error) {
				return map[string]desktopObservation{
					"default":       {Running: true},
					acctA:           {Running: true, BrowserOnly: false},
					acctBrowserOnly: {Running: true, BrowserOnly: true},
					acctStopped:     {Running: false},
				}, nil
			},
			stopDefault: func(context.Context) error {
				trace = append(trace, "stop:default")
				return nil
			},
			startDefault: func() error {
				trace = append(trace, "start:default")
				return nil
			},
			maintenance: func(_ context.Context, script string) error {
				if !strings.Contains(script, "claude-desktop") {
					t.Fatalf("unexpected maintenance script: %q", script)
				}
				trace = append(trace, "maintenance")
				return nil
			},
		}
		return s, &trace
	}

	t.Run("stops-updates-and-restarts-active-desktops", func(t *testing.T) {
		s, trace := setupServer(t)
		beforeRev := s.desktopCatalogRevision.Load()
		if err := s.updateClaudeDesktop(); err != nil {
			t.Fatalf("updateClaudeDesktop: %v", err)
		}
		want := []string{
			"stop:" + acctA,
			"stop:default",
			"maintenance",
			"start:default",
			"start:" + acctA,
		}
		if !reflect.DeepEqual(*trace, want) {
			t.Fatalf("trace=%v, want %v", *trace, want)
		}
		if s.desktopCatalogRevision.Load() <= beforeRev {
			t.Fatal("expected desktopCatalogRevision to advance after update")
		}
	})

	t.Run("maintenance-failure-does-not-restart", func(t *testing.T) {
		s, trace := setupServer(t)
		s.claudeDesktopHooks.maintenance = func(context.Context, string) error {
			*trace = append(*trace, "maintenance-fail")
			return errors.New("apt failed")
		}
		err := s.updateClaudeDesktop()
		if err == nil || !strings.Contains(err.Error(), "apt failed") {
			t.Fatalf("expected maintenance error, got %v", err)
		}
		want := []string{"stop:" + acctA, "stop:default", "maintenance-fail"}
		if !reflect.DeepEqual(*trace, want) {
			t.Fatalf("trace=%v, want %v", *trace, want)
		}
	})

	t.Run("restart-failure-reports-updated-and-reopen-error", func(t *testing.T) {
		s, _ := setupServer(t)
		s.claudeDesktopHooks.startDefault = func() error {
			return errors.New("display timeout")
		}
		err := s.updateClaudeDesktop()
		if err == nil || !strings.Contains(err.Error(), "Claude Desktop 已更新") || !strings.Contains(err.Error(), "display timeout") {
			t.Fatalf("unexpected restart error: %v", err)
		}
	})
}
