package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// fakeAdapter answers the accounts role from a state file the test writes:
// {"<account id>": {"identity": {...}, "quota": {...}, "events": [...]}}.
// Every call is appended to calls.log, with the account network a copy
// started for one runs in (ADAPTER_ROUTE).
const fakeAdapter = `import json, os, sys
state, log = os.environ["ADAPTER_STATE"], os.environ["ADAPTER_LOG"]
tools = [{"name": n, "inputSchema": {"type": "object"}} for n in ("account_identity", "account_quota")]
if os.environ.get("ADAPTER_SELECTED_CONVERSATION"):
    tools.append({"name": "account_handoff_prepare", "inputSchema": {"type": "object", "properties": {"conversation": {"type": "string"}}}})
    tools.append({"name": "account_handoff_apply", "inputSchema": {"type": "object"}})
if os.environ.get("ADAPTER_EVENTS"):
    tools.append({"name": "account_events", "inputSchema": {"type": "object"}})
tools.append({"name": "open_example", "description": "Opens an example.", "inputSchema": {"type": "object"}})
for line in sys.stdin:
    message = json.loads(line)
    if "id" not in message:
        continue
    method, params = message.get("method"), message.get("params") or {}
    result = {}
    if method == "initialize":
        result = {"protocolVersion": params.get("protocolVersion"), "capabilities": {"tools": {}}, "serverInfo": {"name": "fake", "version": "1"}}
    elif method == "tools/list":
        result = {"tools": tools}
    elif method == "tools/call":
        account = (params.get("arguments") or {}).get("account") or {}
        with open(log, "a") as f:
            f.write(json.dumps({"tool": params["name"], "account": account, "route": os.environ.get("ADAPTER_ROUTE", "")}) + "\n")
        answers = json.load(open(state)).get(account.get("id"), {})
        key = {"account_identity": "identity", "account_quota": "quota", "account_events": "events"}.get(params["name"])
        payload = answers.get(key, {"logged_in": False} if key == "identity" else {"status": "unavailable"})
        if key == "events":
            payload = {"events": payload}
        result = {"content": [{"type": "text", "text": json.dumps(payload)}], "structuredContent": payload}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": message["id"], "result": result}) + "\n")
    sys.stdout.flush()
`

type appAccountsFixture struct {
	s     *Server
	home  string // the environment's home folder, for the helper
	state string
	log   string
	ran   chan desktopAppTarget
}

func (f *appAccountsFixture) answer(t *testing.T, answers map[string]any) {
	t.Helper()
	data, _ := json.Marshal(answers)
	if err := os.WriteFile(f.state, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *appAccountsFixture) calls(t *testing.T) []map[string]any {
	t.Helper()
	data, _ := os.ReadFile(f.log)
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var call map[string]any
		if json.Unmarshal([]byte(line), &call) == nil {
			out = append(out, call)
		}
	}
	return out
}

