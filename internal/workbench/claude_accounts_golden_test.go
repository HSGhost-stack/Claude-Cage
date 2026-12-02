package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// The golden baseline for item 7 (the generic account framework). It was
// recorded on the Claude account code as it stood before the framework, with
// synthetic data shaped exactly like a real profile: legacy records without a
// number or command name, a default-source account, a profile ID that differs
// from the account ID, Desktop bindings, redirects and labels, a dismissed
// default identity, a pending login, handoff groups, a proxy node, a pinned
// CLI account and a session record whose selection keys are capitalised.
//
// Every later change must reproduce the same outputs and leave the same bytes
// on disk. Regenerate only on purpose: CAGE_UPDATE_CLAUDE_GOLDEN=1.

const claudeGoldenPath = "testdata/claude-accounts-golden.json"

// Timestamps are fixed far from now so that freshness decisions do not depend
// on the day the test runs: every reading is stale, every reset is in 2100.
const claudeGoldenRegistry = `{
  "default_desktop_removed": false,
  "pending_desktop": "",
  "desktop_redirects": {"cccccccccccccccccccccccc": "dddddddddddddddddddddddd"},
  "desktop_labels": {"dddddddddddddddddddddddd": "设计"},
  "dismissed_defaults": ["9999999999999999999999999999999999999999999999999999999999999999"],
  "last_number": 7,
  "accounts": [
    {"number": 1, "id": "111111111111111111111111", "name": "sarah", "label": "工作", "source": "managed",
     "enabled": true, "status": "ready", "email": "sarah@example.test", "organization": "org-1", "plan": "max",
     "handoff_group": "team", "checked_at": 1700000000, "usage_status": "reported", "usage_checked_at": 1700000000,
     "quota": {"five_hour": {"used_percentage": 30, "resets_at": 4102444800, "observed_at": 1700000000},
               "seven_day": {"used_percentage": 55.5, "resets_at": 4102444800, "observed_at": 1700000000},
               "observed_at": 1700000000}},
    {"number": 0, "id": "222222222222222222222222", "name": "", "label": "备用", "source": "managed",
     "profile_id": "2222222222222222222222ff", "enabled": true, "status": "ready", "email": "bob@example.test",
     "organization": "org-1", "plan": "pro", "handoff_group": "team",
     "quota": {"seven_day": {"used_percentage": 100, "resets_at": 4102444800, "observed_at": 1700000000},
               "observed_at": 1700000000}},
    {"number": 3, "id": "333333333333333333333333", "name": "home", "label": "家里", "source": "default",
     "enabled": false, "status": "ready", "email": "default@example.test", "organization": "",
     "desktop_instance_id": "default", "desktop_status": "ready"},
    {"number": 0, "id": "444444444444444444444444", "name": "", "label": "", "source": "managed",
     "enabled": true, "status": "signed_out", "email": "dana.lee@example.test", "organization": "org-2",
     "code_unlinked": true, "proxy_node_id": "555555555555555555555555",
     "desktop_instance_id": "dddddddddddddddddddddddd", "desktop_status": "ready", "handoff_group": "team"},
    {"number": 6, "id": "666666666666666666666666", "name": "eve", "label": "测试号", "source": "managed",
     "enabled": true, "status": "ready", "email": "eve@example.test", "organization": "org-1",
     "handoff_group": "other", "desktop_dedicated_network": true}
  ],
  "pending_login": "777777777777777777777777",
  "scheduling": {"mode": "sequential", "switch_policy": "allow"}
}
`

const claudeGoldenSessionID = "0f8fad5b-d9cb-469f-a165-70867728950e"

// The selection keys are capitalised on disk: claudeSelection has no tags.
const claudeGoldenSession = `{
  "id": "0f8fad5b-d9cb-469f-a165-70867728950e",
  "cli_id": "6ba7b810-9dad-41d1-80b4-00c04fd430c8",
  "workspace": "/e/Project/demo",
  "turns": [],
  "launcher": "claude",
  "account": {"ID": "111111111111111111111111", "GuestID": "111111111111111111111111",
              "Subject": "SUBJECT_A"},
  "resume": true,
  "executions": [{"cli_id": "6ba7b811-9dad-41d1-80b4-00c04fd430c8",
                  "account": {"ID": "666666666666666666666666", "GuestID": "666666666666666666666666", "Subject": "SUBJECT_E"},
                  "config": "/home/user/.local/share/cage/claude-accounts/666666666666666666666666/config"}]
}
`

func writeClaudeGoldenFixture(t *testing.T, profile string) {
	t.Helper()
	session := strings.NewReplacer(
		"SUBJECT_A", claudeIdentityHash("sarah@example.test", "org-1"),
		"SUBJECT_E", claudeIdentityHash("eve@example.test", "org-1"),
	).Replace(claudeGoldenSession)
	files := map[string]string{
		"claude-accounts.json":                                   claudeGoldenRegistry,
		"host-cli-account.json":                                  `{"id":"666666666666666666666666"}` + "\n",
		"mobile-cli-sessions/" + claudeGoldenSessionID + ".json": session,
	}
	// Private the way writePrivate leaves them, so that readers checking the
	// records (CheckPrivateFile) accept them on Windows too, where the mode
	// bits are no protection; the bytes are written as they are.
	for name, data := range files {
		path := filepath.Join(profile, name)
		if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := host.ProtectFile(path); err != nil {
			t.Fatal(err)
		}
	}
}

