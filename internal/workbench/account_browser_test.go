package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAccountBrowserCanBeCreatedBeforeLogin(t *testing.T) {
	s := testServer(t)
	const endpoint = "/api/claude-account-browsers"
	if response := request(s, "POST", endpoint, "https://example.org", `{"label":"待核验"}`, true); response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin browser profile creation: %d", response.Code)
	}
	var profiles []desktopEntry
	for _, label := range []string{"工作", "个人"} {
		response := request(s, "POST", endpoint, s.origin, `{"label":"`+label+`"}`, true)
		var entry desktopEntry
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &entry) != nil {
			t.Fatalf("cannot create browser profile: %d", response.Code)
		}
		if !entry.BrowserProfile || entry.AccountBound || entry.Label != label || entry.Number == 0 || entry.AccountID != entry.ID {
			t.Fatal("browser profile was not saved as a named, unbound account")
		}
		profiles = append(profiles, entry)
	}
	if profiles[0].ID == profiles[1].ID || profiles[0].Number == profiles[1].Number {
		t.Fatal("two account browsers share a profile ID or account number")
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || len(list.Accounts) != 2 || list.PendingLogin != "" {
		t.Fatal("persistent browser drafts must not rely on the active login slot")
	}
	selection, err := s.selectClaudeAccount("auto", false, "")
	if err != nil || selection.ID != "" {
		t.Fatal("unbound browser drafts changed the default Code launch")
	}
	account := list.find(profiles[0].ID)
	if account == nil || account.Enabled || account.guestID() != profiles[0].ID {
		t.Fatal("an unverified account became eligible for scheduling or lost its guest profile")
	}
	command, err := s.routeAccountCommand(context.Background(), account.ID, "true")
	if err != nil || !strings.Contains(command, "ACCOUNT_BROWSER="+accountBrowserOpener) ||
		!strings.Contains(command, "LOGIN_OWNER="+profiles[0].ID) {
		t.Fatal("unbound Code authentication did not select the permanent browser")
	}
}

func TestAccountBrowserRequiresCurrentNetworkGrant(t *testing.T) {
	s := testServer(t)
	markTestVMRunning(t, s)
	s.ready = true
	id := strings.Repeat("a", 24)
	owner := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: id}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{owner}}); err != nil {
		t.Fatal(err)
	}
	_, gate := grantedToolUpdateServer(t)
	s.publishGate(gate.Status())
	pause := func(paused bool) {
		s.mu.Lock()
		s.networkPaused = paused
		s.mu.Unlock()
	}
	pause(true)
	var actions []string
	s.desktopAction = func(_ context.Context, instance string, account claudeAccount, action string) error {
		actions = append(actions, action)
		if action == "browser" {
			pause(true) // Revoke the grant while the guest starts the browser.
		}
		return nil
	}
	base := "/api/desktop-instances/" + id + "/"
	for _, action := range []string{"browser", "browser-ip", "browser-claude"} {
		w := request(s, "POST", base+action, s.origin, "{}", true)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), errBrowserNetwork.Error()) {
			t.Fatalf("%s accepted without a grant: %d %s", action, w.Code, w.Body.String())
		}
	}
	terminal := newTerminalSession(nil)
	terminal.id, terminal.claudeAccountID = "1234567890abcdef", id
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	w := request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin,
		`{"url":"https://claude.ai/oauth/authorize?state=fixture"}`, true)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), errBrowserNetwork.Error()) {
		t.Fatalf("offline login link: %d %s", w.Code, w.Body.String())
	}
	for _, action := range []string{"start", "stop"} {
		w = request(s, "POST", base+action, s.origin, "{}", true)
		if w.Code != http.StatusOK || awaitJobIdle(t, &s.jobs).Error != "" {
			t.Fatalf("ordinary desktop %s blocked: %d %s", action, w.Code, w.Body.String())
		}
	}
	// Hold the operation lock until after admission, then withdraw permission.
	pause(false)
	s.op.Lock()
	w = request(s, "POST", base+"browser-ip", s.origin, "{}", true)
	pause(true)
	s.op.Unlock()
	if w.Code != http.StatusOK || !strings.Contains(awaitJobIdle(t, &s.jobs).Error, errBrowserNetwork.Error()) {
		t.Fatalf("queued browser job did not recheck its grant: %d %s", w.Code, w.Body.String())
	}
	if strings.Join(actions, ",") != "start,stop" {
		t.Fatalf("unauthorized action reached guest: %v", actions)
	}
	pause(false)
	if err := s.openAccountBrowserPage(t.Context(), owner, accountBrowserClaudePage); !errors.Is(err, errBrowserNetwork) || strings.Join(actions, ",") != "start,stop,browser" {
		t.Fatalf("expected authorized launch but no navigation after revocation: %v %v", actions, err)
	}
}

func TestAccountBrowserBindingPreservesExitAndProfile(t *testing.T) {
	s := testServer(t)
	id, node, otherID := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	browser := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: id, ProxyNodeID: node, Label: "工作"}
	other := claudeAccount{ID: otherID, Source: "managed", Email: "other@example.org", Organization: "example"}
	list := claudeAccountList{Accounts: []claudeAccount{browser, other}}
	duplicate := claudeGuestSnapshot{LoggedIn: true, Email: other.Email, Organization: other.Organization}
	if _, err := s.archiveCodeReading(context.Background(), &list, id, duplicate); !errors.Is(err, errAccountBrowserIdentity) {
		t.Fatal("Code accepted another account's identity in this browser")
	}
	if changed, dest, restart := list.bindDesktop(id, duplicate); !changed || dest != id || restart || list.Accounts[0].DesktopStatus != "identity_conflict" {
		t.Fatal("Desktop login conflict moved or restarted the account browser")
	}
	snapshot := claudeGuestSnapshot{LoggedIn: true, Email: "work@example.org", Organization: "example"}
	if changed, dest, restart := list.bindDesktop(id, snapshot); !changed || dest != id || restart {
		t.Fatal("Desktop login did not bind the existing profile in place")
	}
	if err := s.archiveDefaultIfAvailable(t.Context(), &list, snapshot, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || list.find(id) == nil || !list.find(id).CodeUnlinked || list.find(id).guestID() != id {
		t.Fatalf("default login discovery displaced the independent Code profile: %v", err)
	}
	if _, err := s.archiveCodeReading(t.Context(), &list, otherID, snapshot); err == nil {
		t.Fatal("another guest's Code login took over the independent profile")
	}
	selected, err := s.archiveCodeReading(context.Background(), &list, id, snapshot)
	if err != nil || selected.ID != id || selected.GuestID != id {
		t.Fatal("Code login did not use the account already bound by Desktop")
	}
	saved, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	got := saved.find(id)
	if got == nil || got.Email != snapshot.Email || got.CodeUnlinked || !got.BrowserProfile ||
		got.ProxyNodeID != node || got.DesktopInstanceID != id || got.Label != browser.Label {
		t.Fatal("binding changed the saved Chromium directory, name or exit")
	}
}