func (f *appAccountsFixture) list(t *testing.T) map[string]appAccountsEntry {
	t.Helper()
	w := request(f.s, "GET", "/api/app-accounts", "", "", true)
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var reply struct {
		Apps []appAccountsEntry `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	out := map[string]appAccountsEntry{}
	for _, app := range reply.Apps {
		out[app.App] = app
	}
	return out
}

func (f *appAccountsFixture) post(t *testing.T, body string, want int) map[string]any {
	t.Helper()
	w := request(f.s, "POST", "/api/app-accounts", f.s.origin, body, true)
	if w.Code != want {
		t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	return reply
}

const exampleAccountsManifest = `{"name":"example-accounts","version":"1.0.0","description":"Accounts of the example apps.","engines":{"cage":">=0.2.2"},
"kind":"guest","permissions":[],"roles":["accounts"],"contributes":{
 "mcpServers":[{"id":"adapter","command":["python3","adapter.py"]}],
 "accounts":[
  {"app":"example","title":"Example","desktopApp":"example-app/example","login":{"kind":"desktop"},
   "home":{"shared":[{"path":"~/.example/RULES.md","kind":"file"}]},
   "launch":{"args":["--data=${ACCOUNT_HOME}/.example"],"env":{"EXAMPLE_HOME":"${ACCOUNT_HOME}/.example"}},
   "quota":{"kinds":["model"]},
   "searchClient":{"mcpConfig":{"format":"json","file":"~/.example/mcp.json","key":["mcpServers"]},"route":{"instructions":"~/.example/RULES.md"}}},
  {"app":"excli","title":"Example CLI","cli":{"command":["excli","--color"]},"login":{"kind":"cli","command":["excli","login"]},
   "quota":{"kinds":["window"]},
   "searchClient":{"mcpConfig":{"format":"toml","file":"~/.excli/config.toml","table":"mcp_servers"},"route":{"instructions":"~/.excli/AGENTS.md"}}}
 ]}}`

func newAppAccountsFixture(t *testing.T, events bool) *appAccountsFixture {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "example-app", "example", "Example")
	dir := filepath.Join(s.hostPluginDir(), "example-accounts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{hostbridge.ManifestFile: exampleAccountsManifest, "adapter.py": fakeAdapter} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	f := &appAccountsFixture{s: s, home: t.TempDir(), state: filepath.Join(t.TempDir(), "state.json"), log: filepath.Join(t.TempDir(), "calls.log"), ran: make(chan desktopAppTarget, 16)}
	f.answer(t, map[string]any{})
	s.appAccounts.helper = func(ctx context.Context, command string, spec []byte) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "python3", "-I", "app-account.py", command, base64Std(spec))
		cmd.Env = append(os.Environ(), "HOME="+f.home)
		return cmd.Output()
	}
	s.desktopAppOpRunner = func(ctx context.Context, target desktopAppTarget, action string) error {
		f.ran <- target
		return nil
	}
	// No window runs unless a test says so; the environment is never asked.
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }
	// Before the adapter runs, the apps are listed with the reason.
	before := f.list(t)
	if before["example"].Problem == "" || before["excli"].Problem == "" || !before["claude"].Builtin {
		t.Fatalf("before the adapter runs: %+v", before)
	}
	env := []string{"ADAPTER_STATE=" + f.state, "ADAPTER_LOG=" + f.log}
	if events {
		env = append(env, "ADAPTER_EVENTS=1")
	}
	ctx, cancel := context.WithCancel(context.Background())
	loaded, failures := hostbridge.LoadPlugins(ctx, s.hostPluginDir(), hostbridge.LoadOptions{Guest: func(ctx context.Context, m hostbridge.Manifest, dir string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, "python3", filepath.Join(dir, "adapter.py"))
		cmd.Env = append(os.Environ(), env...)
		return cmd, nil
	}})
	if len(failures) > 0 || len(loaded) != 1 {
		t.Fatalf("load: %v %v", loaded, failures)
	}
	s.hostTools = &hostTools{ctx: ctx, cancel: cancel, plugins: loaded, pluginProblems: map[string]string{}}
	t.Cleanup(func() {
		cancel()
		for _, p := range loaded {
			p.Close()
		}
	})
	return f
}

func base64Std(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func TestPluginAppAccountsLifecycle(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	apps := f.list(t)
	example, excli := apps["example"], apps["excli"]
	if example.Problem != "" || excli.Problem != "" || example.Plugin != "example-accounts" || !example.Desktop || example.CLI || !excli.CLI || excli.Command != "excli" {
		t.Fatalf("apps: %+v %+v", example, excli)
	}
	// The adapter's role tools are not the model's.
	tools := s.hostTools.plugins[0].ModelTools()
	if len(tools) != 1 || tools[0].Name != "open_example" {
		t.Fatalf("model tools: %v", tools)
	}

	// Adding an account opens its own instance of the desktop app.
	first := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	target := <-f.ran
	defaultID := desktopAppInstance("example-app", "example")
	if target.account == nil || target.id != appAccountInstance("example-app", "example", first) || target.id == defaultID || target.recordID() != defaultID {
		t.Fatalf("instance: %+v", target)
	}
	home, _ := s.linuxTemplate(appAccountHome("example", first))
	if target.account.home != home || !slices.Equal(target.account.args, []string{"--data=" + home + "/.example"}) || target.account.env["EXAMPLE_HOME"] != home+"/.example" {
		t.Fatalf("launch: %+v", target.account)
	}
	if got := f.list(t)["example"].Accounts; len(got) != 1 || got[0].Status != "pending" || got[0].Number != 1 || got[0].DesktopInstanceID != target.id {
		t.Fatalf("pending account: %+v", got)
	}
	// The list names the default window and which accounts' windows are open.
	if apps := f.list(t); apps["example"].DesktopPlugin != "example-app" || apps["example"].DesktopAppID != "example" || apps["excli"].DesktopPlugin != "" || apps["example"].Accounts[0].DesktopRunning {
		t.Fatalf("desktop fields: %+v", apps)
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"desktop-" + target.id + ".service": true, "desktop-" + defaultID + ".service": true}, nil
	}
	if got := f.list(t)["example"].Accounts; !got[0].DesktopRunning {
		t.Fatalf("running window not marked: %+v", got)
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return nil, os.ErrDeadlineExceeded }
	if got := f.list(t)["example"].Accounts; got[0].DesktopRunning {
		t.Fatalf("a failed look marked a window: %+v", got)
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }

	// Reading it records the identity and quota, at most once a minute.
	now := time.Now().Unix()
	f.answer(t, map[string]any{first: map[string]any{
		"identity": map[string]any{"logged_in": true, "email": "Ann@Example.com", "plan": "pro"},
		"quota": map[string]any{"status": "reported", "scope": "model-a", "windows": []any{
			map[string]any{"key": "model-a", "kind": "model", "remaining_percent": 40, "resets_at": now + 3600, "observed_at": now},
			map[string]any{"key": "bad", "kind": "model", "remaining_percent": 140, "observed_at": now},
			map[string]any{"key": "future", "kind": "model", "remaining_percent": 10, "observed_at": now + 3600},
			// Read live, a moment after the refresh began: kept, as taken now.
			map[string]any{"key": "model-b", "kind": "model", "remaining_percent": 70, "observed_at": now + 30},
			map[string]any{"key": "five_hour", "kind": "window", "remaining_percent": 10, "observed_at": now},
		}},
	}})
	f.post(t, `{"app":"example","action":"refresh","id":"`+first+`"}`, 200)
	f.post(t, `{"app":"example","action":"refresh","id":"`+first+`"}`, 200)
	if n := len(f.calls(t)); n != 2 {
		t.Fatalf("calls within a minute: %d", n)
	}
	call := f.calls(t)[0]["account"].(map[string]any)
	if call["id"] != first || call["home"] != home || call["default"] != false {
		t.Fatalf("role call: %+v", call)
	}
	a := f.list(t)["example"].Accounts[0]
	if a.Status != "ready" || a.Email != "ann@example.com" || a.Plan != "pro" || a.Scope != "model-a" || len(a.Windows) != 2 || a.Windows[0].Key != "model-a" || a.Name != "ann" ||
		a.Windows[1].Key != "model-b" || a.Windows[1].ObservedAt > time.Now().Unix() {
		t.Fatalf("read account: %+v", a)
	}

	// The same sign-in in a second account is a duplicate; another sign-in
	// in the first is a change, and keeps the recorded identity.
	second := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	f.answer(t, map[string]any{
		first:  map[string]any{"identity": map[string]any{"logged_in": true, "email": "bob@example.com"}},
		second: map[string]any{"identity": map[string]any{"logged_in": true, "email": "ann@example.com"}},
	})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh"}`, 200)
	got := f.list(t)["example"].Accounts
	if got[0].Status != "changed" || got[0].Email != "ann@example.com" || got[1].Status != "duplicate" || got[1].Number != 2 {
		t.Fatalf("identities: %+v", got)
	}
	// An address that is not plain is no sign-in.
	f.answer(t, map[string]any{second: map[string]any{"identity": map[string]any{"logged_in": true, "email": "Bob <bob@example.com>"}, "quota": map[string]any{"status": "weird"}}})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh","id":"`+second+`"}`, 200)
	if got := f.list(t)["example"].Accounts[1]; got.Status != "signed_out" {
		t.Fatalf("malformed identity: %+v", got)
	}

	// Changes.
	f.post(t, `{"app":"example","action":"update","id":"`+second+`","label":"Work","name":"work","enabled":false,"handoff_group":"team"}`, 200)
	f.post(t, `{"app":"example","action":"update","id":"`+first+`","name":"login"}`, 400)
	f.post(t, `{"app":"example","action":"update","id":"`+first+`","name":"WORK"}`, 400)
	f.post(t, `{"app":"example","action":"update","order":["`+second+`","`+first+`"]}`, 200)
	f.post(t, `{"app":"example","action":"scheduling","scheduling":{"mode":"sequential","switch_policy":"allow","close_exhausted":true}}`, 200)
	f.post(t, `{"app":"example","action":"scheduling","scheduling":{"mode":"random","switch_policy":"allow"}}`, 400)
	entry := f.list(t)["example"]
	if entry.Accounts[0].ID != second || entry.Accounts[0].Name != "work" || entry.Accounts[0].Label != "Work" || entry.Accounts[0].Enabled || entry.Accounts[0].HandoffGroup != "team" ||
		entry.Scheduling != (appAccountScheduling{Mode: "sequential", SwitchPolicy: "allow", CloseExhausted: true}) {
		t.Fatalf("changed: %+v", entry)
	}

	// What this version does not know is kept and reported.
	path := s.appAccountsPath("example")
	data, _ := os.ReadFile(path)
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	raw["future_top"] = "keep"
	raw["accounts"].([]any)[0].(map[string]any)["future_note"] = map[string]any{"x": 1}
	data, _ = json.Marshal(raw)
	_ = os.WriteFile(path, data, 0o600)
	f.post(t, `{"app":"example","action":"update","id":"`+first+`","label":"Home"}`, 200)
	data, _ = os.ReadFile(path)
	var kept map[string]any
	_ = json.Unmarshal(data, &kept)
	if kept["future_top"] != "keep" || kept["accounts"].([]any)[0].(map[string]any)["future_note"].(map[string]any)["x"] != 1.0 {
		t.Fatalf("unknown members lost: %s", data)
	}
	if fields := f.list(t)["example"].UnknownFields; !slices.Equal(fields, []string{"future_top", "#2 future_note"}) {
		t.Fatalf("unknown fields: %v", fields)
	}
	// A file from a newer version is shown and never rewritten.
	raw["version"] = 2
	data, _ = json.Marshal(raw)
	_ = os.WriteFile(path, data, 0o600)
	f.post(t, `{"app":"example","action":"update","id":"`+first+`","label":"Other"}`, 400)
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Fatal("a newer file was rewritten")
	}
	raw["version"] = 1
	data, _ = json.Marshal(raw)
	_ = os.WriteFile(path, data, 0o600)

	// Deleting forgets the account; numbers are not reused.
	if runtime.GOOS == "windows" {
		// Deleting removes its home with app-account.py (fcntl, symlinks).
		t.Skip("the account helper runs in the Linux environment")
	}
	f.post(t, `{"app":"example","action":"delete","id":"`+second+`"}`, 200)
	for len(f.ran) > 0 {
		<-f.ran
	}
	third := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	if got := f.list(t)["example"].Accounts; len(got) != 2 || got[1].ID != third || got[1].Number != 3 {
		t.Fatalf("after delete: %+v", got)
	}

	// The Claude registry was never touched.
	if _, err := os.Stat(filepath.Join(s.profile, "claude-accounts.json")); !os.IsNotExist(err) {
		t.Fatalf("claude registry: %v", err)
	}
}

