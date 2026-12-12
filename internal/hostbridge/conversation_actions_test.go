package hostbridge

import (
	"strings"
	"testing"
)

func TestConversationActionManifest(t *testing.T) {
	const action = `{"id":"branch","title":"Branch","confirm":"Create branch?","input":"Name"}`
	const resume = `"resume","{id}"`
	raw := strings.Replace(string(mobileManifest(`"conversations":[{"app":"demo","sources":[{"id":"cli","kind":"cli","actions":[`+action+`],"continue":{"terminal":[`+resume+`]}}]}]`, `"roles":["conversations"],`)), "0.2.13", "0.2.15", 1)
	m, err := parseManifest([]byte(raw))
	if err != nil || m.requiredEngineFloor() != conversationActionsSince || !m.forRole("conversation_action") {
		t.Fatalf("expected a 0.2.15 extension with a reserved role tool: %v", err)
	}
	source := m.Conversations()[0].Sources[0]
	if !source.Continue.ExactTerminal() || len(source.Actions) != 1 || source.Actions[0].ID != "branch" {
		t.Fatal(source)
	}
	for _, tc := range [][2]string{
		{"0.2.15", "0.2.14"}, {action, action + "," + action}, {"Create branch?", "  "},
		{`"input":"Name"`, `"tool":"unsafe"`}, {"Name", strings.Repeat("x", 81)},
		{resume, `"resume","--last"`}, {resume, `"resume","--id={id}"`},
		{resume, `"resume","{id}","{id}"`}, {resume, `"resume","{id}","key={id}"`},
	} {
		if _, err := parseManifest([]byte(strings.Replace(raw, tc[0], tc[1], 1))); err == nil {
			t.Errorf("accepted %q", tc[1])
		}
	}
}
