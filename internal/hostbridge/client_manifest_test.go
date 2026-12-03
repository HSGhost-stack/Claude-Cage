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
