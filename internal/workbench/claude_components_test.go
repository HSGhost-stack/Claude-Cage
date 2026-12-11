package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func componentStates(t *testing.T, body string) map[string]bool {
	t.Helper()
	var view claudeComponentsView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	states := map[string]bool{}
	for _, c := range view.Components {
		states[c.Name] = c.Installed
	}
	return states
}

func TestClaudeComponentsAreInstalledUntilRemoved(t *testing.T) {
	s := testServer(t)
	w := request(s, "GET", "/api/claude-components", s.origin, "", true)
	states := componentStates(t, w.Body.String())
	if w.Code != 200 || len(states) != 2 || !states[claudeDesktopComponent] || !states[claudeAccountsComponent] {
		t.Fatalf("a fresh profile must list both as installed: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(s.claudeComponentsPath()); !os.IsNotExist(err) {
		t.Fatal("reading the list wrote a file")
	}
	w = request(s, "POST", "/api/claude-components/claude-accounts/remove", s.origin, "{}", true)
	states = componentStates(t, w.Body.String())
	if w.Code != 200 || states[claudeAccountsComponent] || !states[claudeDesktopComponent] {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	// The choice outlives the process.
	s.claudeComponents = claudeComponentState{}
	if !s.claudeComponentRemoved(claudeAccountsComponent) || s.claudeComponentRemoved(claudeDesktopComponent) {
		t.Fatal("the choice was not read back")
	}
	w = request(s, "POST", "/api/claude-components/claude-accounts/install", s.origin, "{}", true)
	if states = componentStates(t, w.Body.String()); w.Code != 200 || !states[claudeAccountsComponent] {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	s.claudeComponents = claudeComponentState{}
	if s.claudeComponentRemoved(claudeAccountsComponent) {
		t.Fatal("installing again was not saved")
	}
}

func TestClaudeComponentsIgnoreAFileTheyCannotRead(t *testing.T) {
	for _, content := range []string{"{", `{"removed":"claude-desktop"}`, `{"removed":["something-else","../claude-desktop"]}`} {
		s := testServer(t)
		if err := os.WriteFile(s.claudeComponentsPath(), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if s.claudeComponentRemoved(claudeDesktopComponent) || s.claudeComponentRemoved(claudeAccountsComponent) {
			t.Fatalf("%q hid a part", content)
		}
	}
}

func TestClaudeComponentControlBoundary(t *testing.T) {
	s := testServer(t)
	const path = "/api/claude-components/claude-desktop/remove"
	if w := request(s, "POST", path, s.origin, "{}", false); w.Code != 401 {
		t.Fatalf("without session: %d", w.Code)
	}
	if w := request(s, "GET", "/api/claude-components", s.origin, "", false); w.Code != 401 {
		t.Fatalf("list without session: %d", w.Code)
	}
	if w := request(s, "POST", path, "https://claude.ai", "{}", true); w.Code != 403 {
		t.Fatalf("cross-origin: %d", w.Code)
	}
	if w := request(s, "POST", path, s.origin, `{"command":"touch /tmp/untrusted"}`, true); w.Code != 400 {
		t.Fatalf("accepted arbitrary command: %d", w.Code)
	}
	if w := request(s, "POST", path, s.origin, "{}", true); w.Code != 409 {
		t.Fatalf("removing Desktop must require a running environment: %d", w.Code)
	}
	if s.claudeComponentRemoved(claudeDesktopComponent) {
		t.Fatal("a refused removal hid Desktop")
	}
	for _, unknown := range []string{"/api/claude-components/claude-desktop/purge", "/api/claude-components/claude-code/remove", "/api/claude-components/commands/remove"} {
		if w := request(s, "POST", unknown, s.origin, "{}", true); w.Code != 404 {
			t.Fatalf("%s: %d", unknown, w.Code)
		}
	}
	// The removal that 0.2.12 offered on the Desktop action route is gone.
	if w := request(s, "POST", "/api/claude-desktop/remove", s.origin, "{}", true); w.Code != 404 {
		t.Fatalf("old removal route: %d", w.Code)
	}
}

func TestRemovingClaudeDesktopHidesItOnlyAfterTheApplicationIsGone(t *testing.T) {
	s := testServer(t)
	failure := errors.New(claudeDesktopRemoveWhileOpen)
	s.claudeDesktopHooks = &claudeDesktopTestHooks{maintenance: func(context.Context, string) error { return failure }}
	if err := s.removeClaudeDesktopComponent(); !errors.Is(err, failure) {
		t.Fatalf("a refusal was lost: %v", err)
	}
	if s.claudeComponentRemoved(claudeDesktopComponent) {
		t.Fatal("Desktop was hidden although its windows were open")
	}
	failure = nil
	before := s.desktopCatalogRevision.Load()
	if err := s.removeClaudeDesktopComponent(); err != nil {
		t.Fatal(err)
	}
	if !s.claudeComponentRemoved(claudeDesktopComponent) || s.desktopCatalogRevision.Load() <= before {
		t.Fatal("Desktop is still listed after its removal")
	}
	// Nothing installs or opens it until it is put back; closing still answers as before.
	for _, action := range []string{"install", "update", "start"} {
		w := request(s, "POST", "/api/claude-desktop/"+action, s.origin, "{}", true)
		if w.Code != 409 || !strings.Contains(w.Body.String(), claudeDesktopRemovedMessage) {
			t.Fatalf("%s after removal: %d %s", action, w.Code, w.Body)
		}
	}
	if w := request(s, "POST", "/api/claude-desktop/stop", s.origin, "{}", true); strings.Contains(w.Body.String(), claudeDesktopRemovedMessage) {
		t.Fatalf("closing was refused: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/desktop-instances/"+strings.Repeat("a", 24)+"/start", s.origin, "{}", true); s.accountDesktopsSupported() && !strings.Contains(w.Body.String(), claudeDesktopRemovedMessage) {
		t.Fatalf("an account's Desktop still opens: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/desktop-instances", s.origin, "{}", true); s.accountDesktopsSupported() && !strings.Contains(w.Body.String(), claudeDesktopRemovedMessage) {
		t.Fatalf("a new Desktop window can still be made: %d %s", w.Code, w.Body)
	}
	w := request(s, "POST", "/api/claude-components/claude-desktop/install", s.origin, "{}", true)
	if states := componentStates(t, w.Body.String()); w.Code != 200 || !states[claudeDesktopComponent] {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/claude-desktop/start", s.origin, "{}", true); strings.Contains(w.Body.String(), claudeDesktopRemovedMessage) {
		t.Fatalf("Desktop stays refused after it was put back: %d %s", w.Code, w.Body)
	}
}

func TestRemovingClaudeAccountsParksThemWithoutChangingTheFile(t *testing.T) {
	s := testServer(t)
	now := time.Now().Unix()
	first, second := strings.Repeat("a", 24), strings.Repeat("b", 24)
	account := func(id, email string) claudeAccount {
		return claudeAccount{ID: id, Label: email, Email: email, Enabled: true, Status: "ready", HandoffGroup: "team", CheckedAt: now}
	}
	list := claudeAccountList{Accounts: []claudeAccount{account(first, "a@example.com"), account(second, "b@example.com")}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	// Written once more as read, so the file is in the form every later save gives it.
	list, err := s.loadClaudeAccounts()
	if err == nil {
		err = s.saveClaudeAccounts(list)
	}
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.profile, "claude-accounts.json")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	record := &mobileRecord{Terminal: true, Launcher: "claude", Account: claudeSelection{ID: first, GuestID: first, Subject: claudeIdentityHash("a@example.com", "")}}
	loaded, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if options := switchCandidates(loaded, record); len(options) != 1 || options[0].ID != second {
		t.Fatalf("the test's accounts cannot hand over to each other: %+v", options)
	}
	explicit, err := s.selectClaudeAccount(first, false, "")
	if err != nil || explicit.ID != first {
		t.Fatalf("explicit account before removal: %+v %v", explicit, err)
	}

	if w := request(s, "POST", "/api/claude-components/claude-accounts/remove", s.origin, "{}", true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	// New terminals use the environment's own sign-in.
	for _, requested := range []string{"", "auto"} {
		if selection, err := s.selectClaudeAccount(requested, false, ""); err != nil || selection != (claudeSelection{}) {
			t.Fatalf("automatic selection %q while removed: %+v %v", requested, selection, err)
		}
	}
	// A conversation that belongs to an account still resumes with it.
	if selection, err := s.selectClaudeAccount(first, false, ""); err != nil || selection != explicit {
		t.Fatalf("explicit account while removed: %+v %v", selection, err)
	}
	if _, err := s.selectClaudeAccount("", true, ""); err == nil || err.Error() != claudeAccountsRemovedMessage {
		t.Fatalf("a new account could be signed in: %v", err)
	}
	if _, err := s.selectClaudeAccount(first, true, ""); err == nil || err.Error() != claudeAccountsRemovedMessage {
		t.Fatalf("an account could be signed in again: %v", err)
	}
	// Accounts are no longer switched.
	parked, err := s.loadClaudeAccounts()
	if err != nil || len(parked.Accounts) != 2 {
		t.Fatalf("the registry itself must still read in full: %+v %v", parked, err)
	}
	if options := switchCandidates(parked, record); len(options) != 0 {
		t.Fatalf("a parked account was offered: %+v", options)
	}
	// The list reads as empty and cannot be changed.
	w := request(s, "GET", "/api/claude-accounts", s.origin, "", true)
	var panel claudePanel
	if err := json.Unmarshal(w.Body.Bytes(), &panel); err != nil || w.Code != 200 || panel.Accounts == nil || len(panel.Accounts) != 0 || strings.Contains(w.Body.String(), "example.com") {
		t.Fatalf("account list while removed: %d %s", w.Code, w.Body)
	}
	for _, change := range []string{`{"action":"update","id":"` + first + `","enabled":false}`, `{"action":"delete","id":"` + first + `"}`, `{"action":"join"}`} {
		w = request(s, "POST", "/api/claude-accounts", s.origin, change, true)
		if w.Code != 409 || !strings.Contains(w.Body.String(), claudeAccountsRemovedMessage) {
			t.Fatalf("%s while removed: %d %s", change, w.Code, w.Body)
		}
	}
	// Saving something else in the registry keeps every account.
	if err := s.saveClaudeAccounts(parked); err != nil {
		t.Fatal(err)
	}
	if now, err := os.ReadFile(path); err != nil || string(now) != string(saved) {
		t.Fatalf("the registry changed while its accounts were parked:\n%s\n---\n%s", saved, now)
	}

	if w := request(s, "POST", "/api/claude-components/claude-accounts/install", s.origin, "{}", true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	restored, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if options := switchCandidates(restored, record); len(options) != 1 || options[0].ID != second {
		t.Fatalf("accounts did not come back as they were: %+v", options)
	}
	w = request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"update","id":"`+first+`","label":"回来了"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "回来了") {
		t.Fatalf("accounts cannot be managed after installing again: %d %s", w.Code, w.Body)
	}
}
