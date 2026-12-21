package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgentPreferencesAndFreshTerminal(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	p, ok := f.s.agentApp("excli")
	if !ok {
		t.Fatal("missing fixture")
	}
	var settings Preferences
	const raw = `{"claude_terminal_command":"base","reuse_claude_login":true,"agent_preferences":{"excli":{"command":"excli --model 'two words'"},"example":{"reuse_login":true}}}`
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		t.Fatal(err)
	}
	saved, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var restored Preferences
	if err := json.Unmarshal(saved, &restored); err != nil || restored != settings {
		t.Fatal("preference roundtrip", err)
	}
	f.s.preferences = restored
	got, err := f.s.agentForLaunch(p, agentLaunch{})
	if err != nil || !slices.Equal(got.app.CLI.Command, []string{"excli", "--model", "two words"}) {
		t.Fatal("bad launch", got.app.CLI, err)
	}
	for _, launch := range []agentLaunch{{resume: true}, {args: []string{"resume", "one"}}, {command: []string{"login"}}} {
		got, err = f.s.agentForLaunch(p, launch)
		if err != nil || !slices.Equal(got.app.CLI.Command, []string{"excli", "--color"}) {
			t.Fatal("authentication or resume command changed")
		}
	}
	for _, invalid := range []string{`{"bad/agent":{}}`, `{"agent":{"command":"foo\nbar"}}`, `{"agent":{"command":"../../bad"}}`, `{"agent":{"command":"foo '"}}`, `{"claude":{"command":"bad\nline"}}`} {
		var prefs agentPreferences
		if json.Unmarshal([]byte(invalid), &prefs) == nil {
			t.Fatal("invalid preferences accepted", invalid)
		}
	}
}

