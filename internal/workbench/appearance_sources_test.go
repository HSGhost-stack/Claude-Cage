package workbench

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentAppearanceSources(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	file := filepath.Join(f.s.hostPluginDir(), "example-accounts", "agent-appearance.json")
	read := func() []appearanceSource {
		w := httptest.NewRecorder()
		f.s.appearanceSources(w, nil)
		var reply struct {
			Sources []appearanceSource `json:"sources"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Sources
	}
	if len(read()) != 0 {
		t.Fatal("no appearance provider installed")
	}
	a := defaultAppearance()
	write := func() {
		data, err := json.Marshal(map[string]agentThemes{"excli": {a.Light, a.Dark}, "foreign": {a.Light, a.Dark}})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	got := read()
	if len(got) != 1 || got[0].ID != "excli" || got[0].Themes == nil || got[0].Themes.Light.Preset != "" || got[0].Themes.Dark.Ink != a.Dark.Ink {
		t.Fatalf("wrong sources %+v", got)
	}
	a.Light.Surface = "invalid"
	write()
	if len(read()) != 0 {
		t.Fatal("accepted malformed palette")
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 1 || got[0].ID != "codex" || got[0].Themes != nil {
		t.Fatal(got)
	}
}
