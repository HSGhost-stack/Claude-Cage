package workbench

import "testing"

// With no agent plugin installed the phone lists Claude Desktop alone; the
// built-in Codex and Antigravity declarations name desktop programs that are
// not installed, so they are left out rather than offered and failing.
func TestMobileAppsFollowWhatIsInstalled(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	apps := s.mobileApps()
	if len(apps) != 1 || apps[0].ID != claudeAgentID || apps[0].Title != "Claude Desktop" {
		t.Fatalf("apps %+v", apps)
	}
	if err := s.setClaudeComponent(claudeDesktopComponent, false); err != nil {
		t.Fatal(err)
	}
	if apps := s.mobileApps(); len(apps) != 0 {
		t.Fatalf("removed Claude Desktop still listed: %+v", apps)
	}
}

// The sources kept out of the phone's project list are saved on this
// computer, checked and without repeats.
func TestHiddenSourcesAreSavedChecked(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	if got := s.hiddenSources(); len(got) != 0 {
		t.Fatalf("hidden before any setting: %v", got)
	}
	if err := writePrivate(s.hiddenSourcesPath(), map[string]any{"hidden": []string{"claude:desktop", "codex:cli", "claude:desktop", "../x", "bad"}}); err != nil {
		t.Fatal(err)
	}
	if got := s.hiddenSources(); len(got) != 2 || got[0] != "claude:desktop" || got[1] != "codex:cli" {
		t.Fatalf("hidden %v", got)
	}
}
