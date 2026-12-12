package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// roleAnswers makes the fixture's server answer the extensions' role calls
// from a function, and records each call.
type roleCallRecord struct {
	tool, account string
	extra         map[string]any
}

func answerRoleCalls(s *Server, answer func(tool, account string, extra map[string]any) (any, error)) *[]roleCallRecord {
	calls := &[]roleCallRecord{}
	s.appAccounts.roleCall = func(_ context.Context, _ pluginApp, tool, account string, extra map[string]any, out any) error {
		*calls = append(*calls, roleCallRecord{tool, account, extra})
		value, err := answer(tool, account, extra)
		if err != nil {
			return err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}
	return calls
}

func TestAgentTokenDaysAreCheckedAndMerged(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	checked, dropped := checkAgentTokenDays([]tokenUsageDay{
		{Date: "2026-12-10", Model: "gpt-5", Input: 10, Output: 2, Requests: 1},
		{Date: "2026-12-10", Model: "gpt-5", Input: 5, Output: 1, Read: 7, Requests: 2},
		{Date: "2026-12-09", Model: "bad model name", Input: 1},
		{Date: "2026-12-12", Model: "gpt-5", Input: 3},  // tomorrow: the environment's clock may be ahead
		{Date: "2026-12-13", Model: "gpt-5", Input: 3},  // later than that is not a reading
		{Date: "12/10/2026", Model: "gpt-5", Input: 3},  // not a date
		{Date: "2026-12-10", Model: "gpt-5", Input: -1}, // not a count
		{Date: "2026-11-30", Model: "gpt-5", Input: 9},  // before the statistics were cleared
	}, "acct", float64(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).Unix()), now)
	if dropped != 3 || len(checked) != 3 {
		t.Fatalf("checked: %d dropped, %+v", dropped, checked)
	}
	if d := checked[0]; d.Date != "2026-12-09" || d.Model != "unknown" || d.Source != "acct" || d.Client != "" {
		t.Fatalf("first: %+v", d)
	}
	if d := checked[1]; d.Date != "2026-12-10" || d.Input != 15 || d.Output != 3 || d.Read != 7 || d.Requests != 3 {
		t.Fatalf("summed: %+v", d)
	}

	saved := []tokenUsageDay{
		{Date: "2026-12-01", Model: "gpt-5", Source: "acct", Input: 100}, // its log is gone: kept
		{Date: "2026-12-10", Model: "gpt-5", Source: "acct", Input: 1},   // read again: replaced
		{Date: "2026-12-10", Model: "gpt-5", Source: "other", Input: 50}, // another account: untouched
	}
	merged := mergeAgentTokenDays(saved, checked, "acct")
	sum := map[string]int64{}
	for _, d := range merged {
		sum[d.Source+" "+d.Date] += d.Input
	}
	if len(merged) != 5 || sum["acct 2026-12-01"] != 100 || sum["acct 2026-12-10"] != 15 || sum["other 2026-12-10"] != 50 {
		t.Fatalf("merged: %+v", merged)
	}
	if again := mergeAgentTokenDays(merged, nil, "acct"); len(again) != len(merged) {
		t.Fatalf("an empty answer changed the saved days: %+v", again)
	}
}

