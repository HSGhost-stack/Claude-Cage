package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func decodedOutput(t *testing.T, out mobileTerminalOutput) string {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil || uint64(len(data)) != out.End-out.Start {
		t.Fatalf("output %d-%d: %d bytes, %v", out.Start, out.End, len(data), err)
	}
	return string(data)
}

// awaitOutput waits until the terminal has recorded total bytes.
func awaitOutput(t *testing.T, session *terminalSession, total uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		session.mu.Lock()
		end := session.outputEnd
		session.mu.Unlock()
		if end >= total {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal recorded %d of %d bytes", end, total)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMobileTerminalOutputIsReadInPieces(t *testing.T) {
	session, file := newControlledSession()
	// Let the stand-in process be reaped when the test closes the terminal.
	close(file.waitRelease)
	t.Cleanup(session.close)
	if _, err := file.writer.Write([]byte("hello 你好\r\n")); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, session, 14)

	// The first read answers the latest output and tells the phone to
	// start from a clear screen.
	first := session.outputAfter(0, true, 1<<10)
	if !first.Reset || first.Start != 0 || first.End != 14 || decodedOutput(t, first) != "hello 你好\r\n" || first.Closed {
		t.Fatalf("first: %+v", first)
	}
	// Nothing new: an empty piece at the same position.
	if same := session.outputAfter(first.End, false, 1<<10); same.Reset || same.Start != 14 || same.End != 14 || same.Data != "" {
		t.Fatalf("no news: %+v", same)
	}
	// A piece that stops short never cuts a character in two.
	if piece := session.outputAfter(0, false, 8); decodedOutput(t, piece) != "hello " || piece.End != 6 {
		t.Fatalf("short piece: %+v %q", piece, decodedOutput(t, piece))
	}
	if next := session.outputAfter(6, false, 8); decodedOutput(t, next) != "你好\r\n" || next.End != 14 {
		t.Fatalf("next piece: %+v", next)
	}
	// A position this terminal never reached starts over.
	if far := session.outputAfter(999, false, 1<<10); !far.Reset || far.Start != 0 || far.End != 14 {
		t.Fatalf("a foreign position: %+v", far)
	}

	// A waiting read returns as soon as more is written, not at its limit.
	waited := make(chan time.Duration, 1)
	go func() {
		started := time.Now()
		session.waitOutput(context.Background(), 14, 10*time.Second)
		waited <- time.Since(started)
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := file.writer.Write([]byte("more")); err != nil {
		t.Fatal(err)
	}
	select {
	case took := <-waited:
		if took > 5*time.Second {
			t.Fatalf("the wait ran to its limit: %s", took)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the wait did not see the new output")
	}
	awaitOutput(t, session, 18)
	if next := session.outputAfter(14, false, 1<<10); decodedOutput(t, next) != "more" {
		t.Fatalf("after the wait: %+v", next)
	}
	// With output already past the position there is nothing to wait for.
	started := time.Now()
	session.waitOutput(context.Background(), 14, 10*time.Second)
	if time.Since(started) > time.Second {
		t.Fatal("waited although output was there")
	}
}

func TestMobileAgentTerminalRoutes(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	t.Cleanup(s.terminals.close)
	// One authorized project, as a workbench with an opened folder has.
	workspace, _ := filepath.EvalSymlinks(t.TempDir())
	s.mu.Lock()
	s.preferences.Workspace = workspace
	s.mu.Unlock()
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": workspace}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.projectWorkspace(workspace); err != nil {
		t.Fatalf("the test project is not authorized: %v", err)
	}
	start := func(kind, folder string) (*terminalSession, *controlledTerminal) {
		file := newControlledTerminal()
		close(file.waitRelease)
		session, err := s.terminals.startReplacing(terminalRequest{Agent: "excli", agentAccount: appDefaultID, title: "Example CLI"}, nil, folder, kind, claudeSelection{}, nil,
			func() (terminalPTY, error) { return file, nil })
		if err != nil {
			t.Fatal(err)
		}
		return session, file
	}
	agent, file := start(agentTerminalKind, workspace)
	shell, _ := start("shell", workspace)
	elsewhere, _ := start(agentTerminalKind, "/not/a/project")

	// Without a signed-in session nothing is listed.
	if w := request(s, "GET", "/api/mobile/cli/terminals", "", "", false); w.Code == 200 {
		t.Fatalf("unauthenticated list: %d", w.Code)
	}
	w := request(s, "GET", "/api/mobile/cli/terminals", s.origin, "", true)
	var listing struct {
		Agents    []mobileAgentChoice `json:"agents"`
		Terminals []struct {
			ID, Title, Agent string
			Closed           bool
		} `json:"terminals"`
		Unavailable []mobileUnavailableAgent `json:"unavailable_agents"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &listing) != nil {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	// The desktop-only application is named, without a problem of its
	// own; an agent that can start a terminal is not.
	unavailable := map[string]string{}
	for _, entry := range listing.Unavailable {
		unavailable[entry.ID] = entry.Reason
	}
	if reason, named := unavailable["example"]; !named || reason != "" {
		t.Fatalf("unavailable agents: %+v", listing.Unavailable)
	}
	if _, named := unavailable["excli"]; named {
		t.Fatalf("an agent with a terminal is listed as unavailable: %+v", listing.Unavailable)
	}
	// Only the agent's terminal in an authorized project: not the shell,
	// not the one in a folder that is no project.
	if len(listing.Terminals) != 1 || listing.Terminals[0].ID != agent.id || listing.Terminals[0].Agent != "excli" {
		t.Fatalf("terminals: %+v", listing.Terminals)
	}
	// The agents with a terminal program that can run: the fixture's CLI
	// application, not its desktop-only one.
	var ids []string
	for _, choice := range listing.Agents {
		ids = append(ids, choice.ID)
	}
	if got := strings.Join(ids, ","); !strings.Contains(got, "excli") || strings.Contains(got, "example,") || strings.HasSuffix(got, "example") {
		t.Fatalf("agents: %s", got)
	}

	if _, err := file.writer.Write([]byte("ready> ")); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, agent, 7)
	w = request(s, "GET", "/api/mobile/cli/terminals/"+agent.id, s.origin, "", true)
	var out mobileTerminalOutput
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Reset || decodedOutput(t, out) != "ready> " {
		t.Fatalf("output: %d %s", w.Code, w.Body)
	}
	var rest mobileTerminalOutput
	if w := request(s, "GET", "/api/mobile/cli/terminals/"+agent.id+"?after=3", s.origin, "", true); w.Code != 200 ||
		json.Unmarshal(w.Body.Bytes(), &rest) != nil || rest.Reset || decodedOutput(t, rest) != "dy> " {
		t.Fatalf("output after: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals/"+agent.id+"/input", s.origin, `{"data":"ls\r"}`, true); w.Code != 200 {
		t.Fatalf("input: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals/"+agent.id+"/input", s.origin, `{"data":""}`, true); w.Code != 400 {
		t.Fatalf("empty input: %d", w.Code)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals/"+agent.id+"/resize", s.origin, `{"cols":40,"rows":20}`, true); w.Code != 200 {
		t.Fatalf("resize: %d %s", w.Code, w.Body)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals/"+agent.id+"/resize", s.origin, `{"cols":1,"rows":20}`, true); w.Code != 400 {
		t.Fatalf("a one-column terminal: %d", w.Code)
	}
	// A shell, a terminal outside the projects and an unknown one are not
	// the phone's to read, type into or close.
	for _, id := range []string{shell.id, elsewhere.id, "0123456789abcdef", "nonsense"} {
		if w := request(s, "GET", "/api/mobile/cli/terminals/"+id, s.origin, "", true); w.Code != 404 {
			t.Fatalf("read %s: %d", id, w.Code)
		}
		if w := request(s, "POST", "/api/mobile/cli/terminals/"+id+"/input", s.origin, `{"data":"x"}`, true); w.Code != 404 {
			t.Fatalf("type into %s: %d", id, w.Code)
		}
		if w := request(s, "POST", "/api/mobile/cli/terminals/"+id+"/close", s.origin, `{}`, true); w.Code != 404 {
			t.Fatalf("close %s: %d", id, w.Code)
		}
	}
	// A new terminal needs a project and an agent, and an authorized folder.
	if w := request(s, "POST", "/api/mobile/cli/terminals", s.origin, `{"workspace":"","agent":"excli"}`, true); w.Code != 400 {
		t.Fatalf("no project: %d", w.Code)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals", s.origin, `{"workspace":"/not/a/project","agent":"excli"}`, true); w.Code != 403 {
		t.Fatalf("a folder that is no project: %d", w.Code)
	}
	if w := request(s, "POST", "/api/mobile/cli/terminals", s.origin, `{"workspace":`+jsonText(workspace)+`,"agent":"nothing"}`, true); w.Code != 409 || !strings.Contains(w.Body.String(), "没有这个 Agent") {
		t.Fatalf("an unknown agent: %d %s", w.Code, w.Body)
	}

	if w := request(s, "POST", "/api/mobile/cli/terminals/"+agent.id+"/close", s.origin, `{}`, true); w.Code != 200 {
		t.Fatalf("close: %d %s", w.Code, w.Body)
	}
	if s.terminals.get(agent.id) != nil || s.terminals.get(shell.id) == nil {
		t.Fatal("closing the agent's terminal did not remove it, or removed another")
	}
}

func jsonText(v string) string {
	data, _ := json.Marshal(v)
	return string(data)
}
