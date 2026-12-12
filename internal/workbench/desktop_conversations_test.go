package workbench

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestDesktopConversationCatalogAndAccess(t *testing.T) {
	s := testServer(t)
	if err := writePrivate(s.hiddenSourcesPath(), map[string]any{"hidden": []string{"claude:cli"}}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/conversation-agents"
	w := request(s, "GET", path, "", "", true)
	var catalog struct {
		Agents []mobileConversationAgent `json:"agents"`
		Hidden []string                  `json:"hidden"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Hidden != nil ||
		len(catalog.Agents) != 1 || !catalog.Agents[0].Builtin || len(catalog.Agents[0].Sources) != 2 {
		t.Fatalf("desktop catalog: %d %s", w.Code, w.Body.String())
	}
	w = request(s, "GET", "/api/mobile/agents", "", "", true)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || len(catalog.Hidden) != 1 {
		t.Fatalf("phone catalog: %d %s", w.Code, w.Body.String())
	}
	for _, route := range []string{path, "/api/conversations", "/api/conversations/not-installed/default/abc"} {
		if w := request(s, "GET", route, "", "", false); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s: %d", route, w.Code)
		}
	}
	if w := request(s, "GET", "/api/conversations?workspace=/unavailable", "", "", true); w.Code != http.StatusForbidden {
		t.Fatalf("unavailable project: %d", w.Code)
	}
	for _, action := range []string{"send", "stop", "respond", "terminal"} {
		route := "/api/conversations/not-installed/default/abc/" + action
		if w := request(s, "POST", route, s.origin, "{}", true); w.Code != http.StatusNotFound {
			t.Fatalf("invalid target %s: %d", route, w.Code)
		}
	}
	s.account.lock()
	if w := request(s, "GET", path, "", "", true); w.Code != http.StatusLocked {
		t.Fatalf("locked catalog: %d", w.Code)
	}
}