func TestPluginAppAccountHomeLeavesTheRealHomeAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The home is prepared by app-account.py (fcntl, symlinks).
		t.Skip("the account helper runs in the Linux environment")
	}
	f := newAppAccountsFixture(t, false)
	p, ok := f.s.pluginApp("example")
	if !ok {
		t.Fatal("no app")
	}
	id := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	real := filepath.Join(f.home, ".example")
	_ = os.MkdirAll(real, 0o700)
	_ = os.WriteFile(filepath.Join(real, "RULES.md"), []byte("shared rules\n"), 0o600)
	_ = os.WriteFile(filepath.Join(real, "sign-in.json"), []byte("default account\n"), 0o600)
	_ = os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte("[user]\n"), 0o600)
	if err := f.s.prepareAppAccountHome(context.Background(), p, id); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(f.home, ".local/share/workbench/apps/example/accounts", id, "home")
	if target, _ := os.Readlink(filepath.Join(home, ".example/RULES.md")); target != filepath.Join(real, "RULES.md") {
		t.Fatalf("shared link: %q", target)
	}
	if _, err := os.Lstat(filepath.Join(home, ".example/sign-in.json")); !os.IsNotExist(err) {
		t.Fatal("the default sign-in reached the account")
	}
	if data, _ := os.ReadFile(filepath.Join(real, "sign-in.json")); string(data) != "default account\n" {
		t.Fatal("the default instance changed")
	}
	// A differing copy in the account is kept aside and reported.
	local := filepath.Join(home, ".example/RULES.md")
	_ = os.Remove(local)
	_ = os.WriteFile(local, []byte("account copy\n"), 0o600)
	_ = os.WriteFile(filepath.Join(real, "RULES.md"), []byte("changed by the default instance\n"), 0o600)
	if err := f.s.prepareAppAccountHome(context.Background(), p, id); err != nil {
		t.Fatal(err)
	}
	notices := f.list(t)["example"].Accounts[0].Notices
	if len(notices) != 1 || notices[0].Kind != "conflict" || notices[0].Path != "~/.example/RULES.md" {
		t.Fatalf("notices: %+v", notices)
	}
	if data, _ := os.ReadFile(notices[0].Backup); string(data) != "account copy\n" {
		t.Fatal("the account copy was lost")
	}
}

func appWindow(key, kind string, remaining float64, resets, observed int64) accounts.Window {
	return accounts.Window{Key: key, Kind: kind, Remaining: remaining, ResetsAt: resets, ObservedAt: observed}
}

// The unified rule: only a confirmed used-up account moves on, and only to
// a usable account of its group.
func TestPluginAppContinuationDecisions(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	at := now.Unix()
	list := func() appAccountList {
		return appAccountList{Scheduling: appAccountScheduling{Mode: accounts.ModeBalanced, SwitchPolicy: "allow"}, Accounts: []appAccountRecord{
			{ID: "a", Status: "ready", Enabled: true, HandoffGroup: "team", Scope: "m", Windows: []accounts.Window{appWindow("m", "model", 30, at+3600, at-60)}},
			{ID: "b", Status: "ready", Enabled: true, HandoffGroup: "team", Windows: []accounts.Window{appWindow("m", "model", 80, at+3600, at-60)}},
			{ID: "c", Status: "ready", Enabled: true, HandoffGroup: "other"},
		}}
	}
	usedUp := &appQuota{Status: "reported", Scope: "m", Windows: []accounts.Window{appWindow("m", "model", 0, at+3600, at)}}
	left := &appQuota{Status: "reported", Scope: "m", Windows: []accounts.Window{appWindow("m", "model", 20, at+3600, at)}}
	otherModel := &appQuota{Status: "reported", Scope: "m", Windows: []accounts.Window{appWindow("n", "model", 0, at+3600, at)}}
	cases := []struct {
		name    string
		edit    func(*appAccountList)
		events  bool
		signals []appEvent
		reading *appQuota
		want    string
	}{
		{"fresh reading used up", nil, false, nil, usedUp, "b"},
		{"fresh reading with quota left", nil, false, nil, left, ""},
		{"no reading taken now", nil, false, nil, nil, ""},
		{"another model used up", nil, false, nil, otherModel, ""},
		{"quota event and confirmation", nil, true, []appEvent{{Kind: "quota", Model: "m", At: at - 30}}, usedUp, "b"},
		{"quota event, reading not used up", nil, true, []appEvent{{Kind: "quota", Model: "m", At: at - 30}}, left, ""},
		{"overload event", nil, true, []appEvent{{Kind: "overloaded", At: at - 30}}, usedUp, ""},
		{"auth event", nil, true, []appEvent{{Kind: "auth", At: at - 30}}, usedUp, ""},
		{"old quota event", nil, true, []appEvent{{Kind: "quota", At: at - 3600}}, usedUp, ""},
		{"quota event for another model", nil, true, []appEvent{{Kind: "quota", Model: "n", At: at - 30}}, usedUp, ""},
		{"no group", func(l *appAccountList) { l.Accounts[0].HandoffGroup = ""; l.Accounts[1].HandoffGroup = "" }, false, nil, usedUp, ""},
		{"policy wait", func(l *appAccountList) { l.Scheduling.SwitchPolicy = "wait" }, false, nil, usedUp, ""},
		{"candidate disabled", func(l *appAccountList) { l.Accounts[1].Enabled = false }, false, nil, usedUp, ""},
		{"candidate signed out", func(l *appAccountList) { l.Accounts[1].Status = "signed_out" }, false, nil, usedUp, ""},
		{"candidate used up too", func(l *appAccountList) {
			l.Accounts[1].Windows = []accounts.Window{appWindow("m", "model", 0, at+3600, at-60)}
		}, false, nil, usedUp, ""},
		{"ask decides the same", func(l *appAccountList) { l.Scheduling.SwitchPolicy = "ask" }, false, nil, usedUp, "b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := list()
			if c.edit != nil {
				c.edit(&l)
			}
			got := decideAppContinuation(l, "a", c.events, c.signals, c.reading, map[string]bool{"a": true}, now)
			if got.target != c.want {
				t.Fatalf("target %q (%s), want %q", got.target, got.reason, c.want)
			}
		})
	}
}