func claudeGoldenDigests(t *testing.T, profile string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range []string{"claude-accounts.json", "host-cli-account.json", "mobile-cli-sessions/" + claudeGoldenSessionID + ".json"} {
		data, err := os.ReadFile(filepath.Join(profile, name))
		if err != nil {
			out[name] = "missing"
			continue
		}
		sum := sha256.Sum256(data)
		out[name] = hex.EncodeToString(sum[:])
	}
	return out
}

func goldenError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Records everything the framework must not change. Values are kept as raw
// JSON so a mismatch shows the exact field.
func recordClaudeGolden(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	s := testServer(t)
	writeClaudeGoldenFixture(t, s.profile)
	before := claudeGoldenDigests(t, s.profile)
	out := map[string]any{}

	list, err := s.loadClaudeAccounts()
	out["load"] = map[string]any{"list": list, "error": goldenError(err)}

	w := request(s, "GET", "/api/claude-accounts", "", "", true)
	out["panel"] = map[string]any{"code": w.Code, "body": json.RawMessage(bytes.TrimSpace(w.Body.Bytes()))}
	w = request(s, "GET", "/api/desktop-instances", "", "", true)
	out["desktop_instances"] = map[string]any{"code": w.Code, "body": json.RawMessage(bytes.TrimSpace(w.Body.Bytes()))}
	out["after_reads"] = claudeGoldenDigests(t, s.profile)
	out["reads_kept_bytes"] = mapsEqual(before, claudeGoldenDigests(t, s.profile))

	resolved := map[string]any{}
	for _, selector := range []string{"sarah", "SARAH", "#2", "02", "7", "bob@example.test", "备用", "家里", "111111111111111111111111", "eve", "dana-lee", "dana.lee", "missing", ""} {
		id, err := resolveCLIAccount(list, selector)
		resolved[selector] = map[string]string{"id": id, "error": goldenError(err)}
	}
	out["resolve"] = resolved
	named := map[string]any{}
	for _, name := range []string{"sarah", "home", "eve", "account-2", "account-7", "dana-lee", "dana.lee", "备用"} {
		selection, err := namedCLIAccount(list, name, "")
		named[name] = map[string]any{"selection": selection, "error": goldenError(err)}
	}
	out["named"] = named
	explicit := map[string]any{}
	headroom := map[string]any{}
	now := time.Unix(1800000000, 0)
	for _, a := range list.Accounts {
		selection, err := list.explicitCodeAccount(a.ID)
		explicit[a.ID] = map[string]any{"selection": selection, "error": goldenError(err)}
		room, ok := a.headroom(now)
		headroom[a.ID] = map[string]any{"room": room, "available": ok}
	}
	out["explicit"] = explicit
	out["headroom"] = headroom

	picks := map[string]string{}
	for name, c := range map[string]struct {
		active          map[string]int
		logins          map[string]bool
		last, preferred string
	}{
		"empty":       {},
		"busy-first":  {active: map[string]int{"111111111111111111111111": 2}},
		"after-first": {last: "111111111111111111111111"},
		"affinity":    {preferred: "666666666666666666666666"},
		"logging-in":  {logins: map[string]bool{"111111111111111111111111": true}},
	} {
		for _, mode := range []string{"sequential", "balanced"} {
			candidate := list
			candidate.Accounts = append([]claudeAccount(nil), list.Accounts...)
			candidate.Scheduling.Mode = mode
			picks[name+"/"+mode] = pickClaudeAccount(candidate, c.active, c.logins, c.last, c.preferred, now)
		}
	}
	out["pick"] = picks

	s.mobileCLI.mu.Lock()
	record, err := s.mobileCLI.record(s.profile, claudeGoldenSessionID)
	s.mobileCLI.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	team := list
	team.Accounts = append([]claudeAccount(nil), list.Accounts...)
	team.Accounts[4].HandoffGroup = "team"
	out["session"] = map[string]any{"account": record.Account, "executions": record.Executions,
		"candidates": switchCandidates(list, record), "candidates_with_eve_in_team": switchCandidates(team, record)}

	// The next ordinary save writes assigned numbers and command names back.
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(s.profile, "claude-accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	out["saved"] = json.RawMessage(saved)

	result := map[string]json.RawMessage{}
	for key, value := range out {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		result[key] = data
	}
	return result
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The terminal listing is part of the contract (`cage account list`).
func recordClaudeGoldenCLI(t *testing.T) json.RawMessage {
	t.Helper()
	s := agentTestController(t)
	writeClaudeGoldenFixture(t, s.profile)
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
	code, err := HostCLI(ctx, s.configPath, "account", []string{"list"}, null, out, null)
	data, readErr := os.ReadFile(out.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	result, _ := json.Marshal(map[string]any{"code": code, "error": goldenError(err), "output": string(data)})
	return result
}

func TestClaudeAccountsGoldenBaseline(t *testing.T) {
	got := recordClaudeGolden(t)
	got["cli_list"] = recordClaudeGoldenCLI(t)
	if os.Getenv("CAGE_UPDATE_CLAUDE_GOLDEN") == "1" {
		data, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(claudeGoldenPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(claudeGoldenPath, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(claudeGoldenPath)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]json.RawMessage
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	for key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("%s: no longer recorded", key)
		}
	}
	for key, value := range got {
		var a, b any
		if err := json.Unmarshal(value, &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(want[key], &b); err != nil {
			t.Errorf("%s: missing from the golden file", key)
			continue
		}
		left, _ := json.Marshal(a)
		right, _ := json.Marshal(b)
		if !bytes.Equal(left, right) {
			t.Errorf("%s changed:\n got: %s\nwant: %s", key, left, right)
		}
	}
}
