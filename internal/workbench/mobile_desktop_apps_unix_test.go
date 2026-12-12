//go:build !windows

package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// While a phone shows a plugin application's display, the computer's resize
// waits and is applied when the phone view lets go (view.py restore_layout).
func TestDesktopAppResizeWaitsForPhoneView(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if runtime.GOOS != "linux" || err != nil {
		t.Skip("the script runs inside the Linux environment")
	}
	root := t.TempDir()
	id := desktopAppInstance("codex-app", "codex")
	run, bin, phone := filepath.Join(root, "run"), filepath.Join(root, "bin"), filepath.Join(root, "phone")
	for _, directory := range []string{run, bin, phone} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		return string(data)
	}
	t.Setenv("CAGE_RESIZE_FIXTURE", root)
	write(filepath.Join(bin, "systemctl"), "#!/bin/sh\necho 4242\n")
	write(filepath.Join(bin, "sudo"), "#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n")
	write(filepath.Join(bin, "xrandr"), "#!/bin/sh\necho \"$*\" >> \"$CAGE_RESIZE_FIXTURE/modes\"\n")
	write(filepath.Join(run, "display"), "5\n")
	resize := func() {
		t.Helper()
		script := desktopAppResizeScript(id, 1000, 800, "")
		script = strings.ReplaceAll(script, "/run/desktop-"+id, run)
		script = strings.ReplaceAll(script, "/run/phone-desktop", phone)
		cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("resize: %v %s", err, output)
		}
	}

	// The phone holds another display (Claude Desktop's, or another app's).
	write(filepath.Join(phone, "layout.json"), `{"width": 2000, "height": 1400, "scale": 2, "minimums": {}, "app": "aaaaaaaaaaaaaaaaaaaaaaaa"}`)
	resize()
	if !strings.Contains(read(filepath.Join(root, "modes")), "--mode mode-1000x800") {
		t.Fatal("a display the phone does not hold was not resized")
	}
	if got := read(filepath.Join(run, "desktop-size")); got != "1000 800 \n" {
		t.Fatalf("latest size not recorded: %q", got)
	}

	// The phone holds this application's display: only the size is recorded.
	os.Remove(filepath.Join(root, "modes"))
	write(filepath.Join(phone, "layout.json"), `{"width": 2000, "height": 1400, "scale": 2, "minimums": {}, "app": "`+id+`"}`)
	resize()
	if modes := read(filepath.Join(root, "modes")); modes != "" {
		t.Fatalf("a display held by the phone was resized: %q", modes)
	}
	if got := read(filepath.Join(run, "desktop-size")); got != "1000 800 \n" {
		t.Fatalf("held size not recorded for the phone's release: %q", got)
	}
}
