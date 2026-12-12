package workbench

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestMobileConversationCapabilities(t *testing.T) {
	s := testServer(t)
	response := request(s, "GET", "/api/mobile/agents", "", "", true)
	var directory struct {
		Capabilities []string `json:"capabilities"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &directory) != nil {
		t.Fatalf("agent catalog: %d %s", response.Code, response.Body.String())
	}
	for _, feature := range []string{"conversation.views", "conversation.management", "conversation.handoff", "conversation.route-tilde", "conversation.actions"} {
		if !slices.Contains(directory.Capabilities, feature) {
			t.Errorf("missing capability %q", feature)
		}
	}
}

func TestMobileConversationRestoreWithColon(t *testing.T) {
	s, _, workspace := metadataFixture(t)
	row := conversationArchive{Agent: "reader", Account: "default", ID: "thread:1:2", Source: "app", Workspace: workspace}
	key := conversationPrefKey(row.Agent, row.Account, row.ID)
	archive := map[string]conversationPreference{key: {Archived: true, Snapshot: &row, Pinned: true}}
	if err := writePrivate(s.conversationPreferencePath(), archive); err != nil {
		t.Fatal(err)
	}
	const route = "/api/mobile/conversations/reader/default/thread~1~2/restore"
	response := request(s, "POST", route, s.origin, "{}", true)
	if response.Code != 200 {
		t.Fatalf("restore: %d %s", response.Code, response.Body.String())
	}
	prefs, err := s.conversationPreferences()
	if err != nil || prefs[key].Archived || !prefs[key].Pinned || len(prefs) != 1 {
		t.Errorf("wrong ID after restore: %v %v", prefs, err)
	}
}