func TestPluginAppTerminalCommand(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	p, _ := s.pluginApp("excli")
	script := appAccountTerminalScript(p, "/home/u/.local/share/workbench/apps/excli/accounts/"+strings.Repeat("a", 24)+"/home", "/e/Project/demo", nil)
	for _, want := range []string{"HOME=/home/u/.local/share/workbench/apps/excli/accounts/", "-u XDG_CONFIG_HOME", "excli --color", "cd -- /e/Project/demo"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	// `cage excli` reaches the app; a Claude account of the same name
	// would take it first; `--app` always reaches the app.
	if app, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", Name: "excli"}); !ok || app.app.App != "excli" {
		t.Fatalf("by name: %v %+v", ok, app)
	}
	if app, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", App: "excli"}); !ok || app.app.App != "excli" {
		t.Fatal("--app")
	}
	if _, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", Name: "nothing"}); ok {
		t.Fatal("an unknown name reached an app")
	}
	if _, ok := s.hostCLIApp(hostCLIRequest{Action: "run", Name: "excli"}); ok {
		t.Fatal("a plain run reached an app")
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	list, _ := s.loadClaudeAccounts()
	list.Accounts = append(list.Accounts, claudeAccount{ID: strings.Repeat("c", 24), Name: "excli", Status: "ready", Enabled: true})
	err := s.saveClaudeAccounts(list)
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", Name: "excli"}); ok {
		t.Fatal("the app took a Claude account's name")
	}
	if app, ok := s.hostCLIApp(hostCLIRequest{Action: "run-by-name", App: "excli"}); !ok || app.app.App != "excli" {
		t.Fatal("--app with a Claude account of the same name")
	}
	if info := (pluginAppAdapter{s, p}).info(); !info.CommandShadowed {
		t.Fatal("the shadowed command is not reported")
	}

	// Choosing the account: by name, number or email, else the pick.
	if err := s.changeAppAccounts("excli", func(l *appAccountList) error {
		l.Accounts = []appAccountRecord{
			{ID: strings.Repeat("1", 24), Status: "signed_out", Enabled: true, Email: "a@example.com"},
			{ID: strings.Repeat("2", 24), Status: "ready", Enabled: true, Email: "b@example.com", Label: "Work"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		id   string
		rest []string
	}{
		{[]string{"a", "-p", "hi"}, strings.Repeat("1", 24), []string{"-p", "hi"}},
		{[]string{"2"}, strings.Repeat("2", 24), []string{}},
		{[]string{"A@Example.com"}, strings.Repeat("1", 24), []string{}},
		{[]string{"Work"}, strings.Repeat("2", 24), []string{}},
		{[]string{"--", "-p", "hi"}, strings.Repeat("2", 24), []string{"-p", "hi"}},
		{nil, strings.Repeat("2", 24), nil},
	} {
		account, rest, err := s.appCLIAccount(p, c.args)
		if err != nil || account.ID != c.id || len(rest) != len(c.rest) {
			t.Fatalf("%v: %s %v %v", c.args, account.ID, rest, err)
		}
	}
	// A first word that is no account is the program's own (agents_test.go).
	if account, rest, err := s.appCLIAccount(p, []string{"nobody"}); err != nil || account.ID != strings.Repeat("2", 24) || len(rest) != 1 {
		t.Fatalf("a word for the program: %s %v %v", account.ID, rest, err)
	}
}

// The account mode of the desktop script refuses a home outside the
// applications folder before doing anything.
func TestAppDesktopScriptChecksTheAccountHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script runs in Linux guest")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	// The script runs with PATH=/usr/bin:/bin and takes a lock with flock,
	// which the Linux guest has and macOS does not.
	if _, err := os.Stat("/usr/bin/flock"); err != nil {
		if _, err := os.Stat("/bin/flock"); err != nil {
			t.Skip("flock unavailable: the script runs in the Linux guest")
		}
	}
	home := t.TempDir()
	id, installed := strings.Repeat("a", 24), strings.Repeat("b", 24)
	good := filepath.Join(home, ".local/share/workbench/apps/example/accounts", strings.Repeat("c", 24), "home")
	if err := os.MkdirAll(good, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := exec.Command("bash", append([]string{"-c", linuxAppDesktop, "--", id, "start"}, args...)...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	for _, bad := range [][]string{
		{installed, filepath.Join(home, "elsewhere"), ""},
		{installed, filepath.Join(home, ".local/share/workbench/apps/example/accounts/x/home"), ""},
		{installed, good + "/../../" + strings.Repeat("c", 24) + "/home", ""},
		{"not-an-id", good, ""},
		{installed, good, "not base64!"},
	} {
		if out := run(bad...); strings.Contains(out, "应用尚未安装") || strings.Contains(out, "systemctl") {
			t.Fatalf("%v was accepted: %s", bad, out)
		}
	}
	// A valid account goes on to look for the installation.
	if out := run(installed, good, "e30="); !strings.Contains(out, "应用尚未安装") {
		t.Fatalf("valid account: %s", out)
	}
}

// Every app's declared client reaches the environment's configuration
// program, which registers the search tools in the real home and in each
// account's home, and takes them back when the plugin is gone.
func TestDeclaredSearchClientsReachEveryHome(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	clients := f.s.declaredSearchClients()
	// The plugin's two, given every home, then Cage's own declarations.
	if len(clients) != 4 || clients[0].App != "example" || clients[1].App != "excli" || clients[1].MCPConfig.Table != "mcp_servers" ||
		!clients[0].Always || clients[0].DesktopRecord != desktopAppRecord("example-app", "example") ||
		clients[2].App != "antigravity" || clients[3].App != "codex" || clients[2].Always {
		t.Fatalf("clients: %+v", clients)
	}
	clients = clients[:2]
	if runtime.GOOS == "windows" {
		// It checks the declared ~/ paths as POSIX paths.
		t.Skip("the configuration program runs in the Linux environment")
	}
	home := t.TempDir()
	account := filepath.Join(home, ".local/share/workbench/apps/example/accounts", strings.Repeat("a", 24), "home")
	if err := os.MkdirAll(account, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(clients []hostbridge.SearchClientSpec) {
		t.Helper()
		cmd := exec.Command("python3", "-", "computer", "add")
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
		cmd.Stdin = strings.NewReader(hostToolsConfigInputClients(json.RawMessage(`{"type":"http","url":"http://127.0.0.1:18962/","headers":{"Authorization":"Bearer t"}}`), map[string]any{"available": true}, t.TempDir(), nil, clients))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	run(clients)
	for _, dir := range []string{home, account} {
		data, err := os.ReadFile(filepath.Join(dir, ".example/mcp.json"))
		if err != nil || !strings.Contains(string(data), "relay.py") {
			t.Fatalf("%s: %s %v", dir, data, err)
		}
		if rules, _ := os.ReadFile(filepath.Join(dir, ".example/RULES.md")); !strings.Contains(string(rules), "search_files") {
			t.Fatalf("%s: no instructions", dir)
		}
	}
	// Python before 3.11 has no tomllib, and the program leaves TOML clients
	// out there, as on Ubuntu 22.04.
	if exec.Command("python3", "-c", "import tomllib").Run() == nil {
		if data, _ := os.ReadFile(filepath.Join(home, ".excli/config.toml")); !strings.Contains(string(data), "[mcp_servers.computer]") {
			t.Fatalf("toml: %s", data)
		}
	} else if _, err := os.Stat(filepath.Join(home, ".excli/config.toml")); err == nil {
		t.Fatal("a TOML client was configured without tomllib")
	}
	// Without the plugin, its entries go.
	run([]hostbridge.SearchClientSpec{})
	if data, _ := os.ReadFile(filepath.Join(account, ".example/mcp.json")); strings.Contains(string(data), "relay.py") {
		t.Fatalf("left behind: %s", data)
	}
	// The input without clients, as earlier callers make it, leaves them.
	if strings.Contains(hostToolsConfigInputWith(json.RawMessage(`{}`), nil, "", nil), "CLIENTS =") {
		t.Fatal("CLIENTS given by the earlier form")
	}
}

// The default window's sign-in is read with the accounts and listed apart
// from them: it is never an account, so it is not stored or counted.
func TestPluginAppDefaultWindowReading(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	if d := f.list(t)["example"].Default; d != nil {
		t.Fatalf("read before any refresh: %+v", d)
	}
	now := time.Now().Unix()
	f.answer(t, map[string]any{appDefaultID: map[string]any{
		"identity": map[string]any{"logged_in": true, "email": "Me@Example.com", "plan": "pro"},
		"quota": map[string]any{"status": "reported", "scope": "model-a", "windows": []any{
			map[string]any{"key": "model-a", "kind": "model", "remaining_percent": 60, "observed_at": now},
		}},
	}})
	f.post(t, `{"app":"example","action":"refresh"}`, 200)
	call := f.calls(t)[0]["account"].(map[string]any)
	if call["id"] != appDefaultID || call["default"] != true {
		t.Fatalf("default role call: %+v", call)
	}
	entry := f.list(t)["example"]
	d := entry.Default
	if d == nil || d.Status != "ready" || d.Email != "me@example.com" || d.Plan != "pro" || d.Scope != "model-a" || len(d.Windows) != 1 || d.Windows[0].Remaining != 60 || len(entry.Accounts) != 0 {
		t.Fatalf("default reading: %+v %+v", d, entry.Accounts)
	}
	if data, err := os.ReadFile(s.appAccountsPath("example")); err == nil && strings.Contains(string(data), "me@example.com") {
		t.Fatalf("the default window was stored: %s", data)
	}
	// Once a minute, as an account; the refresh action names it "default".
	f.post(t, `{"app":"example","action":"refresh","id":"default"}`, 200)
	if n := len(f.calls(t)); n != 2 {
		t.Fatalf("calls within a minute: %d", n)
	}
	// Another sign-in drops the old readings; signing out clears it.
	f.answer(t, map[string]any{appDefaultID: map[string]any{"identity": map[string]any{"logged_in": true, "email": "other@example.com"}}})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh","id":"default"}`, 200)
	if d := f.list(t)["example"].Default; d.Email != "other@example.com" || len(d.Windows) != 0 || d.Scope != "" {
		t.Fatalf("another sign-in: %+v", d)
	}
	f.answer(t, map[string]any{})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh","id":"default"}`, 200)
	if d := f.list(t)["example"].Default; d.Status != "signed_out" || d.Email != "" {
		t.Fatalf("signed out: %+v", d)
	}
}

// As Claude's default login, the default window's sign-in joins the list
// when the user asks: an account that opens the default window, reads the
// real home and takes part in picks, and leaves the list without its window
// or home being touched.
func TestPluginAppDefaultWindowJoins(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	now := time.Now().Unix()
	f.answer(t, map[string]any{appDefaultID: map[string]any{
		"identity": map[string]any{"logged_in": true, "email": "me@example.com"},
		"quota": map[string]any{"status": "reported", "scope": "model-a", "windows": []any{
			map[string]any{"key": "model-a", "kind": "model", "remaining_percent": 60, "observed_at": now},
		}},
	}})
	f.post(t, `{"app":"example","action":"refresh"}`, 200)
	if d := f.list(t)["example"].Default; d == nil || d.Listed {
		t.Fatalf("detected: %+v", d)
	}
	// Only the sign-in the user saw is joined.
	f.post(t, `{"app":"example","action":"join","identity":"other@example.com"}`, 400)
	f.post(t, `{"app":"example","action":"join","identity":"Me@Example.com"}`, 200)
	f.post(t, `{"app":"example","action":"join","identity":"me@example.com"}`, 400)
	entry := f.list(t)["example"]
	if len(entry.Accounts) != 1 || !entry.Default.Listed {
		t.Fatalf("joined: %+v", entry)
	}
	joined := entry.Accounts[0]
	defaultInstance := desktopAppInstance("example-app", "example")
	if joined.Source != "default" || joined.Status != "ready" || !joined.Enabled || joined.Number != 1 || joined.Email != "me@example.com" ||
		len(joined.Windows) != 1 || joined.DesktopInstanceID != defaultInstance {
		t.Fatalf("joined account: %+v", joined)
	}
	// It opens the default window, and is picked as any account.
	p, _ := s.pluginApp("example")
	if target, err := s.appAccountDesktopTarget(p, joined.ID); err != nil || target.account != nil || target.id != defaultInstance {
		t.Fatalf("target: %+v %v", target, err)
	}
	s.appAccounts.mu.Lock()
	list, _ := s.loadAppAccounts("example")
	s.appAccounts.mu.Unlock()
	if got := pickAppAccount(list, "", nil, time.Now()); got != joined.ID {
		t.Fatalf("pick: %q", got)
	}
	// Refreshing it reads the default instance once, for both views.
	s.appAccounts.refreshed = nil
	before := len(f.calls(t))
	f.post(t, `{"app":"example","action":"refresh","id":"`+joined.ID+`"}`, 200)
	calls := f.calls(t)[before:]
	if len(calls) != 2 || calls[0]["account"].(map[string]any)["default"] != true {
		t.Fatalf("refresh calls: %+v", calls)
	}
	// Another sign-in in the default window: the account no longer matches,
	// and, one account per window, the new one is not offered.
	f.answer(t, map[string]any{appDefaultID: map[string]any{"identity": map[string]any{"logged_in": true, "email": "new@example.com"}}})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh"}`, 200)
	entry = f.list(t)["example"]
	if entry.Accounts[0].Status != "changed" || !entry.Default.Listed || entry.Default.Email != "new@example.com" {
		t.Fatalf("changed: %+v %+v", entry.Accounts[0], entry.Default)
	}
	// Deleting it neither stops the default window nor removes a home.
	s.appAccounts.helper = func(context.Context, string, []byte) ([]byte, error) {
		t.Fatal("the helper ran for the default window")
		return nil, nil
	}
	f.post(t, `{"app":"example","action":"delete","id":"`+joined.ID+`"}`, 200)
	if entry := f.list(t)["example"]; len(entry.Accounts) != 0 || len(f.ran) != 0 || entry.Default.Listed {
		t.Fatalf("after delete: %+v, %d runs", entry, len(f.ran))
	}
}

// An account's egress node works as a Claude account's: it is checked, it
// changes only while the window is closed, including the original, and
// the window it opens starts in the account's network.
func TestPluginAppAccountEgress(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	if !f.list(t)["example"].Egress {
		t.Fatal("egress not offered")
	}
	id := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	f.post(t, `{"app":"example","action":"update","id":"`+id+`","proxy_node_id":"not a node"}`, 400)
	if got := f.list(t)["example"].Accounts[0]; got.ProxyNodeID != "" {
		t.Fatalf("an invalid node was kept: %+v", got)
	}
	// Following the environment again is no change, and other fields save.
	f.post(t, `{"app":"example","action":"update","id":"`+id+`","proxy_node_id":"","label":"Work"}`, 200)
	if got := f.list(t)["example"].Accounts[0]; got.Label != "Work" {
		t.Fatalf("update with an unchanged node: %+v", got)
	}
	node := strings.Repeat("d", 24)
	_ = s.changeAppAccounts("example", func(l *appAccountList) error { l.find(id).ProxyNodeID = node; return nil })
	// While the window runs, the node stays.
	p, _ := s.pluginApp("example")
	instance := appAccountInstance("example-app", "example", id)
	s.appAccounts.units = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"desktop-" + instance + ".service": true}, nil
	}
	if err := s.setAppAccountNode(context.Background(), p, id, ""); err == nil || !strings.Contains(err.Error(), "关闭该账号的窗口") {
		t.Fatalf("changed while the window runs: %v", err)
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }
	// The window starts in net-<account>, with no network for the others.
	target, err := s.appAccountDesktopTarget(p, id)
	if err != nil || target.account.node != node {
		t.Fatalf("target: %+v %v", target.account, err)
	}
	if env := s.appAccountNetworkEnv(target, "start"); !strings.Contains(env, "CAGE_APP_NETWORK="+id) {
		t.Fatalf("network env: %q", env)
	}
	if env := s.appAccountNetworkEnv(target, "stop"); env != "" {
		t.Fatalf("stop env: %q", env)
	}
	if env := s.appAccountNetworkEnv(*p.desktop, "start"); env != "" {
		t.Fatalf("default window env: %q", env)
	}
	if got := f.list(t)["example"].Accounts[0]; got.ProxyNodeID != node {
		t.Fatalf("view: %+v", got)
	}
	// The joined original also refuses to use an unavailable node.
	f.answer(t, map[string]any{appDefaultID: map[string]any{"identity": map[string]any{"logged_in": true, "email": "me@example.com"}}})
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh","id":"default"}`, 200)
	f.post(t, `{"app":"example","action":"join","identity":"me@example.com"}`, 200)
	var joined string
	for _, a := range f.list(t)["example"].Accounts {
		if a.Source == "default" {
			joined = a.ID
		}
	}
	if err := s.setAppAccountNode(context.Background(), p, joined, node); err == nil {
		t.Fatal("the default window accepted a missing node")
	}
	if script, err := s.routeAppAccountScript(context.Background(), appAccountRecord{ID: joined, Source: "default", ProxyNodeID: node}, "exec true"); err == nil || script != "" {
		t.Fatalf("missing node fell back to the environment: %q %v", script, err)
	}
}

func TestOriginalAppAccountSettingsAndNetwork(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	p, _ := s.pluginApp("example")
	node := strings.Repeat("e", 24)
	store, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	store.Sources = []managedproxy.Source{{ID: strings.Repeat("a", 24), Name: "fixture", Nodes: []managedproxy.Node{{
		ID: node, Name: "fixture", Type: "socks5", Config: map[string]any{"name": "fixture", "type": "socks5", "server": "203.0.113.10", "port": 1080},
	}}}}
	if err := store.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	f.answer(t, map[string]any{appDefaultID: map[string]any{"identity": map[string]any{"logged_in": true, "email": "home@example.com"}}})
	f.post(t, `{"app":"example","action":"refresh","id":"default"}`, 200)
	if !f.list(t)["example"].DefaultAccountSettings {
		t.Fatal("missing capability")
	}
	edit := `{"app":"example","action":"configure_default","identity":"home@example.com","label":"Home","name":"original","handoff_group":"A","proxy_node_id":"` + node + `","launch_args":["--test"]}`
	f.post(t, strings.Replace(edit, "home@example.com", "other@example.com", 1), 400)
	f.post(t, strings.Replace(edit, "original", "not valid", 1), 400)
	s.appAccounts.units = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"desktop-" + p.desktop.id + ".service": true}, nil
	}
	f.post(t, edit, 400)
	if len(f.list(t)["example"].Accounts) != 0 {
		t.Fatal("failed edits registered a login")
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }
	id := f.post(t, edit, 200)["id"].(string)
	entry := f.list(t)["example"]
	if !entry.Default.Listed || len(entry.Accounts) != 1 {
		t.Fatalf("not one login: %+v", entry)
	}
	a := entry.Accounts[0]
	if a.Enabled || a.ID != id || a.Label != "Home" || a.Name != "original" || a.Source != appDefaultID || a.HandoffGroup != "A" || a.ProxyNodeID != node || !slices.Equal(a.LaunchArgs, []string{"--test"}) {
		t.Fatalf("lost settings: %+v", a)
	}
	for _, selector := range []string{"", appDefaultID, id} {
		rec, picked, err := s.agentTerminalAccount(p, selector)
		if err != nil || picked || rec.ID != id || rec.ProxyNodeID != node || rec.roleAccount() != "" {
			t.Fatalf("selection %q: %+v %v", selector, rec, err)
		}
		if home, err := s.appAccountTerminalHome(t.Context(), p, rec); err != nil || strings.Contains(home, "/accounts/") {
			t.Fatalf("home changed %s %v", home, err)
		}
	}
	if rec, _, err := s.appCLIAccount(p, []string{"original"}); err != nil || rec.ID != id {
		t.Fatalf("command name: %+v %v", rec, err)
	}
	route, err := s.desktopAppRoute(*p.desktop)
	if err != nil || route.id != id || route.node != node {
		t.Fatalf("desktop: %+v %v", route, err)
	}
	target, err := s.appAccountDesktopTarget(p, id)
	if err != nil || target.id != p.desktop.id || target.account != nil {
		t.Fatal("real home replaced")
	}
	target.originalRoute = route
	if env := s.appAccountNetworkEnv(target, "start"); !strings.Contains(env, "CAGE_APP_ORIGINAL="+target.id+":"+id) || !strings.Contains(env, "CAGE_APP_NETWORK="+id) {
		t.Fatal(env)
	}
	var adapterID string
	s.appAccounts.routedSpawn = func(_ context.Context, _ pluginApp, account, n string) (*exec.Cmd, error) {
		adapterID = account
		cmd := exec.Command("python3", "-c", fakeAdapter)
		cmd.Env = append(os.Environ(), "ADAPTER_STATE="+f.state, "ADAPTER_LOG="+f.log, "ADAPTER_ROUTE="+n)
		return cmd, nil
	}
	if err := s.refreshAppDefault(t.Context(), p, time.Now()); err != nil || adapterID != id {
		t.Fatalf("adapter route %s %v", adapterID, err)
	}
	calls := f.calls(t)
	last := calls[len(calls)-1]
	if last["route"] != node || last["account"].(map[string]any)["default"] != true {
		t.Fatalf("wrong route or home: %+v", last)
	}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"desktop-" + p.desktop.id + ".service": true}, nil
	}
	f.post(t, `{"app":"example","action":"update","id":"`+id+`","proxy_node_id":""}`, 400)
	f.post(t, `{"app":"example","action":"delete","id":"`+id+`"}`, 400)
	f.post(t, `{"app":"example","action":"update","id":"`+id+`","enabled":true}`, 200)
	if a, picked, err := s.agentTerminalAccount(p, ""); err != nil || !picked || a.ID != id {
		t.Fatalf("schedule %+v %v", a, err)
	}
}

