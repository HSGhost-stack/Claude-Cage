package workbench

import (
	"encoding/json"
	"testing"
)

func TestNativeSessionRowsPreserveProtocol(t *testing.T) {
	rows := nativeSessionRows([]mobileSummary{
		{ID: "old", Source: "cli", Running: true, ClaudeDesktop: true},
		{ID: "other", Source: "desktop", Running: true},
		{ID: "ended", Source: "desktop"},
	}, "sample")
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	for i, want := range []any{"desktop", "cli", nil} {
		view := records[i]
		if view["agent"] != nil || view["agent_id"] != "sample" || view["running_source"] != want || view["id"] != rows[i].ID || view["source"] != rows[i].Source {
			t.Fatalf("history row %v", view)
		}
	}
	if records[0]["claude_desktop"] != true {
		t.Fatal("lost legacy owner")
	}
	s := &Server{profile: t.TempDir()}
	provider := claudeAgentInfo()
	reader := s.mobileConversationAgents()[0]
	app := s.mobileApps()[0]
	if !reader.Builtin || !app.Builtin || reader.ID != provider.ID || reader.Title != provider.Title || app.ID != provider.ID || app.Title != provider.DesktopTitle {
		t.Fatal("registry and native session routes disagree")
	}
}
