package workbench

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// marketServer serves one plugin, notes, at whatever version and
// permissions are set, and lists it in s's market.
func marketServer(t *testing.T, s *Server) func(version, permissions string) {
	t.Helper()
	var served []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served) }))
	t.Cleanup(server.Close)
	previous := hostbridge.CommunityMarket
	hostbridge.CommunityMarket = hostbridge.Market{IndexURL: server.URL + "/index.json", ArchivePrefix: server.URL + "/dist/"}
	t.Cleanup(func() { hostbridge.CommunityMarket = previous })
	return func(version, permissions string) {
		body := `{"name":"notes","version":"` + version + `","description":"Notes.","kind":"host","permissions":[` + permissions + `],"command":["python3","server.py"]}`
		var packed bytes.Buffer
		compressed := gzip.NewWriter(&packed)
		archive := tar.NewWriter(compressed)
		_ = archive.WriteHeader(&tar.Header{Name: "notes/plugin.json", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		_, _ = archive.Write([]byte(body))
		_ = archive.Close()
		_ = compressed.Close()
		served = packed.Bytes()
		digest := sha256.Sum256(served)
		perms := []string{}
		if permissions != "" {
			perms = strings.Split(strings.ReplaceAll(permissions, `"`, ""), ",")
		}
		s.hostMarket.fetched = time.Now()
		s.hostMarket.entries = []hostbridge.MarketEntry{{Name: "notes", Version: version, Kind: hostbridge.KindHost, Permissions: perms,
			Archive: server.URL + "/dist/notes-" + version + ".tar.gz", SHA256: hex.EncodeToString(digest[:]), Bytes: int64(len(served))}}
	}
}

func TestMarketUpgradeKeepsGrantsByTheSameRule(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	publish := marketServer(t, s)
	publish("1.0.0", "")
	if _, err := s.installFromMarket(context.Background(), "notes", false); err != nil {
		t.Fatal(err)
	}
	if err := s.setHostPluginAlways("notes", "", true); err != nil {
		t.Fatal(err)
	}
	publish("1.1.0", "")
	if _, err := s.installFromMarket(context.Background(), "notes", true); err != nil {
		t.Fatal(err)
	}
	if !s.hostGrantStore().allowed(hostGrantPlugin+"notes", []string{}) {
		t.Fatal("an update with the same permissions lost always-allow")
	}
	publish("1.2.0", `"files"`)
	if _, err := s.installFromMarket(context.Background(), "notes", true); err != nil {
		t.Fatal(err)
	}
	if len(s.hostGrantStore().pluginGrants("notes")) != 0 {
		t.Fatal("an update that dropped or added a permission kept always-allow")
	}
}

func TestMarketReinstallsAFailedVersionOfTheSameNumber(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	publish := marketServer(t, s)
	publish("1.0.0", "")
	if _, err := s.installFromMarket(context.Background(), "notes", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installFromMarket(context.Background(), "notes", false); err == nil {
		t.Fatal("a working version was replaced without being asked")
	}
	manifest := filepath.Join(s.hostPluginDir(), "notes", hostbridge.ManifestFile)
	if err := os.WriteFile(manifest, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installFromMarket(context.Background(), "notes", false); err != nil {
		t.Fatalf("a failed version was not replaced: %v", err)
	}
	if _, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), "notes")); err != nil {
		t.Fatal(err)
	}
}

func TestPluginPageShowsFailureDevModeAndDeclaration(t *testing.T) {
	s, store, _, failed := draftServer(t)
	writeTestSubmission(t, store, "helper", "workspace", nil, "")
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	failed["helper"] = true
	s.hostToolsRestart()
	view := s.hostToolsView()
	var plugin *hostPluginView
	for i := range view.Plugins {
		if view.Plugins[i].Name == "helper" {
			plugin = &view.Plugins[i]
		}
	}
	if plugin == nil || !plugin.Failed || plugin.Problem == "" {
		t.Fatalf("plugin %+v", plugin)
	}
	if plugin.DevMode == nil || plugin.DevMode.On {
		t.Fatalf("development mode should be offered but off: %+v", plugin.DevMode)
	}
	if servers := plugin.Contributes.MCPServers; len(servers) != 1 || !servers[0].Declared || len(servers[0].DeclaredTools) != 1 || servers[0].DeclaredTools[0] != "helper_run" {
		t.Fatalf("servers %+v", servers)
	}
}

func TestLoadFailuresReadForTheUser(t *testing.T) {
	name, message, ok := pluginLoadFailure(&hostbridge.WordingError{Plugin: "p", Tool: "t", Field: "inputSchema.properties.path.description", Word: "vm"})
	if !ok || name != "p" || !strings.Contains(message, "t") || !strings.Contains(message, "inputSchema.properties.path.description") ||
		!strings.Contains(message, "“vm”") || !strings.Contains(message, "建议") {
		t.Fatalf("%q", message)
	}
	name, message, ok = pluginLoadFailure(&hostbridge.DeclarationError{Plugin: "q", Diffs: []string{"tool a is offered but not declared"}})
	if !ok || name != "q" || !strings.Contains(message, "tool a is offered but not declared") {
		t.Fatalf("%q", message)
	}
	if _, _, ok := pluginLoadFailure(os.ErrNotExist); ok {
		t.Fatal("an unrelated error")
	}
}