func TestAgentTokenUsageCollectsEveryAccount(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	excli, _ := s.pluginApp("excli")
	excli.app.Extensions = []string{accounts.ExtensionTokenStats}
	one, two := strings.Repeat("1", 24), strings.Repeat("2", 24)
	if err := s.changeAppAccounts("excli", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{{ID: one, Number: 1, Label: "Work", Status: "ready", Enabled: true}, {ID: two, Number: 2, Status: "ready", Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	calls := answerRoleCalls(s, func(tool, account string, extra map[string]any) (any, error) {
		switch account {
		case "": // the default window's sign-in, in the short spelling
			return map[string]any{"days": []map[string]any{{"day": today, "model": "m-1", "input": 4, "output": 1}}}, nil
		case one:
			return map[string]any{"days": []map[string]any{{"date": today, "model": "m-1", "input_tokens": 10, "output_tokens": 2,
				"cache_read_input_tokens": 3, "cache_creation_input_tokens": 1, "requests": 5}}}, nil
		}
		return nil, errors.New("cannot read")
	})
	state := tokenUsageState{Enabled: true, Snapshot: tokenUsageSnapshot{Version: 1, Days: []tokenUsageDay{{Date: "2026-01-01", Model: "m-0", Source: two, Input: 77}}}}
	if err := s.collectAgentTokenUsage(context.Background(), excli, &state, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 3 || (*calls)[0].tool != accounts.ToolTokenStats || (*calls)[0].account != "" || (*calls)[1].account != one {
		t.Fatalf("calls: %+v", *calls)
	}
	by := map[string]tokenUsageDay{}
	for _, d := range state.Snapshot.Days {
		by[d.Source] = d
	}
	if len(state.Snapshot.Days) != 3 || by[appDefaultID].Input != 4 || by[appDefaultID].Output != 1 ||
		by[one].Input != 10 || by[one].Read != 3 || by[one].Write != 1 || by[one].Requests != 5 || by[two].Input != 77 {
		t.Fatalf("days: %+v", state.Snapshot.Days)
	}
	if state.Snapshot.Version != 1 || state.Snapshot.UpdatedAt == 0 || state.Snapshot.Today != today {
		t.Fatalf("snapshot: %+v", state.Snapshot)
	}
	view, _ := json.Marshal(s.agentTokenUsageView(excli, state))
	var shown struct {
		Available bool              `json:"available"`
		Sources   map[string]string `json:"sources"`
	}
	if err := json.Unmarshal(view, &shown); err != nil || !shown.Available || shown.Sources[appDefaultID] != "Example CLI" || shown.Sources[one] != "#1 Work" {
		t.Fatalf("view: %s %v", view, err)
	}

	// When no account can be read the saved counts stay as they are.
	answerRoleCalls(s, func(string, string, map[string]any) (any, error) { return nil, errors.New("down") })
	before := len(state.Snapshot.Days)
	if err := s.collectAgentTokenUsage(context.Background(), excli, &state, time.Now()); err == nil || len(state.Snapshot.Days) != before {
		t.Fatalf("a failed refresh: %v %+v", err, state.Snapshot.Days)
	}
}

func TestAgentTokenUsageRoutes(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	// The fixture's applications do not declare the extension.
	if w := request(s, "GET", "/api/agents/excli/token-usage", "", "", true); w.Code != http.StatusNotFound {
		t.Fatalf("GET without the extension: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/agents/excli/token-usage", s.origin, `{"action":"refresh"}`, true); w.Code != http.StatusNotFound {
		t.Fatalf("POST without the extension: %d %s", w.Code, w.Body)
	}
	// Claude answers on the same route with its own statistics.
	w := request(s, "GET", "/api/agents/claude/token-usage", "", "", true)
	var state struct {
		Enabled bool `json:"enabled"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || !state.Enabled {
		t.Fatalf("claude: %d %s", w.Code, w.Body)
	}
	if excli := listedAgents(t, s)["excli"]; has(excli, agentCapTokenStats) || has(excli, agentCapHandoff) {
		t.Fatalf("capabilities without the extensions: %+v", excli)
	}
}

func TestAgentHandoffMovesTheConversation(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	excli, _ := s.pluginApp("excli")
	one, two := strings.Repeat("1", 24), strings.Repeat("2", 24)
	if err := s.changeAppAccounts("excli", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{{ID: one, Number: 1, Status: "ready", Enabled: true}, {ID: two, Number: 2, Status: "login_required", Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	from, to := appAccountRecord{ID: one}, appAccountRecord{ID: two, Enabled: true, Status: "ready"}

	// Without the extension nothing is asked of the plugin.
	calls := answerRoleCalls(s, func(string, string, map[string]any) (any, error) { return map[string]any{}, nil })
	if _, err := s.handoffConversation(context.Background(), excli, from, to, "/e/Project/demo"); err == nil || len(*calls) != 0 {
		t.Fatalf("without the extension: %v %+v", err, *calls)
	}

	excli.app.Extensions = []string{accounts.ExtensionHandoff}
	calls = answerRoleCalls(s, func(tool, account string, extra map[string]any) (any, error) {
		if tool == accounts.ToolHandoffPrepare {
			return map[string]any{"conversation": "conv-42", "title": "Fix the tests"}, nil
		}
		return map[string]any{"resume": []string{"resume", "conv-42"}}, nil
	})
	moved, err := s.handoffConversation(context.Background(), excli, from, to, "/e/Project/demo")
	if err != nil || moved.Conversation != "conv-42" || moved.Title != "Fix the tests" || strings.Join(moved.Resume, " ") != "resume conv-42" {
		t.Fatalf("moved: %+v %v", moved, err)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls: %+v", *calls)
	}
	prepare, apply := (*calls)[0], (*calls)[1]
	if prepare.tool != accounts.ToolHandoffPrepare || prepare.account != one || prepare.extra["workspace"] != "/e/Project/demo" {
		t.Fatalf("prepare: %+v", prepare)
	}
	source, _ := apply.extra["source"].(map[string]any)
	if apply.tool != accounts.ToolHandoffApply || apply.account != two || apply.extra["conversation"] != "conv-42" ||
		source["id"] != one || source["default"] != false || !strings.HasSuffix(source["home"].(string), "/apps/excli/accounts/"+one+"/home") {
		t.Fatalf("apply: %+v", apply)
	}

	// The same account, nothing to move, and answers that cannot be used.
	if _, err := s.handoffConversation(context.Background(), excli, from, from, ""); err == nil {
		t.Fatal("a handoff to the same account was accepted")
	}
	answerRoleCalls(s, func(string, string, map[string]any) (any, error) { return map[string]any{"conversation": ""}, nil })
	if _, err := s.handoffConversation(context.Background(), excli, from, to, ""); err == nil {
		t.Fatal("a handoff with no conversation was accepted")
	}
	answerRoleCalls(s, func(tool, _ string, _ map[string]any) (any, error) {
		if tool == accounts.ToolHandoffPrepare {
			return map[string]any{"conversation": "c"}, nil
		}
		return map[string]any{"resume": []string{"ok", "two\nlines"}}, nil
	})
	if _, err := s.handoffConversation(context.Background(), excli, from, to, ""); err == nil {
		t.Fatal("resume arguments with a line break were accepted")
	}

	// The request's accounts: the target must be listed, enabled and
	// signed in; the source may be the default window's sign-in.
	if _, _, err := s.handoffAccounts(excli, one, two); err == nil {
		t.Fatal("a target that needs to sign in was accepted")
	}
	if _, _, err := s.handoffAccounts(excli, two, ""); err == nil {
		t.Fatal("a handoff without a target was accepted")
	}
	if from, to, err := s.handoffAccounts(excli, appDefaultID, one); err != nil || !from.isDefault() || to.ID != one {
		t.Fatalf("from the default window: %+v %+v %v", from, to, err)
	}
	if _, _, err := s.handoffAccounts(excli, strings.Repeat("9", 24), one); err == nil {
		t.Fatal("an unknown source was accepted")
	}

	// The accounts route refuses the action for an application whose plugin
	// does not declare the extension.
	f.post(t, `{"app":"excli","action":"handoff","id":"`+two+`","target":"`+one+`"}`, http.StatusBadRequest)
}

func TestAgentHandoffSelectedConversation(t *testing.T) {
	t.Setenv("ADAPTER_SELECTED_CONVERSATION", "1")
	f := newAppAccountsFixture(t, false)
	s := f.s
	p, _ := s.pluginApp("excli")
	if has(s.agentInfoOf(p), agentCapHandoffByID) {
		t.Fatal("handoff advertised without the extension")
	}
	p.app.Extensions = []string{accounts.ExtensionHandoff}
	if !has(s.agentInfoOf(p), agentCapHandoffByID) {
		t.Fatal("the running adapter's optional conversation argument was not detected")
	}
	from, to := defaultAppRecord(), appAccountRecord{ID: strings.Repeat("1", 24), Enabled: true, Status: "ready"}
	for _, tc := range []struct {
		name, prepared string
		resume         []string
		apply, success bool
	}{
		{"selected", "selected", []string{"resume", "selected"}, true, true},
		{"other record", "latest", []string{"resume", "latest"}, false, false},
		{"missing", "", nil, false, false},
		{"no arguments", "selected", nil, true, false},
		{"latest only", "selected", []string{"resume", "--last"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := answerRoleCalls(s, func(tool, account string, extra map[string]any) (any, error) {
				if extra["conversation"] != "selected" || extra["workspace"] != "/project" {
					t.Fatalf("selection lost: %+v", extra)
				}
				if tool == accounts.ToolHandoffPrepare && account == "" {
					return map[string]any{"conversation": tc.prepared}, nil
				}
				if tool != accounts.ToolHandoffApply || account != to.ID {
					t.Fatalf("unexpected call: %s %s", tool, account)
				}
				return map[string]any{"resume": tc.resume}, nil
			})
			moved, err := s.moveConversation(context.Background(), p, from, to, "/project", "selected")
			if (err == nil) != tc.success || (len(*calls) == 2) != tc.apply || (tc.success && moved.Conversation != "selected") {
				t.Fatalf("moved: %+v, err: %v, calls: %+v", moved, err, *calls)
			}
		})
	}
	p.app.CLI = nil
	if handoffByIDSupported(p) {
		t.Fatal("adapter without a terminal advertised selected handoff")
	}
}

func TestAgentHandoffOldAdapterCannotMoveSelectedConversation(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	p, _ := s.pluginApp("excli")
	p.app.Extensions = []string{accounts.ExtensionHandoff}
	if !has(s.agentInfoOf(p), agentCapHandoff) || has(s.agentInfoOf(p), agentCapHandoffByID) {
		t.Fatal("legacy adapter advertised handoff by ID")
	}
	calls := answerRoleCalls(s, func(string, string, map[string]any) (any, error) { return nil, nil })
	if _, err := s.moveConversation(context.Background(), p, defaultAppRecord(), appAccountRecord{ID: "two"}, "/project", "selected"); err == nil || len(*calls) != 0 {
		t.Fatalf("legacy adapter received a selected conversation: %v %+v", err, *calls)
	}
	f.post(t, `{"app":"excli","action":"handoff_by_id","id":"default","target":"two","source":"desktop","workspace":"/project","conversation":"selected"}`, http.StatusBadRequest)
}
