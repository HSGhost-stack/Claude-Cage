package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserEnginePreference(t *testing.T) {
	s := testServer(t)
	s.preferences = Preferences{BrowserHomeURL: "https://example.org/", Keyboard: "linux", AgentPreferences: agentPreferences(`{"excli":{"reuse_login":true}}`)}
	const path = "/api/browser/engine"
	for _, endpoint := range []string{path, "/api/agent-browsers/shared/default/open"} {
		if response := requestWithHeader(s, "POST", endpoint, `{"engine":"firefox"}`, jobInitiatorHeader, jobInitiatorAgent); response.Code != http.StatusForbidden {
			t.Fatal("external agent browser access", endpoint, response.Code)
		}
	}
	if response := request(s, "GET", path, "", "", true); response.Code != 200 || !strings.Contains(response.Body.String(), `"engine":"chromium"`) {
		t.Fatal(response.Body.String())
	}
	if response := request(s, "POST", path, "https://example.org", `{"engine":"firefox"}`, true); response.Code != http.StatusForbidden {
		t.Fatal("cross-origin write", response.Code)
	}
	for _, input := range []string{`{"engine":"foo"}`, `{}`, `{"engine":"firefox","node":"x"}`} {
		if response := request(s, "POST", path, s.origin, input, true); response.Code != 400 {
			t.Fatal(response.Code, input)
		}
	}
	for _, engine := range []string{"firefox", "chromium"} {
		if response := request(s, "POST", path, s.origin, `{"engine":"`+engine+`"}`, true); response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		raw, err := os.ReadFile(filepath.Join(s.profile, "workbench.json"))
		var p Preferences
		if err != nil || json.Unmarshal(raw, &p) != nil || p.BrowserEngine != engine || p.BrowserHomeURL != "https://example.org/" || p.Keyboard != "linux" || !p.AgentPreferences.values()["excli"].ReuseLogin {
			t.Fatal("preference was not preserved", err, string(raw))
		}
	}
}