// In account mode with a network, the desktop script checks the account it
// names against the home and refuses to start without the network, never
// falling back to the environment's egress.
func TestAppDesktopScriptNeedsTheAccountNetwork(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script runs in Linux guest")
	}
	if _, err := os.Stat("/usr/bin/flock"); err != nil {
		if _, err := os.Stat("/bin/flock"); err != nil {
			t.Skip("flock unavailable: the script runs in the Linux guest")
		}
	}
	home := t.TempDir()
	id, installed, account := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	good := filepath.Join(home, ".local/share/workbench/apps/example/accounts", account, "home")
	if err := os.MkdirAll(good, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(route string, args ...string) string {
		cmd := exec.Command("bash", append([]string{"-c", linuxAppDesktop, "--", id, "start"}, args...)...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "CAGE_APP_NETWORK=" + route}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	for _, c := range []struct{ route, home string }{
		{strings.Repeat("e", 24), good}, // another account's network
		{"net-" + account, good},
		{account, ""}, // no explicit binding to the original window
	} {
		args := []string{installed, c.home, "e30="}
		if c.home == "" {
			args = nil
		}
		if out := run(c.route, args...); strings.Contains(out, "应用尚未安装") || strings.Contains(out, "专属网络") {
			t.Fatalf("%+v was accepted: %s", c, out)
		}
	}
	// The right account without its network up stops before starting.
	if _, err := os.Stat("/run/netns/net-" + account); err == nil {
		t.Skip("a namespace of that name exists here")
	}
	cmd := exec.Command("bash", "-c", linuxAppDesktop, "--", id, "start")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "CAGE_APP_NETWORK=" + account, "CAGE_APP_ORIGINAL=" + id + ":" + account}
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "专属网络尚未就绪") {
		t.Fatalf("original did not require network: %s %v", out, err)
	}
	if out := run(account, installed, good, "e30="); !strings.Contains(out, "专属网络尚未就绪") {
		t.Fatalf("started without the network: %s", out)
	}
}

