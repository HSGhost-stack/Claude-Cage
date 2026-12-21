package hostbridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func clientsManifest(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(`{
		"name": "example-app",
		"version": "1.0.0",
		"description": "An example assistant application.",
		"engines": {"cage": ">=0.2.9"},
		"kind": "guest",
		"permissions": [],
		"contributes": {
			"desktopApps": [{"id": "example", "title": "Example",
				"source": {"type": "apt", "repository": "https://downloads.example.com/apt", "suite": "stable", "components": ["main"],
					"key": "https://downloads.example.com/key.asc", "fingerprint": "31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE", "package": "example"},
				"command": ["/usr/bin/example"]}],
			"clients": [{"app": "example", "desktopApp": "example",
				"mcpConfig": {"format": "json", "file": "~/.example/mcp.json", "fallbackFiles": ["~/.example-old/mcp.json"], "key": ["mcpServers"]},
				"route": {"instructions": "~/.example/RULES.md"}}]
		}
	}`), &m); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func clientEntry(m map[string]any) map[string]any {
	return m["contributes"].(map[string]any)["clients"].([]any)[0].(map[string]any)
}

// Any plugin, not only an accounts plugin, may declare an assistant
// application's files.
func TestClientDeclarations(t *testing.T) {
	m, err := parseManifest(clientsManifest(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	clients := m.Clients()
	if len(clients) != 1 || clients[0].App != "example" || clients[0].MCPConfig.FallbackFiles[0] != "~/.example-old/mcp.json" {
		t.Fatalf("clients: %+v", clients)
	}
	if owner, id := clients[0].DesktopAppRef(m.Name); owner != "example-app" || id != "example" {
		t.Fatalf("desktop app = %s/%s", owner, id)
	}
	if m.EngineSatisfied("0.2.8") || !m.EngineSatisfied("0.2.9") {
		t.Fatal("clients need 0.2.9")
	}
	cases := map[string]struct {
		edit func(m map[string]any)
		want string
	}{
		"old engine":        {func(m map[string]any) { m["engines"] = map[string]any{"cage": ">=0.2.8"} }, "at least 0.2.9"},
		"bad app":           {func(m map[string]any) { clientEntry(m)["app"] = "Example!" }, "not valid"},
		"unknown desktop":   {func(m map[string]any) { clientEntry(m)["desktopApp"] = "other" }, "not one of this plugin's desktopApps"},
		"file outside home": {func(m map[string]any) { clientEntry(m)["mcpConfig"].(map[string]any)["file"] = "/etc/mcp.json" }, "mcpConfig.file"},
		"no instructions":   {func(m map[string]any) { clientEntry(m)["route"] = map[string]any{} }, "route.instructions"},
		"repeated app": {func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["clients"] = append(c["clients"].([]any), c["clients"].([]any)[0])
		}, "repeated"},
		"unknown field": {func(m map[string]any) { clientEntry(m)["always"] = true }, "unknown field"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseManifest(clientsManifest(t, c.edit))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// A client declaration that names the application's terminal program makes
// it an agent of the workbench: the fields are checked as an accounts
// application's are, and need the first version that reads them.
func TestClientDeclarationAgentTraits(t *testing.T) {
	agent := func(m map[string]any) {
		m["engines"] = map[string]any{"cage": ">=0.2.12"}
		c := clientEntry(m)
		c["title"] = "Example"
		c["command"] = "ex"
		c["cli"] = map[string]any{"command": []any{"/usr/bin/example", "--color"}, "resume": []any{"resume", "--last"}}
	}
	m, err := parseManifest(clientsManifest(t, agent))
	if err != nil {
		t.Fatal(err)
	}
	c := m.Clients()[0]
	if c.DisplayTitle() != "Example" || c.CommandName() != "ex" || c.CLI == nil || c.CLI.Command[0] != "/usr/bin/example" || len(c.CLI.Resume) != 2 {
		t.Fatalf("client: %+v", c)
	}
	if m.EngineSatisfied("0.2.11") || !m.EngineSatisfied("0.2.12") {
		t.Fatal("agent traits need 0.2.12")
	}
	// Without the new fields a declaration reads as before.
	plain, err := parseManifest(clientsManifest(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if c := plain.Clients()[0]; c.DisplayTitle() != "example" || c.CommandName() != "example" || c.CLI != nil || !plain.EngineSatisfied("0.2.9") {
		t.Fatalf("plain client: %+v", c)
	}
	then := func(edit func(c map[string]any)) func(m map[string]any) {
		return func(m map[string]any) { agent(m); edit(clientEntry(m)) }
	}
	cases := map[string]struct {
		edit func(m map[string]any)
		want string
	}{
		"old engine":        {func(m map[string]any) { agent(m); m["engines"] = map[string]any{"cage": ">=0.2.9"} }, "at least 0.2.12"},
		"title alone":       {func(m map[string]any) { clientEntry(m)["title"] = "Example" }, "at least 0.2.12"},
		"command no cli":    {then(func(c map[string]any) { delete(c, "cli") }), "command needs a cli"},
		"reserved command":  {then(func(c map[string]any) { c["command"] = "claude" }), "not a command the application has"},
		"reserved app":      {then(func(c map[string]any) { delete(c, "command"); c["app"] = "login" }), "give another command"},
		"relative program":  {then(func(c map[string]any) { c["cli"] = map[string]any{"command": []any{"./example"}} }), "program name or an absolute path"},
		"program elsewhere": {then(func(c map[string]any) { c["cli"] = map[string]any{"command": []any{"/home/u/example"}} }), "program name or an absolute path"},
		"resume variable":   {then(func(c map[string]any) { c["cli"].(map[string]any)["resume"] = []any{"${HOME}"} }), "resume: argument is not valid"},
		"resume too long": {then(func(c map[string]any) {
			c["cli"].(map[string]any)["resume"] = []any{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
		}), "at most eight"},
		"padded title": {then(func(c map[string]any) { c["title"] = " Example" }), "title"},
		"repeated command": {func(m map[string]any) {
			agent(m)
			c := m["contributes"].(map[string]any)
			other := map[string]any{}
			for k, v := range clientEntry(m) {
				other[k] = v
			}
			other["app"] = "another"
			delete(other, "desktopApp")
			c["clients"] = append(c["clients"].([]any), other)
		}, "command is repeated"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseManifest(clientsManifest(t, c.edit))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

// An accounts application's terminal program may say how it continues the
// most recent conversation.
func TestAccountsCLIResume(t *testing.T) {
	resume := func(engine string) func(m map[string]any) {
		return func(m map[string]any) {
			m["engines"] = map[string]any{"cage": engine}
			app := m["contributes"].(map[string]any)["accounts"].([]any)[0].(map[string]any)
			app["cli"] = map[string]any{"command": []any{"example"}, "resume": []any{"resume", "--last"}}
		}
	}
	m, err := parseManifest(accountsManifest(t, resume(">=0.2.12")))
	if err != nil {
		t.Fatal(err)
	}
	if app := m.Accounts()[0]; app.CLI == nil || len(app.CLI.Resume) != 2 || m.EngineSatisfied("0.2.11") {
		t.Fatalf("accounts cli: %+v", app.CLI)
	}
	if _, err := parseManifest(accountsManifest(t, resume(">=0.2.2"))); err == nil || !strings.Contains(err.Error(), "cli.resume needs engines.cage of at least 0.2.12") {
		t.Fatalf("old engine: %v", err)
	}
}

func TestProxyScopeDeclaration(t *testing.T) {
	for _, tc := range []struct {
		scope, version string
		toml, valid    bool
	}{
		{"global", "0.2.16", true, true}, {"project", "0.2.16", false, true},
		{"project", "0.2.16", true, false}, {"off", "0.2.16", false, true},
		{"other", "0.2.16", false, false}, {"global", "0.2.15", false, false},
	} {
		m, err := parseManifest(clientsManifest(t, func(raw map[string]any) {
			raw["engines"] = map[string]any{"cage": ">=" + tc.version}
			client := clientEntry(raw)
			if tc.toml {
				client["mcpConfig"] = map[string]any{"format": "toml", "table": "mcp_servers", "file": "~/.example/config.toml"}
			}
			client["mcpConfig"].(map[string]any)["proxyScope"] = tc.scope
		}))
		if (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
		if tc.valid && (m.EngineSatisfied("0.2.15") || !m.EngineSatisfied("0.2.16")) {
			t.Fatalf("wrong engine for %+v", tc)
		}
	}
}
