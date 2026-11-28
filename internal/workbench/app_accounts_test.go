package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const registryWithUnknownFields = `{
  "accounts": [
    {"number": 1, "id": "111111111111111111111111", "name": "sarah", "label": "工作", "source": "managed",
     "enabled": true, "status": "ready", "email": "sarah@example.test", "organization": "org-1",
     "future_note": {"kept": ["exactly", 1, true]}, "Email": "sarah@example.test"},
    {"number": 2, "id": "222222222222222222222222", "name": "bob", "label": "备用", "source": "managed",
     "enabled": true, "status": "ready", "email": "bob@example.test", "organization": "org-1",
     "future_flag": 7}
  ],
  "scheduling": {"mode": "balanced", "switch_policy": "ask"},
  "future_top": "from a newer Cage",
  "last_number": 2
}`

func readRegistryMembers(t *testing.T, profile string) (map[string]json.RawMessage, []map[string]json.RawMessage) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(profile, "claude-accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	var accounts []map[string]json.RawMessage
	if err := json.Unmarshal(top["accounts"], &accounts); err != nil {
		t.Fatal(err)
	}
	return top, accounts
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Unknown registry members survive every save untouched and are reported;
// known members change as before.
func TestClaudeRegistryKeepsUnknownFields(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(s.profile, "claude-accounts.json")
	if err := os.WriteFile(path, []byte(registryWithUnknownFields), 0o600); err != nil {
		t.Fatal(err)
	}
	w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"update","id":"111111111111111111111111","label":"新备注"}`, true)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"unknown_fields":["future_top","#1 future_note","#2 future_flag"]`) {
		t.Fatalf("unknown fields not reported: %s", w.Body)
	}
	top, accounts := readRegistryMembers(t, s.profile)
	if compactJSON(t, top["future_top"]) != `"from a newer Cage"` || compactJSON(t, accounts[0]["future_note"]) != `{"kept":["exactly",1,true]}` || compactJSON(t, accounts[1]["future_flag"]) != `7` {
		t.Fatalf("unknown members changed: %s %s %s", top["future_top"], accounts[0]["future_note"], accounts[1]["future_flag"])
	}
	if compactJSON(t, accounts[0]["label"]) != `"新备注"` {
		t.Fatal("known member not updated", string(accounts[0]["label"]))
	}
	// A differently cased known name is decoded by encoding/json, so it is
	// not unknown: it is rewritten as the canonical member.
	if _, ok := accounts[0]["Email"]; ok {
		t.Fatal("a case variant of a known member was treated as unknown")
	}
	// A second save keeps them again, and the CLI listing warns.
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if top, _ = readRegistryMembers(t, s.profile); compactJSON(t, top["future_top"]) != `"from a newer Cage"` {
		t.Fatal("lost on the second save")
	}
	// Deleting an account takes its own unknown members with it only.
	list.Accounts = list.Accounts[:1]
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	top, accounts = readRegistryMembers(t, s.profile)
	if len(accounts) != 1 || accounts[0]["future_note"] == nil || top["future_top"] == nil || strings.Contains(string(mustRead(t, path)), "future_flag") {
		t.Fatalf("delete: %v %v", top, accounts)
	}
	// The file stays readable by a Cage that knows nothing of the extras.
	var older claudeAccountList
	if err := json.Unmarshal(mustRead(t, path), &older); err != nil || len(older.Accounts) != 1 || older.Accounts[0].Label != "新备注" {
		t.Fatalf("older reader: %+v %v", older, err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Without unknown members the registry is written exactly as before.
func TestClaudeRegistryWithoutUnknownFieldsSavesTheSameBytes(t *testing.T) {
	s := testServer(t)
	writeClaudeGoldenFixture(t, s.profile)
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if fields := list.unknownFields(); len(fields) != 0 {
		t.Fatal(fields)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	reference := filepath.Join(t.TempDir(), "reference.json")
	prepared := list
	if err := prepared.prepareCLIAccounts(); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(reference, prepared); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustRead(t, reference), mustRead(t, filepath.Join(s.profile, "claude-accounts.json"))) {
		t.Fatal("a registry without unknown members is no longer saved byte for byte as before")
	}
}

func TestAppAccountsListsClaudeThroughTheFacadeWithoutWriting(t *testing.T) {
	s := testServer(t)
	writeClaudeGoldenFixture(t, s.profile)
	before := claudeGoldenDigests(t, s.profile)
	w := request(s, "GET", "/api/app-accounts", "", "", true)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	var reply struct {
		Apps []struct {
			App        string            `json:"app"`
			Builtin    bool              `json:"builtin"`
			Panel      string            `json:"panel"`
			Egress     bool              `json:"egress"`
			Extensions []string          `json:"extensions"`
			Scheduling map[string]string `json:"scheduling"`
			Accounts   []appAccountView  `json:"accounts"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Apps) != 1 {
		t.Fatal(err, w.Body)
	}
	claude := reply.Apps[0]
	if claude.App != "claude" || !claude.Builtin || claude.Panel != "claude-accounts" || !claude.Egress || len(claude.Extensions) != 2 ||
		claude.Scheduling["mode"] != "sequential" || claude.Scheduling["switch_policy"] != "allow" || len(claude.Accounts) != 5 {
		t.Fatalf("%+v", claude)
	}
	first, legacy, unlinked := claude.Accounts[0], claude.Accounts[1], claude.Accounts[3]
	if first.Name != "sarah" || first.Number != 1 || first.HandoffGroup != "team" || len(first.Windows) != 2 ||
		first.Windows[0].Key != "five_hour" || first.Windows[0].Remaining != 70 || first.Windows[1].Remaining != 44.5 {
		t.Fatalf("first: %+v", first)
	}
	// Numbers and names for legacy records are computed as the CLI shows
	// them, without being written.
	if legacy.Number != 8 || legacy.Name != "备用" || legacy.Windows[0].Key != "seven_day" || legacy.Windows[0].Remaining != 0 {
		t.Fatalf("legacy: %+v", legacy)
	}
	if unlinked.Status != "signed_out" || unlinked.Name != "dana.lee" || len(unlinked.Windows) != 0 {
		t.Fatalf("unlinked: %+v", unlinked)
	}
	if after := claudeGoldenDigests(t, s.profile); !mapsEqual(before, after) {
		t.Fatalf("listing wrote to the Claude files: %v -> %v", before, after)
	}
	s.account.lock()
	if w := request(s, "GET", "/api/app-accounts", "", "", true); w.Code != http.StatusLocked {
		t.Fatal("locked Cage exposed account data", w.Code)
	}
}

func TestAppAccountsReportsAnUnreadableAppWithoutFailing(t *testing.T) {
	s := testServer(t)
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/api/app-accounts", "", "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error":"Claude 账号文件无法读取`) || !strings.Contains(w.Body.String(), `"accounts":[]`) {
		t.Fatal(w.Code, w.Body)
	}
	if string(mustRead(t, filepath.Join(s.profile, "claude-accounts.json"))) != "{broken" {
		t.Fatal("an unreadable registry was rewritten")
	}
}

func TestCLIAccountListWarnsAboutUnknownFields(t *testing.T) {
	s := agentTestController(t)
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte(registryWithUnknownFields), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if code, err := HostCLI(ctx, s.configPath, "account", []string{"list"}, null, out, null); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if got := string(mustRead(t, out.Name())); !strings.Contains(got, "（future_top、#1 future_note、#2 future_flag），已原样保留，未作修改。") || !strings.Contains(got, "sarah") {
		t.Fatal(got)
	}
	if string(mustRead(t, filepath.Join(s.profile, "claude-accounts.json"))) != registryWithUnknownFields {
		t.Fatal("listing rewrote the registry")
	}
}
