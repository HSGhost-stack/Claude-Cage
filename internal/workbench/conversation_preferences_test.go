package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func TestConversationPreferencesAcrossClients(t *testing.T) {
	s, _, workspace := metadataFixture(t)
	row := conversationArchive{Agent: "reader", Account: "default", ID: "same", Workspace: workspace, Kind: "desktop", Source: "app", Title: "provider"}
	change := func(action string, patch sessionMetadataInput, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/conversations/reader/default/same/"+action, nil)
		r = r.WithContext(context.WithValue(r.Context(), accountEpochKey{}, s.account.epoch))
		w := httptest.NewRecorder()
		s.saveConversationPreference(w, r, action, row, patch)
		if w.Code != want {
			t.Fatalf("%s: %d %s", action, w.Code, w.Body.String())
		}
	}
	title, pin := "custom", true
	change("metadata", sessionMetadataInput{Title: &title}, 200)
	change("metadata", sessionMetadataInput{Pinned: &pin}, 200)
	change("archive", sessionMetadataInput{}, 200)
	change("metadata", sessionMetadataInput{Title: &title}, 409)
	key := conversationPrefKey(row.Agent, row.Account, row.ID)
	prefs, err := s.conversationPreferences()
	if err != nil || !prefs[key].Archived || len(prefs) != 1 || prefs[conversationPrefKey(row.Agent, "work", row.ID)].Archived || prefs[conversationPrefKey("other", row.Account, row.ID)].Archived {
		t.Fatalf("%+v %v", prefs, err)
	}
	if list, err := s.archivedConversations(map[string]bool{}); err != nil || len(list) > 0 {
		t.Fatalf("ungranted: %+v %v", list, err)
	}
	for _, path := range []string{"/api/cli/sessions?archived=true", "/api/mobile/cli/sessions?archived=true"} {
		w := request(s, http.MethodGet, path, "", "", true)
		var reply struct {
			Conversations []conversationArchive `json:"conversations"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Conversations) != 1 || !reply.Conversations[0].Pinned || reply.Conversations[0].Title != title {
			t.Fatalf("archive %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	const path = "/api/conversations/reader/default/same/restore"
	if w := request(s, "POST", path, s.origin, "{}", false); w.Code != 401 {
		t.Fatalf("unauthorized: %d", w.Code)
	}
	if w := request(s, "POST", path, s.origin, "{}", true); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	prefs, err = s.conversationPreferences()
	if err != nil || prefs[key].Archived || prefs[key].Snapshot != nil || !prefs[key].Pinned || prefs[key].Title != title {
		t.Fatalf("lost label or order: %+v %v", prefs, err)
	}
	if w := request(s, "POST", path, s.origin, "{}", true); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	if err := os.WriteFile(s.conversationPreferencePath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	change("archive", sessionMetadataInput{}, 500)
	if data, _ := os.ReadFile(s.conversationPreferencePath()); string(data) != "{" {
		t.Fatal("clobbered invalid archive")
	}
}

func TestConversationManagementRejectsInvalidTarget(t *testing.T) {
	s := testServer(t)
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"unknown/default/abc/metadata", `{"title":"   "}`, 400},
		{"unknown/default/abc/metadata", `{}`, 400},
		{"unknown/default/new/archive", `{}`, 400},
		{"unknown/default/abc/archive", `{"workspace":"/missing","source":"desktop"}`, 409},
		{"unknown/default/abc/restore", `{}`, 404},
	} {
		w := request(s, "POST", "/api/conversations/"+tc.path, s.origin, tc.body, true)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	s.account.lock()
	if w := request(s, "POST", "/api/conversations/reader/default/same/restore", s.origin, "{}", true); w.Code != 423 {
		t.Fatalf("locked: %d", w.Code)
	}
}

// Exercise the real reader role and all HTTP paths without changing the
// adapter's answers. Persistent UI metadata must survive a list cache hit.
func TestConversationReaderRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	s, _, project := metadataFixture(t)
	dir := filepath.Join(s.hostPluginDir(), "reader")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"name":"reader","version":"1","description":"History test","permissions":[],"engines":{"cage":">=0.2.15"},"kind":"guest","roles":["conversations"],"contributes":{"mcpServers":[{"id":"adapter","command":["python3","read.py"]}],"conversations":[{"app":"reader","sources":[{"id":"desktop","kind":"desktop","actions":[{"id":"branch","title":"Branch","confirm":"Branch?","input":"Name"}]},{"id":"term","kind":"cli","actions":[{"id":"review","title":"Review","confirm":"Review?"}]}]}]}}`
	const script = `import json,sys
for line in sys.stdin:
    if not line.strip(): continue
    m=json.loads(line)
    if 'id' not in m or 'method' not in m: continue
    p=m.get('params') or {}
    if m['method']=='initialize':
        result={'protocolVersion':p.get('protocolVersion','2025-06-18'),'capabilities':{'tools':{}},'serverInfo':{'name':'reader','version':'1'}}
    elif m['method']=='tools/list':
        result={'tools':[{'name':n,'inputSchema':{'type':'object'}} for n in ('conversations_list','conversation_read','conversation_action')]}
    elif m['method']=='tools/call':
        data={'conversations':[{'source':'term','id':'running','running':True,'updated_at':10},{'source':'desktop','id':'selected','title':'original','updated_at':1}]} if p['name']=='conversations_list' else {'source':'desktop','title':'original'}
        if p['name']=='conversation_action':
            a=p['arguments']
            accepted=(a['account']['default'] and a.get('source')=='desktop' and a.get('id')=='selected'
                and a.get('action')=='branch' and a.get('input')=='Feature' and len(a.get('workspaces',[]))==1)
            data={'ok':accepted,'message':a['request_id']}
        result={'content':[{'type':'text','text':json.dumps(data)}],'structuredContent':data}
    else:
        result={}
    print(json.dumps({'jsonrpc':'2.0','id':m['id'],'result':result}),flush=True)
`
	for name, data := range map[string]string{"plugin.json": manifest, "read.py": script} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loaded, failures := hostbridge.LoadPlugins(ctx, s.hostPluginDir(), hostbridge.LoadOptions{Guest: func(ctx context.Context, _ hostbridge.Manifest, dir string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, "python3", "-I", filepath.Join(dir, "read.py"))
		cmd.Stderr = os.Stderr
		return cmd, nil
	}})
	if len(failures) != 0 || len(loaded) != 1 {
		t.Fatalf("load %v %v", loaded, failures)
	}
	defer loaded[0].Close()
	s.hostTools = &hostTools{ctx: ctx, cancel: cancel, plugins: loaded, pluginProblems: map[string]string{}}
	list := func(prefix string) []conversationSummary {
		t.Helper()
		res := request(s, "GET", prefix+"/conversations?workspace="+url.QueryEscape(project), "", "", true)
		var view struct {
			Conversations []conversationSummary `json:"conversations"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &view) != nil || len(view.Conversations) == 0 {
			t.Fatalf("list %d %s", res.Code, res.Body.String())
		}
		return view.Conversations
	}
	update := func(path, source string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"workspace": project, "source": source, "pinned": true, "title": "renamed"})
		res := request(s, "POST", path, s.origin, string(body), true)
		if res.Code != want {
			t.Fatalf("update %s: %d %s", path, res.Code, res.Body.String())
		}
	}
	const root = "/conversations/reader/default/"
	const pc = "/api" + root
	const phone = "/api/mobile" + root
	if rows := list("/api"); len(rows) != 2 || rows[0].ID != "running" {
		t.Fatal(rows)
	}
	exerciseConversationActions(t, s, project)
	update(pc+"running/archive", "term", 409)
	update(pc+"selected/metadata", "term", 409)
	update(pc+"selected/metadata", "desktop", 200)
	if rows := list("/api/mobile"); !rows[0].Pinned || rows[0].ID != "selected" || rows[0].Title != "renamed" {
		t.Fatal(rows)
	}
	update(phone+"selected/archive", "desktop", 200)
	if err := s.checkConversationActionTarget(ctx, s.conversationApps()[0], "default", "desktop", project, "selected"); err == nil {
		t.Fatal("archived conversation accepted for an action")
	}
	if rows := list("/api"); len(rows) != 1 || rows[0].ID != "running" {
		t.Fatal(rows)
	}
	update(phone+"selected/restore", "desktop", 200)
	if rows := list("/api"); len(rows) != 2 || !rows[0].Pinned || rows[0].Title != "renamed" {
		t.Fatal(rows)
	}
	update(phone+"selected/handoff", "desktop", 400)
}

// Archive while a folder is independent, then attach it to another project.
// Its grant remains valid even though it is no longer the group's root.
func TestRestoreConversationAfterGrouping(t *testing.T) {
	for _, prefix := range []string{"/api", "/api/mobile"} {
		t.Run(prefix, func(t *testing.T) {
			s, _, folder := metadataFixture(t)
			root := t.TempDir()
			row := conversationArchive{Agent: "reader", Account: "default", ID: "sample", Workspace: folder, Source: "app"}
			key := conversationPrefKey(row.Agent, row.Account, row.ID)
			prefs := map[string]conversationPreference{key: {Archived: true, Snapshot: &row, Pinned: true, Title: "custom"}}
			if err := writePrivate(s.conversationPreferencePath(), prefs); err != nil {
				t.Fatal(err)
			}
			s.preferences.Workspace = root
			save := func(paths []string) {
				t.Helper()
				group := projectGroup{Workspace: root, Folders: []string{root, folder}}
				if err := writePrivate(filepath.Join(s.profile, "projects.json"), sharedProjects{Paths: paths, Groups: []projectGroup{group}}); err != nil {
					t.Fatal(err)
				}
			}
			restore := func(want int) {
				t.Helper()
				res := request(s, "POST", prefix+"/conversations/reader/default/sample/restore", s.origin, "{}", true)
				if res.Code != want {
					t.Fatalf("restore: %d %s", res.Code, res.Body.String())
				}
			}
			save([]string{root})
			restore(403)
			save([]string{root, folder})
			res := request(s, "GET", prefix+"/cli/sessions?archived=true", "", "", true)
			var list struct{ Conversations []conversationArchive }
			if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &list) != nil || len(list.Conversations) != 1 || list.Conversations[0].Workspace != folder {
				t.Fatalf("archive: %d %s", res.Code, res.Body.String())
			}
			restore(200)
			stored, err := s.conversationPreferences()
			if err != nil || stored[key] != (conversationPreference{Title: "custom", Pinned: true}) {
				t.Fatalf("stored: %+v %v", stored, err)
			}
		})
	}
}
