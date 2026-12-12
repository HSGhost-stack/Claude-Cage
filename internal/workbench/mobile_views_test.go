package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cliconversation"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// withVersion runs the test as the Cage version that reads mobile views.
func withVersion(t *testing.T, v string) {
	previous := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = previous })
}

func TestMobileViewsListAndConfineFiles(t *testing.T) {
	withVersion(t, "0.2.13")
	s := &Server{profile: t.TempDir(), token: "test-token-test-token-test-token-0123", origin: "http://localhost:1234"}
	dir := filepath.Join(s.hostPluginDir(), "status")
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(hostbridge.ManifestFile, `{"name":"status","version":"1","description":"A plugin.","permissions":[],"engines":{"cage":">=0.2.13"},"kind":"guest",
		"contributes":{"mcpServers":[{"id":"adapter","command":["python3","server.py"]}],"mobileViews":[
		{"id":"cpu","title":"CPU","kind":"card","entry":"phone/card.html","height":100,"icon":"icon.svg"},
		{"id":"restart","title":"Restart","kind":"action","server":"adapter","tool":"restart","confirm":"Restart?"}]}}`)
	write("phone/card.html", "<p>card</p>")
	write("phone/app.js", "1")
	write("secret.txt", "outside")
	write("icon.svg", "<svg/>")
	views := s.mobileViewsOf()
	if len(views) != 2 || views[0].Kind != "card" || views[0].Entry != "card.html" || !views[0].Icon || views[1].Kind != "action" || views[1].Confirm != "Restart?" {
		t.Fatalf("views %+v", views)
	}
	_, view, ok := s.mobileView("status", "cpu")
	if !ok {
		t.Fatal("view not found")
	}
	if data, err := s.pluginFile("status", "phone/app.js"); err != nil || string(data) != "1" {
		t.Fatalf("file: %q %v", data, err)
	}
	for _, name := range []string{"../status/secret.txt", "/etc/passwd", "phone/../../x", ""} {
		if _, err := s.pluginFile("status", name); err == nil {
			t.Errorf("served %q", name)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(dir, "phone", "link.js")); err == nil {
		if _, err := s.pluginFile("status", "phone/link.js"); err == nil {
			t.Error("followed a link out of the page's folder")
		}
	}
	if view.Entry != "phone/card.html" {
		t.Fatalf("entry %s", view.Entry)
	}
}

func TestTranscriptViewBoundsAdapterAnswers(t *testing.T) {
	c := conversationApp{app: hostbridge.ConversationsApp{App: "codex", Sources: []hostbridge.ConversationSource{
		{ID: "cli", Kind: "cli", Continue: &hostbridge.ConversationContinue{Send: true}}, {ID: "desktop", Kind: "desktop"}}}}
	big := strings.Repeat("x", mobileReplyLimit+10)
	view := transcriptView(c, "default", "abc", adapterTranscript{Source: "cli", Title: " Fix it ", Turns: []adapterTurn{
		{Prompt: "hi", Text: big, Status: "weird", Tools: []cliconversation.ToolActivity{{Name: "shell", Detail: "ls", Status: "completed"}}},
		{ID: "t2", Prompt: "again", Status: "running"},
	}})
	if view.Title != "Fix it" || view.Kind != "cli" || len(view.Turns) != 2 || view.Turns[0].ID != "turn-0" || view.Turns[0].Status != "completed" ||
		len(view.Turns[0].Text) != mobileReplyLimit || !view.Turns[0].Truncated || !view.Active || !view.CanSend {
		t.Fatalf("view %+v", view)
	}
	// A running conversation or a source that cannot send takes no message.
	if transcriptView(c, "default", "abc", adapterTranscript{Source: "cli", Running: true}).CanSend ||
		transcriptView(c, "default", "abc", adapterTranscript{Source: "desktop"}).CanSend {
		t.Fatal("can_send")
	}
	// History over the limit drops its oldest turns.
	many := adapterTranscript{Source: "cli"}
	for range 10 {
		many.Turns = append(many.Turns, adapterTurn{Prompt: "p", Text: strings.Repeat("y", 100<<10)})
	}
	if bounded := transcriptView(c, "default", "abc", many); len(bounded.Turns) >= 10 || !bounded.HistoryTruncated {
		t.Fatalf("history %d turns, truncated %v", len(bounded.Turns), bounded.HistoryTruncated)
	}
}

func TestMobileProgressAndDisconnectedDesktop(t *testing.T) {
	c := conversationApp{app: hostbridge.ConversationsApp{App: "demo", Sources: []hostbridge.ConversationSource{
		{ID: "desktop", Kind: "desktop", Continue: &hostbridge.ConversationContinue{Send: true, Desktop: true}},
	}}}
	stop := false
	answer := adapterTranscript{Source: "desktop", CanStop: &stop, Notice: "offline",
		Turns: []adapterTurn{{Progress: strings.Repeat("p", mobilePromptLimit+1), Text: "answer"}}}
	view := transcriptView(c, "work", "id", answer)
	if view.Notice != "offline" || view.CanSend || view.CanStop == nil || *view.CanStop ||
		!view.Turns[0].Truncated || len(view.Turns[0].Progress) != mobilePromptLimit || view.Turns[0].Text != "answer" {
		t.Fatal("offline desktop did not preserve bounded progress and answer")
	}
	answer.Notice = ""
	if !transcriptView(c, "work", "id", answer).CanSend {
		t.Fatal("reconnected desktop cannot send")
	}
}