// The readings of an account with an egress node are taken by a copy of
// the adapter started in the account's network, one copy per reading, and
// never by the plugin's own program, whose traffic leaves from the
// environment's egress.
func TestPluginAppReadingsUseTheAccountNetwork(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	routed := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	plain := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	node := strings.Repeat("d", 24)
	_ = s.changeAppAccounts("example", func(l *appAccountList) error { l.find(routed).ProxyNodeID = node; return nil })
	now := time.Now().Unix()
	signedIn := func(email string) map[string]any {
		return map[string]any{"identity": map[string]any{"logged_in": true, "email": email},
			"quota": map[string]any{"status": "reported", "scope": "m", "windows": []any{map[string]any{"key": "m", "kind": "model", "remaining_percent": 50, "observed_at": now}}}}
	}
	f.answer(t, map[string]any{routed: signedIn("r@example.com"), plain: signedIn("p@example.com")})
	var spawns []string
	s.appAccounts.routedSpawn = func(ctx context.Context, p pluginApp, account, n string) (*exec.Cmd, error) {
		if n != node {
			t.Errorf("node %q", n)
		}
		spawns = append(spawns, account)
		cmd := exec.Command("python3", filepath.Join(s.hostPluginDir(), "example-accounts", "adapter.py"))
		cmd.Env = append(os.Environ(), "ADAPTER_STATE="+f.state, "ADAPTER_LOG="+f.log, "ADAPTER_ROUTE="+account)
		return cmd, nil
	}
	f.post(t, `{"app":"example","action":"refresh"}`, 200)
	if len(spawns) != 1 || spawns[0] != routed {
		t.Fatalf("copies started: %v", spawns)
	}
	for _, call := range f.calls(t) {
		id := call["account"].(map[string]any)["id"]
		if (id == routed) != (call["route"] == routed) {
			t.Fatalf("call outside its account's network: %+v", call)
		}
	}
	got := f.list(t)["example"].Accounts
	if got[0].Email != "r@example.com" || len(got[0].Windows) != 1 || got[1].Email != "p@example.com" {
		t.Fatalf("readings: %+v", got)
	}
	// A copy that cannot start fails the reading; the plugin's own program
	// is not asked instead.
	s.appAccounts.routedSpawn = func(context.Context, pluginApp, string, string) (*exec.Cmd, error) {
		return nil, errUnsupportedAccountNetwork
	}
	before := len(f.calls(t))
	s.appAccounts.refreshed = nil
	f.post(t, `{"app":"example","action":"refresh","id":"`+routed+`"}`, 200)
	if calls := f.calls(t)[before:]; len(calls) != 0 {
		t.Fatalf("fell back to the environment's egress: %+v", calls)
	}
}

