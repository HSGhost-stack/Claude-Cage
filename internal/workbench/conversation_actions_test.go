package workbench

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Called by TestConversationReaderRoundTrip with its temporary MCP reader.
func exerciseConversationActions(t *testing.T, s *Server, project string) {
	t.Helper()
	const uuid = "ecfdce29-b4f8-4805-85f1-f53e36ed7f50"
	for _, route := range []string{"/api/conversation-agents", "/api/mobile/agents"} {
		w := request(s, http.MethodGet, route, "", "", true)
		var reply struct{ Agents []mobileConversationAgent }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Agents) != 2 {
			t.Fatalf("catalog %d %s", w.Code, w.Body.String())
		}
		reader := reply.Agents[1]
		if len(reader.Sources) != 2 || reader.Sources[0].Provider != "reader" || len(reader.Sources[0].Actions) != 1 || len(reader.Sources[1].Actions) != 1 {
			t.Fatalf("missing action or provider: %+v", reader)
		}
		input := conversationActionRequest{Workspace: project, Source: "desktop", Provider: "reader",
			Action: reader.Sources[0].Actions[0], Confirm: true, Input: "Feature", RequestID: uuid}
		action := func(target string, in conversationActionRequest, want int) {
			t.Helper()
			raw, _ := json.Marshal(in)
			path := "/api"
			if route == "/api/mobile/agents" {
				path += "/mobile"
			}
			resp := request(s, http.MethodPost, path+"/conversations/reader/"+target+"/action", s.origin, string(raw), true)
			if resp.Code != want || want == 200 && !strings.Contains(resp.Body.String(), uuid) {
				t.Fatalf("action %s %+v: %d %s (expected %d)", target, in, resp.Code, resp.Body.String(), want)
			}
		}
		const selected = "default/selected"
		action(selected, input, 200)
		action("default/new", input, 400)
		action("other/selected", input, 404)
		action("default/missing", input, 409)
		bad := input
		bad.Confirm = false
		action(selected, bad, 400)
		bad = input
		bad.Input = ""
		action(selected, bad, 400)
		bad = input
		bad.Action.Confirm = "Stale?"
		action(selected, bad, 409)
		bad = input
		bad.Provider = "former"
		action(selected, bad, 409)
		bad = input
		bad.Workspace = "/ungranted"
		action(selected, bad, 409)
		bad = input
		bad.Source = "term"
		action(selected, bad, 409)
		bad.Action = reader.Sources[1].Actions[0]
		bad.Input = ""
		action(selected, bad, 409)
		action("default/running", bad, 409)
	}
	stopped := conversationApp{plugin: "reader"}
	if len(offeredConversationActions(stopped, hostbridge.ConversationSource{Actions: []hostbridge.ConversationAction{{ID: "x"}}})) > 0 {
		t.Fatal("offered actions without a running adapter")
	}
}
