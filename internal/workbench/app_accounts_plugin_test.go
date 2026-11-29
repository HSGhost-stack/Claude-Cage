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

	"github.com/sylvinus/agent-vm/internal/accounts"
	"github.com/sylvinus/agent-vm/internal/hostbridge"
)

// fakeAdapter answers the accounts role from a state file the test writes:
// {"<account id>": {"identity": {...}, "quota": {...}, "events": [...]}}.
// Every call is appended to calls.log.
const fakeAdapter = `import json, os, sys
state, log = os.environ["ADAPTER_STATE"], os.environ["ADAPTER_LOG"]
tools = [{"name": n, "inputSchema": {"type": "object"}} for n in ("account_identity", "account_quota")]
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
            f.write(json.dumps({"tool": params["name"], "account": account}) + "\n")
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
	if a.Status != "ready" || a.Email != "ann@example.com" || a.Plan != "pro" || a.Scope != "model-a" || len(a.Windows) != 1 || a.Windows[0].Key != "model-a" || a.Name != "ann" {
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
	home := filepath.Join(f.home, ".local/share/cage/apps/example/accounts", id, "home")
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
	script := appAccountTerminalScript(p, "/home/u/.local/share/cage/apps/excli/accounts/"+strings.Repeat("a", 24)+"/home", "/e/Project/demo", nil)
	for _, want := range []string{"HOME=/home/u/.local/share/cage/apps/excli/accounts/", "-u XDG_CONFIG_HOME", "excli --color", "cd -- /e/Project/demo"} {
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
	if _, _, err := s.appCLIAccount(p, []string{"nobody"}); err == nil {
		t.Fatal("an unknown account was accepted")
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
	good := filepath.Join(home, ".local/share/cage/apps/example/accounts", strings.Repeat("c", 24), "home")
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
		{installed, filepath.Join(home, ".local/share/cage/apps/example/accounts/x/home"), ""},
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
	if len(clients) != 2 || clients[0].App != "example" || clients[1].App != "excli" || clients[1].MCPConfig.Table != "mcp_servers" {
		t.Fatalf("clients: %+v", clients)
	}
	if runtime.GOOS == "windows" {
		// It checks the declared ~/ paths as POSIX paths.
		t.Skip("the configuration program runs in the Linux environment")
	}
	home := t.TempDir()
	account := filepath.Join(home, ".local/share/cage/apps/example/accounts", strings.Repeat("a", 24), "home")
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
