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
