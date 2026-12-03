package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// The first registration of a version is recorded, so the log says once,
// after an install or an upgrade, which clients it covered; repairs are
// read from the program's report line and the rest of its output ignored.
func TestFirstRegistrationOfAVersionIsRecorded(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(s.profile, hostToolsVersionFile)
	output := "noise\nCAGE_CLIENT_REPAIRS [{\"file\":\"~/.gemini/config/mcp_config.json\",\"client\":\"antigravity\",\"reason\":\"empty-file\"}]\n"
	s.logClientRepairs(output, []hostbridge.SearchClientSpec{{App: "antigravity"}})
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) != version.Version {
		t.Fatalf("version record = %q, %v", data, err)
	}
	// An earlier version's record is replaced on the next registration.
	if err := os.WriteFile(path, []byte("0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.logClientRepairs("", nil)
	if data, _ := os.ReadFile(path); strings.TrimSpace(string(data)) != version.Version {
		t.Fatalf("version record after an upgrade = %q", data)
	}
}