func TestAgentPrivateLoginDeclaration(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	file := filepath.Join(f.s.hostPluginDir(), "example-accounts", agentLoginFile)
	if has(listedAgents(t, f.s)["excli"], agentCapPrivateLogin) {
		t.Fatal("undeclared capability")
	}
	const endpoint = "https://test.example.org/authorize"
	declare := func(value string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	declare(`{"excli":["` + endpoint + `"],"foreign":["https://other.example.org/login"]}`)
	info := listedAgents(t, f.s)["excli"]
	if info.Terminal.Command != "excli --color" || !has(info, agentCapPrivateLogin) || !slices.Equal(info.LoginURLs, []string{endpoint}) {
		t.Fatalf("wrong capabilities %+v", info)
	}
	rules := f.s.agentLoginRules("")
	if len(rules) != 1 || !rules[endpoint] {
		t.Fatalf("wrong rules %+v", rules)
	}
	rules = f.s.agentLoginRules(`{"excli":{"reuse_login":true}}`)
	if len(rules) != 1 || rules[endpoint] {
		t.Fatal("reuse ignored")
	}
	declare(`{"excli":["` + endpoint + `"],"example":["` + endpoint + `"]}`)
	if !f.s.agentLoginRules(`{"excli":{"reuse_login":true}}`)[endpoint] {
		t.Fatal("shared provider lost isolation")
	}
	for _, bad := range []string{"http://example.org/auth", "https://*.example.org/auth", "https://example.org/../auth", endpoint + "?state=bad", "https://test.example.org@other.org/auth"} {
		declare(`{"excli":["` + bad + `"]}`)
		if len(f.s.agentLoginRules("")) != 0 {
			t.Fatal("bad endpoint accepted", bad)
		}
	}
}

func TestAgentTerminalLoginLink(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	const address = "https://test.example.org/authorize?state=synthetic"
	if err := os.WriteFile(filepath.Join(s.hostPluginDir(), "example-accounts", agentLoginFile), []byte(`{"excli":["https://test.example.org/authorize"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s.ready = true
	s.preferences.ReuseClaudeLogin = true
	terminal := newTerminalSession(nil)
	terminal.id, terminal.agent, terminal.agentAccountID = "1234567890abcdef", "excli", "default"
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	done := make(chan struct{})
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login-finish" {
			close(done)
			return
		}
		var in struct {
			URL     string
			Private bool
			Account string
		}
		if r.URL.Path != "/login-open" || json.NewDecoder(r.Body).Decode(&in) != nil || in.URL != address || !in.Private || in.Account != agentBrowserInstance("example-accounts", "excli", appDefaultID) {
			t.Error("wrong login request")
		}
		_, _ = w.Write([]byte(`{"id":"tab"}`))
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	for _, url := range []string{"https://other.example.org/authorize?x=1", "https://claude.ai/oauth/authorize?x=1", "https://test.example.org/authorize", address} {
		w := request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin, `{"url":"`+url+`"}`, true)
		if (url == address && (w.Code != 200 || !strings.Contains(w.Body.String(), `"incognito":true`))) || (url != address && w.Code != 400) {
			t.Fatalf("%s: %d %s", url, w.Code, w.Body.String())
		}
	}
	close(terminal.done)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("missing cleanup")
	}
}

func TestAgentRegistryConversationCapabilities(t *testing.T) {
	s := testServer(t)
	const data = `{"name":"history","version":"1","description":"A reader","permissions":[],"engines":{"cage":">=0.2.13"},"kind":"guest","roles":["conversations"],"contributes":{"mcpServers":[{"id":"adapter","command":["python3","server.py"]}],"conversations":[{"app":"codex","sources":[{"id":"desktop","kind":"desktop"}]},{"app":"reader","sources":[{"id":"cli","kind":"cli"}]}]}}`
	dir := filepath.Join(s.hostPluginDir(), "history")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	registry := listedAgents(t, s)
	if !has(registry["reader"], agentCapSessions) || has(registry["reader"], agentCapTerminal) ||
		!has(registry["codex"], agentCapSessions) || !has(registry["codex"], agentCapTerminal) {
		t.Fatalf("unexpected registry: %+v", registry)
	}
}

func TestAgentPreferencesSettingsRoundTrip(t *testing.T) {
	s := testServer(t)
	const legacy = "env MODE=dev /home/user/bin/old-wrapper"
	const plugins = agentPreferences(`{"reader":{"command":"reader --continue","reuse_login":true}}`)
	s.preferences.ClaudeTerminalCommand = legacy
	s.preferences.ReuseClaudeLogin = true
	s.preferences.AgentPreferences = plugins

	read := func() map[string]any {
		t.Helper()
		w := request(s, "GET", "/api/settings", "", "", true)
		var fields map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &fields) != nil {
			t.Fatalf("get settings: %d %s", w.Code, w.Body.String())
		}
		return fields
	}
	propose := func(fields map[string]any) Preferences {
		t.Helper()
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/settings", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		next, ok := s.proposed(w, r)
		if !ok {
			t.Fatalf("settings rejected: %s", w.Body.String())
		}
		return next.Preferences
	}
	check := func(p Preferences, command string, reuse bool) {
		t.Helper()
		if claudeTerminalCommand(p) != command || p.ReuseClaudeLogin != reuse || p.AgentPreferences != plugins {
			t.Fatalf("launcher %q reuse %v plugins %s", p.ClaudeTerminalCommand, p.ReuseClaudeLogin, p.AgentPreferences)
		}
	}
	fields := read()
	values := fields["agent_preferences"].(map[string]any)
	old := values[claudeAgentID].(map[string]any)
	if old["command"] != legacy || old["reuse_login"] != true {
		t.Fatalf("missing legacy values: %v", values)
	}
	check(propose(fields), legacy, true)
	// Both fields are edited through the registry. Legacy aliases remain
	// unchanged in the web form, and must not overwrite the new values.
	values[claudeAgentID] = agentPreference{Command: "wrapper --custom"}
	s.preferences = propose(fields)
	check(s.preferences, "wrapper --custom", false)
	fields = read()
	if fields["claude_terminal_command"] != "wrapper --custom" || fields["reuse_claude_login"] != false {
		t.Fatalf("stale legacy aliases: %v", fields)
	}

	// A client may update either legacy alias, omit the new map entirely,
	// or echo the map it received without modifying it.
	fields["claude_terminal_command"] = legacy
	fields["reuse_claude_login"] = true
	check(propose(fields), legacy, true)
	delete(fields, "agent_preferences")
	s.preferences = propose(fields)
	check(s.preferences, legacy, true)
	fields = read()
	delete(fields, "claude_terminal_command")
	delete(fields, "reuse_claude_login")
	check(propose(fields), legacy, true)
	delete(fields["agent_preferences"].(map[string]any), claudeAgentID)
	s.preferences = propose(fields)
	check(s.preferences, claudeAgentInfo().Terminal.Command, false)
	if _, exists := read()["agent_preferences"].(map[string]any)[claudeAgentID]; exists {
		t.Fatal("reset left an override on the wire")
	}
}

func TestAgentPreferencesSettingsPatch(t *testing.T) {
	s := agentTestController(t)
	s.preferences.ClaudeTerminalCommand = "wrapper"
	s.preferences.ReuseClaudeLogin = true
	patch := func(raw string) Preferences {
		t.Helper()
		data, err := AgentCall(t.Context(), s.configPath, "settings.patch", json.RawMessage(`{"patch":`+raw+`,"dry_run":true}`))
		if err != nil {
			t.Fatal(err)
		}
		var reply Settings
		if err := json.Unmarshal(data, &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Preferences
	}
	p := patch(`{"agent_preferences":{"claude":{"command":"","reuse_login":false}}}`)
	if p.ReuseClaudeLogin || p.ClaudeTerminalCommand != claudeAgentInfo().Terminal.Command || p.AgentPreferences != "" {
		t.Fatalf("reset via map: %+v", p)
	}
	p = patch(`{"claude_terminal_command":"replacement","agent_preferences":{"claude":{"reuse_login":false}}}`)
	if p.AgentPreferences.values()[claudeAgentID] != (agentPreference{Command: "replacement"}) || p.ReuseClaudeLogin {
		t.Fatalf("combined patch: %+v", p)
	}
}

func TestAgentPreferencesSettingsSchema(t *testing.T) {
	for _, op := range AgentOperations() {
		if op.Name != "settings.patch" {
			continue
		}
		patch := op.InputSchema["properties"].(map[string]any)["patch"].(map[string]any)
		field := patch["properties"].(map[string]any)["agent_preferences"].(map[string]any)
		if field["type"] != "object" {
			t.Fatalf("expected settings by registry ID: %+v", field)
		}
		item := field["additionalProperties"].(map[string]any)["properties"].(map[string]any)
		if item["command"].(map[string]any)["type"] != "string" || item["reuse_login"].(map[string]any)["type"] != "boolean" {
			t.Fatalf("wrong preferences schema: %+v", item)
		}
		return
	}
	t.Fatal("missing settings.patch")
}