func TestAgentBrowserTargetsAndNetwork(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	s := f.s
	s.ready = true
	ctx := t.Context()
	id, other, node := strings.Repeat("e", 24), strings.Repeat("d", 24), strings.Repeat("c", 24)
	for _, app := range []string{"example", "excli"} {
		if err := s.changeAppAccounts(app, func(list *appAccountList) error {
			list.Accounts = []appAccountRecord{{ID: id, Label: "One", ProxyNodeID: node}, {ID: other, Label: "Two"}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: id, Source: "managed", DesktopInstanceID: old, BrowserProfile: true, ProxyNodeID: node}}}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, key := range [][2]string{{"claude", id}, {"example", id}, {"excli", id}, {"example", other}, {"shared", "default"}} {
		a, err := s.resolveAgentBrowser(ctx, key[0], key[1], false)
		if err != nil || !validClaudeID(a.instance) || seen[a.instance] || a.owner.ID != key[1] || a.owner.DesktopInstanceID != a.instance || a.standalone == (key[0] == "claude") {
			t.Fatal("wrong ownership", key, a, err)
		}
		if key[0] == "claude" && a.instance != old {
			t.Fatal("old profile was moved")
		}
		if key[1] == id && a.owner.ProxyNodeID != node {
			t.Fatal("route lost", a)
		}
		seen[a.instance] = true
	}
	if seen[agentBrowserInstance("other-provider", "example", id)] {
		t.Fatal("a replacement plugin can access the previous browser")
	}
	base := "/api/agent-browsers/example/" + id
	call := func(path, body string) int { return request(s, "POST", path, s.origin, body, true).Code }
	for _, body := range []string{`{"engine":"edge"}`, `{"proxy_node_id":""}`, `{"url":"file:///secret"}`, `{"url":"https://user:pwd@example.org"}`} {
		if code := call(base+"/open", body); code != 400 {
			t.Fatal(code, body)
		}
	}
	if code := call(base+"/open", `{}`); code != 409 {
		t.Fatal("an unverified network was accepted", code)
	}
	_, gate := grantedToolUpdateServer(t)
	s.publishGate(gate.Status())
	if code := call(base+"/open", `{}`); code != 409 {
		t.Fatal("missing node fell back to environment", code)
	}
	p, _ := s.pluginApp("example")
	instance := agentBrowserInstance(p.plugin, "example", id)
	s.appAccounts.units = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"desktop-" + instance + ".service": true}, nil
	}
	if err := s.setAppAccountNode(ctx, p, id, ""); err == nil || !strings.Contains(err.Error(), "浏览器") {
		t.Fatal(err)
	}
	if err := s.deleteAppAccount(ctx, p, id); err == nil || !strings.Contains(err.Error(), "浏览器") {
		t.Fatal(err)
	}
	var actions []string
	s.desktopAction = func(_ context.Context, display string, a claudeAccount, action string) error {
		if a.ID != id || display != instance || a.ProxyNodeID != node || !a.BrowserProfile {
			t.Error("wrong target", a)
		}
		actions = append(actions, action)
		return nil
	}
	if code := call(base+"/open", `{"engine":"chromium"}`); code != 200 {
		t.Fatal(code)
	}
	if code := call(base+"/stop", `{}`); code != 200 {
		t.Fatal(code)
	}
	if strings.Join(actions, ",") != "browser,stop" {
		t.Fatal(actions)
	}
	if err := s.changeAppAccounts("example", func(list *appAccountList) error { list.Accounts = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if code := call(base+"/open", `{}`); code == 200 {
		t.Fatal("stale account opened")
	}
	if response := request(s, "GET", base+"/vnc-credentials", "", "", true); response.Code == 200 || len(actions) != 2 {
		t.Fatal("stale display still accessible")
	}
}

func TestBrowserNetworkCannotDisplaceAnotherAgent(t *testing.T) {
	for _, tc := range []struct {
		name, node, pids string
		probeError       error
		reuse, cancel    bool
	}{
		{"same node", "a", "42 77", nil, true, false},
		{"CLI and browser still running", "b", "42\n77\n", nil, false, false},
		{"unknown", "b", "", context.DeadlineExceeded, false, false},
		{"missing relay", "b", "", nil, false, false},
		{"idle", "b", "42\n", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			cancelled, probed := false, false
			old := &accountNetworkLink{node: "a", pid: 42, done: done, cancel: func() { cancelled = true; close(done) }}
			reuse, err := reuseAccountNetwork(t.Context(), old, tc.node, func(pid int) error {
				probed = true
				return accountNetworkOccupancy([]byte(tc.pids), tc.probeError, pid, "unknown", "busy")
			})
			if cancelled != tc.cancel || reuse != tc.reuse || probed == tc.reuse || (err == nil) != (tc.cancel || tc.reuse) {
				t.Fatal("unsafe relay replacement", reuse, err, cancelled, probed)
			}
		})
	}
}

func TestBrowserNetworkUnknownRelayIsPreserved(t *testing.T) {
	old := &accountNetworkLink{node: "a", done: make(chan struct{}), cancel: func() { t.Fatal("unknown relay cancelled") }}
	reused, err := reuseAccountNetwork(t.Context(), old, "b", func(int) error { return nil })
	if reused || err == nil {
		t.Fatal("unknown relay accepted")
	}
}

func TestAgentAuthorizationOwnerMatchesBrowser(t *testing.T) {
	f := newAppAccountsFixture(t, false)
	id := strings.Repeat("c", 24)
	keys := map[string]bool{}
	for _, app := range []string{"example", "excli"} {
		p, ok := f.s.pluginApp(app)
		if !ok {
			t.Fatal(app)
		}
		a := appAccountRecord{ID: id, Label: "sample"}
		if err := f.s.changeAppAccounts(app, func(list *appAccountList) error {
			list.Accounts = []appAccountRecord{a}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		target, err := f.s.resolveAgentBrowser(t.Context(), app, id, false)
		key := agentLoginProfile(p, a)
		if err != nil || key == id || keys[key] || target.instance != key {
			t.Fatal("incorrect browser owner", app, err)
		}
		keys[key] = true
		script := agentTerminalScript(p, "/home/example", "", []string{"sample", "login"}, nil, agentScriptOptions{browserProfile: key})
		if !strings.Contains(script, "WORKBENCH_AGENT_BROWSER="+key) {
			t.Fatal("automatic authorization missing owner", script)
		}
	}
}
