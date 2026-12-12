package hostbridge

import (
	"strings"
	"testing"
)

func TestCLIAppsManifest(t *testing.T) {
	if len((Manifest{}).CLIApps()) != 0 {
		t.Fatal("a legacy declaration cannot supply a CLI")
	}
	legacy, err := parseManifest([]byte(`{"name":"legacy","version":"1","description":"Legacy","permissions":[],"command":["helper"]}`))
	if err != nil || len(legacy.CLIApps()) != 0 {
		t.Fatalf("legacy manifest: %+v %v", legacy, err)
	}
	raw := `{"name":"terminal-tools","version":"1.0.0","description":"Terminal programs.","engines":{"cage":">=0.2.14"},"kind":"guest","permissions":[],"contributes":{"cliApps":[{"app":"example","title":"Example","npm":"@example/tool@1.2.3","command":["ex","--mode","interactive"],"resume":["--continue"]},{"app":"other","title":"Other","command":["/opt/other/tool"]}]}}`
	m, err := parseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.EngineSatisfied("0.2.13") || !m.EngineSatisfied("0.2.14") || len(m.Contributes.CLIApps) != 2 ||
		m.Contributes.CLIApps[0].Resume[0] != "--continue" || m.Contributes.CLIApps[1].NPM != "" || len(m.ServerCommand()) != 0 {
		t.Fatalf("unexpected declaration: %+v", m.Contributes)
	}
	for _, pair := range [][2]string{
		{"0.2.14", "0.2.13"}, {"guest", "host"}, {"other", "example"}, {"other", "claude"},
		{"other", "help"}, {"@example/tool@1.2.3", "https://example.org/cli.js"}, {"@example/tool@1.2.3", "--version"},
		{"@example/tool@1.2.3", "tool@latest"}, {"@example/tool@1.2.3", "tool@1.0.0;cmd"},
		{`"ex"`, `"/opt/example"`}, {`"ex"`, `"../ex"`}, {"--continue", "a\\nb"}, {"/opt/other/tool", "/tmp/other"},
	} {
		if _, err := parseManifest([]byte(strings.Replace(raw, pair[0], pair[1], 1))); err == nil {
			t.Errorf("accepted %s in place of %s", pair[1], pair[0])
		}
	}
}
