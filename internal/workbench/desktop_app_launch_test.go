package workbench

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestValidateDesktopLaunchArgs(t *testing.T) {
	got, err := validateDesktopLaunchArgs([]string{"--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1", "--remote-debugging-address", "localhost", "--remote-debugging-address=[::1]"})
	if err != nil {
		t.Fatalf("valid args rejected: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d args, want 5", len(got))
	}

	cases := []struct {
		name string
		args []string
	}{
		{"empty arg", []string{""}},
		{"too many", make([]string, maxDesktopLaunchArgs+1)},
		{"too long", []string{strings.Repeat("a", maxDesktopLaunchArgBytes+1)}},
		{"newline", []string{"--flag\n--other"}},
		{"nul", []string{"--flag\x00x"}},
		{"non-loopback eq", []string{"--remote-debugging-address=0.0.0.0"}},
		{"non-loopback wildcard", []string{"--remote-debugging-address=::"}},
		{"non-loopback separate", []string{"--remote-debugging-address", "0.0.0.0"}},
		{"dangling address flag", []string{"--remote-debugging-address"}},
	}
	for i := range cases[1].args {
		cases[1].args[i] = "--x"
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateDesktopLaunchArgs(tc.args); err == nil {
				t.Fatalf("expected error for %s (%v)", tc.name, tc.args)
			}
		})
	}
}

func TestDesktopAppLaunchArgsHTTPAndPersistence(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "antigravity-app", "antigravity", "Antigravity")

	// Readable and writable even while the environment is stopped.
	w := request(s, "GET", "/api/desktop-apps/antigravity-app/antigravity/launch-args", s.origin, "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET launch-args: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Args) != 0 {
		t.Fatalf("initial args = %v, want empty", got.Args)
	}

	w = request(s, "POST", "/api/desktop-apps/antigravity-app/antigravity/launch-args", s.origin, `{"args":["--remote-debugging-port=0","--disable-gpu"]}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("POST launch-args: %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Args, []string{"--remote-debugging-port=0", "--disable-gpu"}) {
		t.Fatalf("saved args = %v", got.Args)
	}

	// Effective args merge manifest args, app-level args, and per-account args in order.
	target, ok := s.desktopAppTarget("antigravity-app", "antigravity")
	if !ok {
		t.Fatal("desktopAppTarget not found")
	}
	if !slices.Equal(s.effectiveDesktopAppArgs(target), []string{"--remote-debugging-port=0", "--disable-gpu"}) {
		t.Fatalf("default effective args = %v", s.effectiveDesktopAppArgs(target))
	}
	target.account = &appAccountLaunch{
		args:     []string{"--from-manifest"},
		userArgs: []string{"--per-account"},
	}
	wantMerged := []string{"--from-manifest", "--remote-debugging-port=0", "--disable-gpu", "--per-account"}
	if !slices.Equal(s.effectiveDesktopAppArgs(target), wantMerged) {
		t.Fatalf("account effective args = %v, want %v", s.effectiveDesktopAppArgs(target), wantMerged)
	}

	// Dangerous debug address is rejected and existing config stays intact.
	w = request(s, "POST", "/api/desktop-apps/antigravity-app/antigravity/launch-args", s.origin, `{"args":["--remote-debugging-address=0.0.0.0"]}`, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("dangerous arg status = %d, want 400", w.Code)
	}
	if !slices.Equal(s.desktopAppLaunchArgs("antigravity-app/antigravity"), []string{"--remote-debugging-port=0", "--disable-gpu"}) {
		t.Fatalf("existing args clobbered after rejected write")
	}

	// Clearing removes the entry cleanly.
	w = request(s, "POST", "/api/desktop-apps/antigravity-app/antigravity/launch-args", s.origin, `{"args":[]}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("clear launch-args: %d %s", w.Code, w.Body.String())
	}
	if len(s.desktopAppLaunchArgs("antigravity-app/antigravity")) != 0 {
		t.Fatalf("args not cleared")
	}

	// A file written by a newer Cage version is never overwritten.
	if err := os.WriteFile(filepath.Join(s.profile, "desktop-app-launch.json"), []byte(`{"version":99,"apps":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w = request(s, "POST", "/api/desktop-apps/antigravity-app/antigravity/launch-args", s.origin, `{"args":["--remote-debugging-port=0"]}`, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("newer file status = %d, want 400", w.Code)
	}
}

func TestAppAccountLaunchArgsUpdateAndTarget(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	if _, err := f.s.setDesktopAppLaunchArgs("example-app/example", []string{"--remote-debugging-port=0"}); err != nil {
		t.Fatal(err)
	}

	w := request(f.s, "POST", "/api/app-accounts", f.s.origin, `{"app":"example","action":"add"}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	var added struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}

	w = request(f.s, "POST", "/api/app-accounts", f.s.origin, `{"app":"example","action":"update","id":"`+added.ID+`","launch_args":["--disable-gpu"]}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("update launch_args: %d %s", w.Code, w.Body.String())
	}

	apps := f.list(t)
	entry := apps["example"]
	if !slices.Equal(entry.DesktopLaunchArgs, []string{"--remote-debugging-port=0"}) {
		t.Fatalf("DesktopLaunchArgs = %v", entry.DesktopLaunchArgs)
	}
	if len(entry.Accounts) != 1 || !slices.Equal(entry.Accounts[0].LaunchArgs, []string{"--disable-gpu"}) {
		t.Fatalf("account LaunchArgs = %+v", entry.Accounts)
	}

	p, ok := f.s.pluginApp("example")
	if !ok {
		t.Fatal("pluginApp example not found")
	}
	target, err := f.s.appAccountDesktopTarget(p, added.ID)
	if err != nil {
		t.Fatal(err)
	}
	merged := f.s.effectiveDesktopAppArgs(target)
	if len(merged) < 3 || merged[len(merged)-2] != "--remote-debugging-port=0" || merged[len(merged)-1] != "--disable-gpu" {
		t.Fatalf("merged args = %v", merged)
	}
}
