//go:build !windows

package workbench

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopCLIEntryIsOptional(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".local/share/plugins/demo/desktop-cli.py")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	_, script, found := strings.Cut(linuxAppDesktop, "# Only a conversation adapter")
	if !found {
		t.Fatal("desktop CLI section missing")
	}
	script, _, _ = strings.Cut("# Only a conversation adapter"+script, "# The neutral launcher")
	check := func(spec, want string) {
		t.Helper()
		cmd := exec.Command("bash", "-eu", "-c", script+`printf '%s' "${DEMO_CLI_PATH-}"`)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "launch=" + base64.StdEncoding.EncodeToString([]byte(spec))}
		if got, err := cmd.CombinedOutput(); err != nil || string(got) != want {
			t.Fatalf("CLI path = %q, want %q (%v)", got, want, err)
		}
	}
	const bridge = `{"cliEnv":"DEMO_CLI_PATH","cliFolder":"demo"}`
	check(bridge, "")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	check(bridge, path)
	check(`{"args":["--test"]}`, "")
	check(`{"cliEnv":"DEMO_CLI_PATH","cliFolder":"../plugins/demo"}`, "")
}
