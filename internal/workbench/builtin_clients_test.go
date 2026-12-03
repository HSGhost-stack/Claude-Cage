package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Cage's own declarations pass the checks a plugin's would.
func TestBuiltinClientDeclarations(t *testing.T) {
	clients := builtinClients()
	if len(clients) != 2 || clients[0].App != "antigravity" || clients[1].App != "codex" {
		t.Fatalf("built-in clients: %+v", clients)
	}
	if got := clients[0].MCPConfig; got.File != "~/.gemini/config/mcp_config.json" || len(got.FallbackFiles) != 1 || got.FallbackFiles[0] != "~/.gemini/antigravity/mcp_config.json" {
		t.Fatalf("antigravity: %+v", got)
	}
	if got := clients[1].MCPConfig; got.Format != "toml" || got.File != "~/.codex/config.toml" || got.Table != "mcp_servers" {
		t.Fatalf("codex: %+v", got)
	}
}

// A plugin's declaration of an application replaces Cage's whole, and Cage's
// stands for every other application; with no plugin, Cage's are all there.
func TestPluginClientDeclarationReplacesBuiltin(t *testing.T) {
	s := testServer(t)
	builtin := s.declaredSearchClients()
	if len(builtin) != 2 || builtin[0].App != "antigravity" || builtin[0].Always ||
		builtin[0].DesktopRecord != desktopAppRecord("antigravity-app", "antigravity") || builtin[1].DesktopRecord != desktopAppRecord("codex-app", "codex") {
		t.Fatalf("without plugins: %+v", builtin)
	}
	dir := filepath.Join(s.hostPluginDir(), "codex-next")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"codex-next","version":"1.0.0","description":"A newer Codex.","engines":{"cage":">=0.2.9"},"kind":"guest","permissions":[],
		"contributes":{"desktopApps":[{"id":"codex","title":"Codex",
		"source":{"type":"apt","repository":"https://downloads.example.com/apt","suite":"stable","components":["main"],
		"key":"https://downloads.example.com/key.asc","fingerprint":"31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE","package":"codex"},
		"command":["/usr/bin/codex"]}],
		"clients":[{"app":"codex","desktopApp":"codex","mcpConfig":{"format":"toml","file":"~/.codex-next/config.toml","table":"mcp_servers"},"route":{"instructions":"~/.codex-next/AGENTS.md"}}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	clients := s.declaredSearchClients()
	if len(clients) != 2 || clients[0].App != "codex" || clients[0].MCPConfig.File != "~/.codex-next/config.toml" ||
		clients[0].DesktopRecord != desktopAppRecord("codex-next", "codex") || clients[0].Always || clients[1].App != "antigravity" {
		t.Fatalf("with a plugin declaring codex: %+v", clients)
	}
}
