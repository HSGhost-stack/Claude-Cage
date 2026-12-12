package hostbridge

import (
	"strings"
	"testing"
)

func mobileManifest(contributes, roles string) []byte {
	return []byte(`{"name":"codex-app","version":"1","description":"A plugin.","permissions":[],"engines":{"cage":">=0.2.13"},"kind":"guest",` +
		roles + `"contributes":{"mcpServers":[{"id":"adapter","command":["python3","server.py"]}],` + contributes + `}}`)
}

func TestMobileManifestReadsConversationsAndViews(t *testing.T) {
	m, err := parseManifest(mobileManifest(`"conversations":[{"app":"codex","sources":[
		{"id":"cli","kind":"cli","continue":{"send":true,"terminal":["resume","{id}"]}},
		{"id":"desktop","kind":"desktop","title":"桌面版","continue":{"desktop":true}}]}],
		"mobileViews":[
		{"id":"status","title":"Status","entry":"phone/index.html","server":"adapter"},
		{"id":"usage","title":"Usage","kind":"card","entry":"phone/card.html","height":120},
		{"id":"commit","title":"Commit","kind":"action","server":"adapter","tool":"commit","arguments":{"all":true},"confirm":"Commit everything?","workspace":true},
		{"id":"chat","title":"Codex","entry":"phone/chat.html","server":"adapter","agent":"codex"}]`, `"roles":["conversations"],`))
	if err != nil {
		t.Fatal(err)
	}
	if apps := m.Conversations(); len(apps) != 1 || len(apps[0].Sources) != 2 || !apps[0].Sources[0].Continue.Send {
		t.Fatalf("conversations %+v", apps)
	}
	if views := m.MobileViews(); len(views) != 4 || views[0].KindOrPage() != MobileViewPage || views[2].Tool != "commit" {
		t.Fatalf("views %+v", views)
	}
	if m.EngineSatisfied("0.2.12") || !m.EngineSatisfied("0.2.13") {
		t.Fatal("engine floor")
	}
}

func TestMobileManifestRefusesBadDeclarations(t *testing.T) {
	for name, tc := range map[string][2]string{
		"no role":            {`"conversations":[{"app":"codex","sources":[{"id":"cli","kind":"cli"}]}]`, ""},
		"bad kind":           {`"conversations":[{"app":"codex","sources":[{"id":"cli","kind":"web"}]}]`, `"roles":["conversations"],`},
		"no sources":         {`"conversations":[{"app":"codex","sources":[]}]`, `"roles":["conversations"],`},
		"bad terminal":       {`"conversations":[{"app":"codex","sources":[{"id":"cli","kind":"cli","continue":{"terminal":["${HOME}"]}}]}]`, `"roles":["conversations"],`},
		"page without entry": {`"mobileViews":[{"id":"a","title":"A"}]`, ""},
		"action with entry":  {`"mobileViews":[{"id":"a","title":"A","kind":"action","entry":"a.html","server":"adapter","tool":"t"}]`, ""},
		"action no tool":     {`"mobileViews":[{"id":"a","title":"A","kind":"action","server":"adapter"}]`, ""},
		"unknown server":     {`"mobileViews":[{"id":"a","title":"A","entry":"a.html","server":"other"}]`, ""},
		"card height":        {`"mobileViews":[{"id":"a","title":"A","kind":"card","entry":"a.html","height":20}]`, ""},
		"height on page":     {`"mobileViews":[{"id":"a","title":"A","entry":"a.html","height":120}]`, ""},
		"agent on card":      {`"mobileViews":[{"id":"a","title":"A","kind":"card","entry":"a.html","height":100,"agent":"codex"}]`, ""},
		"arguments array":    {`"mobileViews":[{"id":"a","title":"A","kind":"action","server":"adapter","tool":"t","arguments":[1]}]`, ""},
		"entry outside":      {`"mobileViews":[{"id":"a","title":"A","entry":"../a.html"}]`, ""},
	} {
		if _, err := parseManifest(mobileManifest(tc[0], tc[1])); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Older engines are refused for the new fields.
	old := strings.Replace(string(mobileManifest(`"mobileViews":[{"id":"a","title":"A","entry":"a.html"}]`, "")), ">=0.2.13", ">=0.2.12", 1)
	if _, err := parseManifest([]byte(old)); err == nil {
		t.Error("engine below 0.2.13 accepted")
	}
	// The conversations role is for plugins of the environment.
	host := strings.Replace(string(mobileManifest(`"conversations":[{"app":"codex","sources":[{"id":"cli","kind":"cli"}]}]`, `"roles":["conversations"],`)), `"kind":"guest"`, `"kind":"host"`, 1)
	if _, err := parseManifest([]byte(host)); err == nil {
		t.Error("conversations role accepted on a host plugin")
	}
}

func TestDesktopCLIPathRequiresConversationPlugin(t *testing.T) {
	data := string(mobileManifest(`"conversations":[{"app":"demo","sources":[{"id":"desktop","kind":"desktop","continue":{"send":true}}]}],
		"desktopApps":[{"id":"demo","title":"Demo","command":["demo"],"cliPathEnv":"DEMO_CLI_PATH",
		"source":{"type":"archive","resolve":["resolve.py"],"hosts":["example.org"]}}]`, `"roles":["conversations"],`))
	current := strings.Replace(data, "0.2.13", "0.2.14", 1)
	if _, err := parseManifest([]byte(current)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{data, strings.Replace(current, "DEMO_CLI_PATH", "PATH", 1),
		strings.Replace(current, "DEMO_CLI_PATH", "../DEMO_CLI_PATH", 1),
		strings.Replace(current, `"roles":["conversations"],`, "", 1)} {
		if _, err := parseManifest([]byte(invalid)); err == nil {
			t.Fatal("invalid desktop CLI entry accepted")
		}
	}
}
