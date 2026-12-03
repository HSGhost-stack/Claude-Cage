package hostbridge

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// accountsManifest is a valid account adapter: a guest plugin naming
// another plugin's desktop application.
func accountsManifest(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(`{
		"name": "example-accounts",
		"version": "1.0.0",
		"description": "Keeps several accounts of an example application.",
		"engines": {"cage": ">=0.2.2"},
		"kind": "guest",
		"permissions": [],
		"roles": ["accounts"],
		"contributes": {
			"mcpServers": [{"id": "adapter", "command": ["python3", "server.py"]}],
			"accounts": [{
				"app": "example",
				"title": "Example",
				"desktopApp": "example-app/example",
				"login": {"kind": "desktop"},
				"home": {
					"shared": [{"path": "~/.example/INSTRUCTIONS.md", "kind": "file"}, {"path": "~/.example/extensions", "kind": "dir"}],
					"passthrough": ["~/.npmrc"]
				},
				"launch": {"args": ["--data=${ACCOUNT_HOME}/.example"], "env": {"EXAMPLE_HOME": "${ACCOUNT_HOME}/.example"}},
				"quota": {"kinds": ["model"]},
				"extensions": ["token_stats"],
				"searchClient": {
					"mcpConfig": {"format": "json", "file": "~/.example/mcp.json", "key": ["mcpServers"]},
					"route": {"instructions": "~/.example/INSTRUCTIONS.md", "disableTools": {"format": "json", "file": "~/.example/settings.json", "key": ["tools", "grep"], "value": false}}
				}
			}]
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

func accountsEntry(m map[string]any) map[string]any {
	return m["contributes"].(map[string]any)["accounts"].([]any)[0].(map[string]any)
}

// An application that moved its MCP configuration names the other place
// too; the workbench picks one per home.
func TestAccountsManifestFallbackFiles(t *testing.T) {
	m, err := parseManifest(accountsManifest(t, func(m map[string]any) {
		m["engines"] = map[string]any{"cage": ">=0.2.9"}
		accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"].(map[string]any)["fallbackFiles"] = []any{"~/.example/old/mcp.json"}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Contributes.Accounts[0].SearchClient.MCPConfig.FallbackFiles; len(got) != 1 || got[0] != "~/.example/old/mcp.json" {
		t.Fatalf("fallback files = %v", got)
	}
}

func TestAccountsManifestValid(t *testing.T) {
	m, err := parseManifest(accountsManifest(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	apps := m.Accounts()
	if len(apps) != 1 || apps[0].CommandName() != "example" || !m.HasRole(accounts.Role) {
		t.Fatalf("accounts = %+v", apps)
	}
	if plugin, id := apps[0].DesktopAppRef(m.Name); plugin != "example-app" || id != "example" {
		t.Fatalf("desktop app = %s/%s", plugin, id)
	}
	// The role's tools are Cage's, never the model's or the page's.
	for _, tool := range accounts.RoleTools {
		if !m.forRole(tool) {
			t.Errorf("%s is not reserved for the role", tool)
		}
	}
	if m.forRole("open_example") {
		t.Error("an ordinary tool is reserved")
	}
	if !m.EngineSatisfied("0.2.2") || m.EngineSatisfied("0.2.1") {
		t.Error("accounts must need 0.2.2")
	}
	// A CLI application with its own sign-in command, and a desktop
	// application of the plugin itself, are both valid.
	if _, err := parseManifest(accountsManifest(t, func(m map[string]any) {
		entry := accountsEntry(m)
		delete(entry, "desktopApp")
		entry["cli"] = map[string]any{"command": []any{"example-cli"}}
		entry["login"] = map[string]any{"kind": "cli", "command": []any{"/usr/bin/example-cli", "login"}}
		entry["command"] = "ex"
		entry["searchClient"] = map[string]any{
			"mcpConfig": map[string]any{"format": "toml", "file": "~/.example/config.toml", "table": "mcp_servers"},
			"route":     map[string]any{"instructions": "~/.example/AGENTS.md", "disableTools": map[string]any{"format": "toml", "file": "~/.example/config.toml", "key": []any{"tools", "web_search"}, "value": false}},
		}
	})); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsManifestRefusals(t *testing.T) {
	cases := map[string]struct {
		edit func(m map[string]any)
		want string
	}{
		"no role": {func(m map[string]any) { delete(m, "roles") }, `needs roles`},
		"role without accounts": {func(m map[string]any) {
			delete(m["contributes"].(map[string]any), "accounts")
		}, "needs contributes.accounts"},
		"host plugin": {func(m map[string]any) { m["kind"] = "host" }, "run in the environment"},
		"old engine":  {func(m map[string]any) { m["engines"] = map[string]any{"cage": ">=0.2.1"} }, "at least 0.2.2"},
		"no search client": {func(m map[string]any) {
			delete(accountsEntry(m), "searchClient")
		}, "searchClient is required"},
		"no instructions": {func(m map[string]any) {
			accountsEntry(m)["searchClient"].(map[string]any)["route"] = map[string]any{}
		}, "route.instructions"},
		"reserved command": {func(m map[string]any) { accountsEntry(m)["command"] = "account" }, "a command the application has"},
		"reserved app":     {func(m map[string]any) { accountsEntry(m)["app"] = "login" }, "give another command"},
		"own app missing":  {func(m map[string]any) { accountsEntry(m)["desktopApp"] = "nothing" }, "not one of this plugin's desktopApps"},
		"bad app ref":      {func(m map[string]any) { accountsEntry(m)["desktopApp"] = "a/b/c" }, "desktopApp must be"},
		"nothing to open": {func(m map[string]any) {
			delete(accountsEntry(m), "desktopApp")
		}, "name a desktopApp, a cli"},
		"desktop login without app": {func(m map[string]any) {
			entry := accountsEntry(m)
			delete(entry, "desktopApp")
			entry["cli"] = map[string]any{"command": []any{"example"}}
		}, "desktop sign-in needs a desktopApp"},
		"cli login without command": {func(m map[string]any) {
			accountsEntry(m)["login"] = map[string]any{"kind": "cli"}
		}, "login.command is missing"},
		"unknown login": {func(m map[string]any) { accountsEntry(m)["login"] = map[string]any{"kind": "browser"} }, "login.kind"},
		"program outside usr": {func(m map[string]any) {
			accountsEntry(m)["cli"] = map[string]any{"command": []any{"/home/me/bin/example"}}
		}, "under /usr or /opt"},
		"relative program": {func(m map[string]any) {
			accountsEntry(m)["cli"] = map[string]any{"command": []any{"../example"}}
		}, "under /usr or /opt"},
		"absolute shared path": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "/etc/example", "kind": "file"}}}
		}, "written ~/"},
		"escaping shared path": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "~/../other", "kind": "file"}}}
		}, "written ~/"},
		"keyring shared": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "~/.local/share/keyrings", "kind": "dir"}}}
		}, "not one the application keeps"},
		"folder holding cage's": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"passthrough": []any{"~/.config"}}
		}, "not one the application keeps"},
		"claude shared": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"passthrough": []any{"~/.claude"}}
		}, "not one the application keeps"},
		"overlapping paths": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{
				"shared":      []any{map[string]any{"path": "~/.example", "kind": "dir"}},
				"passthrough": []any{"~/.example/cache"},
			}
		}, "overlaps"},
		"shared ssh": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "~/.ssh/config", "kind": "file"}}}
		}, "overlaps"},
		"bad shared kind": {func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "~/.example/a", "kind": "link"}}}
		}, "kind must be file or dir"},
		"other variable": {func(m map[string]any) {
			accountsEntry(m)["launch"] = map[string]any{"args": []any{"--data=${HOME}/x"}}
		}, "the only variable"},
		"reserved env": {func(m map[string]any) {
			accountsEntry(m)["launch"] = map[string]any{"env": map[string]any{"HOME": "${ACCOUNT_HOME}"}}
		}, "launch env"},
		"xdg env": {func(m map[string]any) {
			accountsEntry(m)["launch"] = map[string]any{"env": map[string]any{"XDG_CONFIG_HOME": "${ACCOUNT_HOME}"}}
		}, "launch env"},
		"unknown quota kind": {func(m map[string]any) { accountsEntry(m)["quota"] = map[string]any{"kinds": []any{"credits"}} }, "quota kind"},
		"unknown extension":  {func(m map[string]any) { accountsEntry(m)["extensions"] = []any{"rotate"} }, "extension"},
		"toml with key": {func(m map[string]any) {
			accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"] = map[string]any{"format": "toml", "file": "~/.example/c.toml", "key": []any{"a"}}
		}, "servers table"},
		"json without key": {func(m map[string]any) {
			accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"] = map[string]any{"format": "json", "file": "~/.example/c.json"}
		}, "by key"},
		"object switch value": {func(m map[string]any) {
			accountsEntry(m)["searchClient"].(map[string]any)["route"].(map[string]any)["disableTools"].(map[string]any)["value"] = map[string]any{"a": 1}
		}, "value must be"},
		"two servers": {func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["mcpServers"] = append(c["mcpServers"].([]any), map[string]any{"id": "other", "command": []any{"x"}})
		}, "one mcpServers program"},
		"repeated app": {func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["accounts"] = append(c["accounts"].([]any), c["accounts"].([]any)[0])
		}, "repeated"},
		"declared without the role tools": {func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["mcpServers"].([]any)[0].(map[string]any)["tools"] = []any{
				map[string]any{"name": accounts.ToolIdentity, "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": accounts.ToolQuota, "inputSchema": map[string]any{"type": "object"}},
			}
		}, "account_token_stats"},
		"search role in the environment": {func(m map[string]any) { m["roles"] = []any{"accounts", "search"} }, `role "search" is for plugins that run on this computer`},
		"unknown field":                  {func(m map[string]any) { accountsEntry(m)["rotate"] = true }, "unknown field"},
		"fallback files on an old engine": {func(m map[string]any) {
			accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"].(map[string]any)["fallbackFiles"] = []any{"~/.example/old/mcp.json"}
		}, "at least 0.2.9"},
		"fallback file outside the home": {func(m map[string]any) {
			m["engines"] = map[string]any{"cage": ">=0.2.9"}
			accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"].(map[string]any)["fallbackFiles"] = []any{"/etc/mcp.json"}
		}, "fallbackFiles"},
		"fallback file repeating file": {func(m map[string]any) {
			m["engines"] = map[string]any{"cage": ">=0.2.9"}
			accountsEntry(m)["searchClient"].(map[string]any)["mcpConfig"].(map[string]any)["fallbackFiles"] = []any{"~/.example/mcp.json"}
		}, "fallbackFiles"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseManifest(accountsManifest(t, c.edit))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
		})
	}
}

func TestDraftWithAccountsGetsTheirEngine(t *testing.T) {
	data := []byte(`{
		"name": "example-accounts",
		"version": "1.0.0",
		"description": "Keeps several accounts of an example application.",
		"target": "workspace",
		"permissions": [],
		"roles": ["accounts"],
		"contributes": {
			"mcpServers": [{"id": "adapter", "command": ["python3", "server.py"]}],
			"accounts": [{
				"app": "example", "title": "Example", "desktopApp": "example-app/example",
				"login": {"kind": "desktop"},
				"searchClient": {"mcpConfig": {"format": "json", "file": "~/.example/mcp.json", "key": ["mcpServers"]}, "route": {"instructions": "~/.example/RULES.md"}}
			}]
		}
	}`)
	draft, err := ParseDraftManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	manifest, raw, err := TranslateDraftManifest(draft, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Engines.Cage != ">=0.2.2" || !manifest.HasRole(accounts.Role) || !strings.Contains(string(raw), `"roles"`) {
		t.Fatalf("translated = %s", raw)
	}
	// Installed on this computer instead, it is refused.
	if _, _, err := TranslateDraftManifest(draft, KindHost, ""); err == nil || !strings.Contains(err.Error(), "run in the environment") {
		t.Fatalf("host error = %v", err)
	}
	// A draft cannot take the search role.
	if _, err := ParseDraftManifest([]byte(strings.Replace(string(data), `"roles": ["accounts"]`, `"roles": ["search"]`, 1))); err == nil {
		t.Fatal("search role accepted in a draft")
	}
}

func TestSearchRoleStillNeedsAHostPlugin(t *testing.T) {
	_, err := parseManifest([]byte(`{"name":"finder","version":"1.0.0","description":"Finds.","engines":{"cage":">=0.2.0"},"kind":"guest","permissions":[],"roles":["search"],"contributes":{"mcpServers":[{"id":"finder","command":["finder"]}]}}`))
	if err == nil || !strings.Contains(err.Error(), "run on this computer") {
		t.Fatalf("error = %v", err)
	}
	host, err := parseManifest([]byte(`{"name":"finder","version":"1.0.0","description":"Finds.","engines":{"cage":">=0.2.0"},"kind":"host","permissions":[],"roles":["search"],"contributes":{"mcpServers":[{"id":"finder","command":["finder"]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	// Roles count toward the version the plugin needs.
	if host.EngineSatisfied("0.2.1") {
		t.Error("roles must need 0.2.2")
	}
}

// The scaffold makes an account adapter draft that both the draft's own
// checks and the app accept, and both refuse the same mistakes.
func TestCagePluginScaffoldsAnAccountsAdapter(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	installRoot := t.TempDir()
	if _, err := InstallDefaultPlugin("cage-plugin", installRoot); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(installRoot, "cage-plugin")
	drafts, submissions := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, filepath.Join(dir, "server.py"))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "PLUGIN_DRAFTS_DIR="+drafts, "PLUGIN_SUBMISSIONS_DIR="+submissions)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	listed, _ := session.ListTools(ctx, nil)
	for _, tool := range listed.Tools {
		if field, word, found := CheckWordingField(tool); found {
			t.Fatalf("tool %s, %s: %q", tool.Name, field, word)
		}
	}
	if guide, _ := call("plugin_get_guide", map[string]any{"topic": "accounts"}); !strings.Contains(guide, "searchClient") || !strings.Contains(guide, "account_quota") {
		t.Fatalf("guide %s", guide)
	} else if word, found := CheckTextWording(guide); found {
		t.Fatalf("guide mentions %q", word)
	}
	if guide, _ := call("plugin_get_guide", map[string]any{}); !strings.Contains(guide, "`accounts` topic") {
		t.Fatalf("the overview does not point at the accounts topic")
	}
	if out, isErr := call("plugin_scaffold", map[string]any{"name": "example-accounts", "template": "accounts-adapter", "desktop_app": "example-app/example"}); isErr {
		t.Fatal(out)
	}
	out, isErr := call("plugin_validate", map[string]any{"name": "example-accounts"})
	if isErr || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("validate: %s", out)
	}
	if out, isErr := call("plugin_submit_draft", map[string]any{"name": "example-accounts"}); isErr {
		t.Fatal(out)
	}
	manifest, raw, err := ValidateDraftDir(filepath.Join(submissions, "example-accounts", "files"), "example-accounts", "", "")
	if err != nil {
		t.Fatal(err)
	}
	apps := manifest.Accounts()
	if manifest.Kind != KindGuest || !manifest.HasRole(accounts.Role) || manifest.Engines.Cage != ">=0.2.2" || len(apps) != 1 ||
		apps[0].App != "example" || apps[0].DesktopApp != "example-app/example" || apps[0].Login.Kind != LoginDesktop || apps[0].SearchClient == nil {
		t.Fatalf("translated %s", raw)
	}

	file := filepath.Join(drafts, "example-accounts", "extension.json")
	original, _ := os.ReadFile(file)
	for name, edit := range map[string]func(m map[string]any){
		"no search client": func(m map[string]any) { delete(accountsEntry(m), "searchClient") },
		"no role":          func(m map[string]any) { delete(m, "roles") },
		"local target":     func(m map[string]any) { m["target"] = "local" },
		"reserved command": func(m map[string]any) { accountsEntry(m)["command"] = "login" },
		"keyring shared": func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"shared": []any{map[string]any{"path": "~/.local/share/keyrings", "kind": "dir"}}}
		},
		"overlap": func(m map[string]any) {
			accountsEntry(m)["home"] = map[string]any{"passthrough": []any{"~/.ssh/known_hosts"}}
		},
		"other variable": func(m map[string]any) {
			accountsEntry(m)["launch"] = map[string]any{"env": map[string]any{"EXAMPLE": "${HOME}"}}
		},
		"undeclared quota tool": func(m map[string]any) {
			server := m["contributes"].(map[string]any)["mcpServers"].([]any)[0].(map[string]any)
			server["tools"] = server["tools"].([]any)[:1]
		},
	} {
		var m map[string]any
		if err := json.Unmarshal(original, &m); err != nil {
			t.Fatal(err)
		}
		edit(m)
		data, _ := json.Marshal(m)
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if out, _ := call("plugin_validate", map[string]any{"name": "example-accounts"}); !strings.Contains(out, `"ok": false`) {
			t.Errorf("%s: the draft's checks accepted it: %s", name, out)
		}
		draft, err := ParseDraftManifest(data)
		if err == nil {
			_, _, err = TranslateDraftManifest(draft, "", "")
		}
		if err == nil {
			t.Errorf("%s: the app accepted it", name)
		}
	}
	// A server that does not offer a required tool is refused by the live
	// check even without a declaration.
	var m map[string]any
	_ = json.Unmarshal(original, &m)
	delete(m["contributes"].(map[string]any)["mcpServers"].([]any)[0].(map[string]any), "tools")
	data, _ := json.Marshal(m)
	_ = os.WriteFile(file, data, 0o644)
	server := filepath.Join(drafts, "example-accounts", "server.py")
	code, _ := os.ReadFile(server)
	broken := strings.Replace(string(code), `"name": "account_quota"`, `"name": "account_usage"`, 1)
	if broken == string(code) {
		t.Fatal("template changed")
	}
	_ = os.WriteFile(server, []byte(broken), 0o755)
	if out, _ := call("plugin_validate", map[string]any{"name": "example-accounts"}); !strings.Contains(out, "does not offer account_quota") {
		t.Fatalf("missing tool accepted: %s", out)
	}
}

// The documented Antigravity example stays a valid account adapter.
func TestAntigravityExampleManifest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "antigravity-accounts", ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	apps := m.Accounts()
	if len(apps) != 1 || apps[0].App != "antigravity" || apps[0].DesktopApp != "antigravity-app/antigravity" || apps[0].SearchClient == nil || len(m.Contributes.DesktopApps) != 0 {
		t.Fatalf("example: %+v", apps)
	}
	for _, tool := range *m.Contributes.MCPServers[0].Tools {
		if word, found := CheckTextWording(tool.Description); found {
			t.Fatalf("%s mentions %q", tool.Name, word)
		}
	}
}
