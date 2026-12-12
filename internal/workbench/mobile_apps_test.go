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

func TestPhoneDesktopOwnerFollowsPhysicalWindow(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	const owner, other = "aaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbb"
	check := func(want string) {
		t.Helper()
		apps := s.mobileApps()
		if want == "" && len(apps) != 0 || want != "" && (len(apps) != 1 || apps[0].DefaultAccountID != want || len(apps[0].Accounts) != 0) {
			t.Fatalf("expected default binding %q, got %+v", want, apps)
		}
		for _, account := range []string{"default", owner, other} {
			if !validPhoneDesktopApp(claudeAgentID, account) {
				t.Fatal("invalid desktop request", account)
			}
			desktop, status, _ := s.resolvePhoneDesktopApp(claudeAgentID, account)
			if (status == 0) != (account == want) || desktop.instance != "" {
				t.Fatalf("expected %q, requested %q, got %+v %d", want, account, desktop, status)
			}
		}
	}
	check("default")
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: owner, Source: "managed", DesktopInstanceID: "default"},
		{ID: other, Source: "default", Email: "default@example.org", DesktopInstanceID: other},
	}}
	save := func() {
		if err := s.saveClaudeAccounts(list); err != nil {
			t.Fatal(err)
		}
	}
	save()
	check(owner)
	list.Accounts[0].DesktopInstanceID, list.Accounts[1].DesktopInstanceID = owner, "default"
	save()
	check(other)
	list.Accounts[1].DesktopInstanceID, list.DefaultDesktopRemoved = "", true
	save()
	check("")
	list.DefaultDesktopRemoved = false
	list.RestoredDefault = &restoredDefaultDesktop{AccountID: owner}
	save()
	check(owner)
}

func TestPhoneDesktopDefaultRequiresKnownHome(t *testing.T) {
	record := mobileRecord{Account: claudeSelection{GuestID: "default"}}
	if record.snapshot().DefaultHome {
		t.Fatal("unknown home assumed to be default")
	}
	record.GuestConfig = "/home/user/.claude"
	if !record.snapshot().DefaultHome {
		t.Fatal("default home was not recognized")
	}
	record.Account.ID = "aaaaaaaaaaaaaaaaaaaaaaaa"
	if record.snapshot().DefaultHome {
		t.Fatal("explicit account ID must take precedence")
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