// The route script runs the program from the plugin's folder with the
// settings written for this copy, then removes them, and leaves the pid
// note of the plugin's own program alone, so that program keeps running.
func TestGuestPluginRouteScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script runs in the Linux guest")
	}
	home := t.TempDir()
	folder := ".local/share/plugins/example"
	if err := os.MkdirAll(filepath.Join(home, folder), 0o700); err != nil {
		t.Fatal(err)
	}
	program := "#!/bin/sh\nprintf '%s|%s' \"$EXAMPLE_KEY\" \"$(pwd)\"\n"
	if err := os.WriteFile(filepath.Join(home, folder, "server.sh"), []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(home, folder+".pid")
	if err := os.WriteFile(note, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := folder + ".route-abc"
	if err := os.WriteFile(filepath.Join(home, settings+".env"), []byte(guestPluginSettingsFile([]string{"EXAMPLE_KEY=v 1"})), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", guestPluginRouteScript, "sh", folder, settings, "server.sh")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "v 1|"+filepath.Join(home, folder) {
		t.Fatalf("run: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(home, settings+".env")); err == nil {
		t.Fatal("the copy's settings were left behind")
	}
	if data, _ := os.ReadFile(note); string(data) != "1\n" {
		t.Fatalf("pid note changed: %q", data)
	}
}

func TestAppQuotaReportedReplacesWindows(t *testing.T) {
	win := func(key string, left float64, at int64) accounts.Window {
		return accounts.Window{Key: key, Kind: accounts.KindModel, Remaining: left, ObservedAt: at}
	}
	a := appAccountRecord{Windows: []accounts.Window{win("model-a", 95, 10), win("model-b", 100, 10)}}
	// A partial answer adds to the last readings.
	a.noteQuota(appQuota{Status: accounts.StatusPartial, Windows: []accounts.Window{win("model-a", 80, 20)}}, 20)
	if len(a.Windows) != 2 || a.Windows[0].Remaining != 80 {
		t.Fatalf("partial: %+v", a.Windows)
	}
	// Nothing read keeps them all.
	a.noteQuota(appQuota{Status: accounts.StatusReported}, 25)
	a.noteQuota(appQuota{Status: accounts.StatusUnavailable}, 26)
	if len(a.Windows) != 2 {
		t.Fatalf("empty answers: %+v", a.Windows)
	}
	// A reported answer is the whole set: the app grouped its quota anew.
	a.noteQuota(appQuota{Status: accounts.StatusReported, Windows: []accounts.Window{win("group", 2, 30)}}, 30)
	if len(a.Windows) != 1 || a.Windows[0].Key != "group" || a.UsageStatus != accounts.StatusReported {
		t.Fatalf("reported: %+v", a.Windows)
	}
}

// While an account's window is open, its quota is read in the background,
// at most once a minute, whether or not the accounts panel is on screen. A
// closed window is never read; the default window is read only while open.
func TestRunningAppAccountsAreReadInTheBackground(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	running := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	closed := f.post(t, `{"app":"example","action":"add"}`, 200)["id"].(string)
	<-f.ran
	now := time.Now().Unix()
	reading := func(email string, left float64) map[string]any {
		return map[string]any{"identity": map[string]any{"logged_in": true, "email": email},
			"quota": map[string]any{"status": "reported", "scope": "m", "windows": []any{
				map[string]any{"key": "m", "kind": "model", "remaining_percent": left, "resets_at": now + 3600, "observed_at": now}}}}
	}
	f.answer(t, map[string]any{running: reading("run@example.com", 40), closed: reading("closed@example.com", 90),
		appDefaultID: reading("me@example.com", 70)})
	instance := appAccountInstance("example-app", "example", running)
	defaultUnit := "desktop-" + desktopAppInstance("example-app", "example") + ".service"
	units := map[string]bool{"desktop-" + instance + ".service": true}
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return units, nil }

	s.refreshRunningApps(context.Background(), s.pluginApps(), time.Now())
	accountsRead := func() map[string]int {
		read := map[string]int{}
		for _, call := range f.calls(t) {
			if call["tool"] == "account_quota" {
				read[call["account"].(map[string]any)["id"].(string)]++
			}
		}
		return read
	}
	if read := accountsRead(); read[running] != 1 || read[closed] != 0 || read[""] != 0 || read[appDefaultID] != 0 {
		t.Fatalf("first pass read: %v", read)
	}
	entry := f.list(t)["example"]
	for _, a := range entry.Accounts {
		switch a.ID {
		case running:
			if a.Email != "run@example.com" || len(a.Windows) != 1 || a.Windows[0].Remaining != 40 {
				t.Fatalf("running account not recorded: %+v", a)
			}
		case closed:
			if a.Status == "ready" || len(a.Windows) != 0 {
				t.Fatalf("closed account was read: %+v", a)
			}
		}
	}
	// Within the minute nothing is read again.
	s.refreshRunningApps(context.Background(), s.pluginApps(), time.Now())
	if read := accountsRead(); read[running] != 1 {
		t.Fatalf("read again within a minute: %v", read)
	}
	// The default window, once open, is read too, as the panel shows it.
	units[defaultUnit] = true
	s.appAccounts.refreshed = nil
	s.refreshRunningApps(context.Background(), s.pluginApps(), time.Now())
	if d := f.list(t)["example"].Default; d == nil || d.Email != "me@example.com" || len(d.Windows) != 1 || d.Windows[0].Remaining != 70 {
		t.Fatalf("default window not read: %+v", d)
	}
	if read := accountsRead(); read[closed] != 0 {
		t.Fatalf("closed account read: %v", read)
	}
	// A failed look at the environment reads nothing.
	s.appAccounts.units = func(context.Context) (map[string]bool, error) { return nil, os.ErrDeadlineExceeded }
	s.appAccounts.refreshed = nil
	before := len(f.calls(t))
	s.refreshRunningApps(context.Background(), s.pluginApps(), time.Now())
	if after := len(f.calls(t)); after != before {
		t.Fatalf("read without knowing what runs: %d calls", after-before)
	}
}
