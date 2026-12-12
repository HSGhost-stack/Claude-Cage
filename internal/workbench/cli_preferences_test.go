package workbench

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCLILaunchPreferences(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	if p := s.cliPreferences(); p.Default != "claude" || len(p.Disabled) != 0 {
		t.Fatal(p)
	}
	save := func(body string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/agents/cli-preferences", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		s.saveCLIPreferences(w, r)
		if w.Code != status {
			t.Fatalf("%s => %d %s", body, w.Code, w.Body.String())
		}
	}
	save(`{"default":"not-installed"}`, 400)
	save(`{"default":"claude","disabled":["claude"]}`, 400)
	save(`{"default":"","disabled":["../no"]}`, 400)
	save(`{"default":"","disabled":["example","claude","example"]}`, 200)
	other := &Server{profile: s.profile}
	if p := other.cliPreferences(); p.Default != "" || !slices.Equal(p.Disabled, []string{"claude", "example"}) {
		t.Fatal(p)
	}
	for _, req := range []terminalRequest{{Kind: "claude"}, {Kind: agentTerminalKind, Agent: "example"}} {
		if _, err := other.createTerminal(req); err == nil || !strings.Contains(err.Error(), "已在设置中停用") {
			t.Fatalf("%+v %v", req, err)
		}
	}
	save(`{"default":"claude","disabled":[]}`, 200)
	if err := writePrivate(s.hiddenSourcesPath(), map[string]any{"hidden": []string{"example:cli", "claude:desktop"}}); err != nil {
		t.Fatal(err)
	}
	if !other.phoneTerminalHidden("example") || other.phoneTerminalHidden("claude") || other.cliDisabled("example") {
		t.Fatal("phone visibility must not change PC choices")
	}
}

func TestOnlyAvailableCLIIsDefault(t *testing.T) {
	agents := []agentInfo{{ID: "plugin", Terminal: &agentTerminalInfo{Kind: "agent"}}, {ID: "broken", Terminal: &agentTerminalInfo{Kind: "agent"}, Problem: "offline"}, {ID: "desktop"}}
	for _, id := range []string{"plugin", "broken", "desktop", ""} {
		p := cliPreferences{Default: id}
		if err := p.validate(agents); (err == nil) != (id == "plugin" || id == "") {
			t.Errorf("%s: %v", id, err)
		}
	}
}
