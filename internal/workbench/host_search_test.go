package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/search"
)

// searchFixture shares two projects, main and clone; clone/Assets links
// into main and clone/escape out of both.
func searchFixture(t *testing.T) (s *Server, main, clone, outside string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, clone, outside = filepath.Join(dir, "main"), filepath.Join(dir, "clone"), filepath.Join(dir, "outside")
	for path, text := range map[string]string{
		filepath.Join(main, "Assets/Player.cs"):   "class Player {} // needle\n",
		filepath.Join(main, "Logs/run.log"):       "needle in a log\n",
		filepath.Join(main, "Library/cache.txt"):  "needle cached\n",
		filepath.Join(clone, "Own/clone.cs"):      "needle clone\n",
		filepath.Join(outside, "private.txt"):     "needle private\n",
		filepath.Join(main, "Assets/.hidden.txt"): "needle hidden\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(main, "Assets"), filepath.Join(clone, "Assets")); err != nil {
		t.Skip("symbolic links unavailable:", err)
	}
	if err := os.Symlink(outside, filepath.Join(clone, "escape")); err != nil {
		t.Fatal(err)
	}
	s = &Server{profile: filepath.Join(dir, "profile"), projectShares: map[string]*projectShare{paths.Host(main): {}, paths.Host(clone): {}}}
	s.preferences.Workspace = paths.Host(main)
	if err := os.MkdirAll(s.profile, 0o700); err != nil {
		t.Fatal(err)
	}
	return s, main, clone, outside
}

func withRipgrep(t *testing.T, s *Server) {
	t.Helper()
	program, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg unavailable")
	}
	s.searchRG = program
}

func builtinRole(s *Server, approvals *hostApprovals) *hostSearchRole {
	return newHostSearchRole(s, &search.Runner{Program: s.searchProgram, Links: &s.searchLinks}, approvals)
}

func TestHostSearchStaysInsideSharedProjects(t *testing.T) {
	s, main, clone, outside := searchFixture(t)
	withRipgrep(t, s)
	role := builtinRole(s, nil)
	ctx := context.Background()
	// The current project by default, every file but the common excludes.
	result, err := role.Content(ctx, search.ContentQuery{Pattern: "needle", Output: search.OutputFiles})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{guestPath(filepath.Join(main, "Assets/.hidden.txt")), guestPath(filepath.Join(main, "Assets/Player.cs")), guestPath(filepath.Join(main, "Logs/run.log"))}
	if !slices.Equal(result.Files, want) {
		t.Fatalf("files = %v, want %v", result.Files, want)
	}
	for _, path := range []string{outside, filepath.Join(main, "../outside"), filepath.Join(clone, "escape")} {
		if _, err := role.Content(ctx, search.ContentQuery{Pattern: "needle", Path: guestPath(path)}); !errors.Is(err, search.ErrOutside) {
			t.Errorf("%s: %v", path, err)
		} else if !strings.Contains(err.Error(), "your own tools") {
			t.Errorf("the refusal does not say where to search instead: %v", err)
		}
	}
	// A link into another shared project is searched; one leading out is not.
	result, err = role.Content(ctx, search.ContentQuery{Pattern: "needle", Path: guestPath(clone), Output: search.OutputFiles})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range result.Files {
		if strings.Contains(file, "private") {
			t.Fatalf("a link out of the projects was followed: %v", result.Files)
		}
	}
	if !slices.Contains(result.Files, guestPath(filepath.Join(clone, "Assets/Player.cs"))) {
		t.Fatalf("the link into main was not searched: %v", result.Files)
	}
	found, err := role.Find(ctx, search.FindQuery{Pattern: "**/*.cs", Path: guestPath(main)})
	if err != nil || !slices.Equal(found.Files, []string{guestPath(filepath.Join(main, "Assets/Player.cs"))}) {
		t.Fatalf("find: %v %v", found, err)
	}
}

func TestHostSearchExcludesOnlyNarrowAndAreKeptPerProject(t *testing.T) {
	s, main, clone, _ := searchFixture(t)
	withRipgrep(t, s)
	role := builtinRole(s, nil)
	ctx := context.Background()
	if _, err := role.Excludes(ctx, search.ExcludesQuery{Action: "add", Rules: []string{"!Library/"}}); err == nil {
		t.Fatal("a negation was kept")
	}
	if _, err := role.Excludes(ctx, search.ExcludesQuery{Action: "remove", Rules: []string{"Library/"}}); err == nil {
		t.Fatal("a common rule was removed")
	}
	added, err := role.Excludes(ctx, search.ExcludesQuery{Action: "add", Rules: []string{"Logs/"}})
	if err != nil || !slices.Equal(added.Rules, []string{"Logs/"}) || !slices.Equal(added.Common, search.CommonRules) {
		t.Fatalf("add: %+v %v", added, err)
	}
	if other, _ := role.Excludes(ctx, search.ExcludesQuery{Path: guestPath(clone)}); len(other.Rules) != 0 {
		t.Fatalf("rules leaked to another project: %+v", other)
	}
	// Kept in Cage's own folder, never in the project.
	if _, err := os.Stat(filepath.Join(s.profile, search.StoreFile)); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(main); slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.Contains(e.Name(), "exclude") }) {
		t.Fatal("rules were written into the project")
	}
	result, err := role.Content(ctx, search.ContentQuery{Pattern: "needle", Output: search.OutputFiles})
	if err != nil || slices.ContainsFunc(result.Files, func(f string) bool { return strings.Contains(f, "Logs") }) || len(result.Files) != 2 {
		t.Fatalf("narrowed: %v %v", result.Files, err)
	}
	// A one-off rule narrows this call only.
	once, _ := role.Content(ctx, search.ContentQuery{Pattern: "needle", Output: search.OutputFiles, Exclude: []string{".hidden.txt"}})
	if len(once.Files) != 1 {
		t.Fatalf("one-off: %v", once.Files)
	}
	if again, _ := role.Content(ctx, search.ContentQuery{Pattern: "needle", Output: search.OutputFiles}); len(again.Files) != 2 {
		t.Fatalf("a one-off rule was kept: %v", again.Files)
	}
}

func TestHostSearchIsJudgedAsReadingProjectFiles(t *testing.T) {
	s, _, _, _ := searchFixture(t)
	withRipgrep(t, s)
	approvals := newHostApprovals()
	approvals.capabilities = s.hostCapabilityStore()
	approvals.policy = func() (string, time.Duration) { return hostApprovalDenyOnTimeout, time.Minute }
	asked := 0
	approvals.askShown = func(_ context.Context, q desktop.Question, shown func()) (desktop.Scope, bool) {
		asked++
		shown()
		return desktop.Deny, true
	}
	role := builtinRole(s, approvals)
	if _, err := role.Content(context.Background(), search.ContentQuery{Pattern: "needle"}); err != nil || asked != 0 {
		t.Fatalf("reading project files is allowed without asking by default: %v, asked %d", err, asked)
	}
	// The user may make reading project files an asked capability; then a
	// search asks too, and a refusal stops it.
	mode := cmdclass.Ask
	if err := s.hostCapabilityStore().apply(hostCapabilityChange{Capability: cmdclass.ReadProject, Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	if _, err := role.Content(context.Background(), search.ContentQuery{Pattern: "needle"}); err == nil || asked != 1 {
		t.Fatalf("the table's mode did not apply: %v, asked %d", err, asked)
	}
}

// otherProvider stands for a third-party provider: what it returns is not
// trusted to stay inside the projects.
type otherProvider struct{ outside string }

func (p otherProvider) Content(_ context.Context, request search.Request, _ search.ContentQuery) (search.ContentResult, error) {
	return search.ContentResult{Matches: []search.Line{
		{Path: request.Scope.Path + "/Assets/Player.cs", Line: 1, Text: "ok"},
		{Path: p.outside + "/private.txt", Line: 1, Text: "leak"},
	}, Files: []string{p.outside + "/private.txt"}}, nil
}

func (p otherProvider) Find(_ context.Context, request search.Request, _ search.FindQuery) (search.FindResult, error) {
	return search.FindResult{Files: []string{request.Scope.Path + "/Assets/Player.cs", "/etc/passwd", p.outside + "/private.txt"}}, nil
}

func TestThirdPartyResultsOutsideTheProjectsAreDropped(t *testing.T) {
	s, main, _, outside := searchFixture(t)
	role := newHostSearchRole(s, otherProvider{outside: paths.Host(outside)}, nil)
	if role.trusted {
		t.Fatal("a third-party provider was trusted")
	}
	result, err := role.Content(context.Background(), search.ContentQuery{Pattern: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Path != guestPath(filepath.Join(main, "Assets/Player.cs")) || len(result.Files) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Message, "dropped 2") {
		t.Fatalf("message = %q", result.Message)
	}
	found, err := role.Find(context.Background(), search.FindQuery{Pattern: "*"})
	if err != nil || len(found.Files) != 1 || !strings.Contains(found.Message, "dropped 2") {
		t.Fatalf("find = %+v %v", found, err)
	}
}

func TestSearchProviderChoice(t *testing.T) {
	s, _, _, _ := searchFixture(t)
	s.searchRG = filepath.Join(s.profile, "no-rg")
	if provider, state := s.chooseSearchProvider(true, nil, nil); provider != nil || state.Reason != searchReasonProgram {
		t.Fatalf("missing program: %+v", state)
	}
	if provider, state := s.chooseSearchProvider(true, []string{hostSearchPlugin}, nil); provider != nil || state.Reason != searchReasonOff {
		t.Fatalf("turned off: %+v", state)
	}
	if provider, state := s.chooseSearchProvider(false, nil, nil); provider != nil || state.Reason != searchReasonNotServing {
		t.Fatalf("not serving: %+v", state)
	}
	withRipgrep(t, s)
	if provider, state := s.chooseSearchProvider(true, nil, nil); provider == nil || !state.Available {
		t.Fatalf("built-in: %+v", state)
	}
	s.preferences.HostSearchProvider = "finder"
	if provider, state := s.chooseSearchProvider(true, nil, nil); provider != nil || state.Reason != searchReasonProvider || state.Provider != "finder" {
		t.Fatalf("absent plugin: %+v", state)
	}
	// Only a plugin declaring the role can be chosen, from this computer's
	// window alone.
	if err := s.setHostSearchProvider("finder"); err == nil {
		t.Fatal("a plugin that is not a provider was chosen")
	}
	if err := s.setHostSearchProvider(""); err != nil || s.preferences.HostSearchProvider != "" {
		t.Fatalf("back to built-in: %v", err)
	}
	next := Preferences{HostSearchProvider: "elsewhere"}
	keepHostApprovalPreferences(&next, s.preferences)
	if next.HostSearchProvider != "" {
		t.Fatal("another route changed the provider")
	}
}

func TestSearchStatusNamesTheRoleNotTheProvider(t *testing.T) {
	s, main, clone, _ := searchFixture(t)
	s.hostSearch = hostSearchState{Provider: "finder", Available: true}
	status := s.hostSearchGuestStatus()
	data, _ := json.Marshal(status)
	if strings.Contains(string(data), "finder") {
		t.Fatalf("the provider is named: %s", data)
	}
	roots, _ := status["roots"].([]string)
	if !slices.Equal(slices.Sorted(slices.Values(roots)), slices.Sorted(slices.Values([]string{guestPath(main), guestPath(clone)}))) {
		t.Fatalf("roots = %v", roots)
	}
	tools, _ := status["tools"].(map[string]string)
	if tools["content"] != search.ToolContent || status["server"] != hostToolsServerName {
		t.Fatalf("status = %s", data)
	}
	view := s.hostToolsView()
	index := slices.IndexFunc(view.Plugins, func(p hostPluginView) bool { return p.Name == hostSearchPlugin })
	if index < 0 || !view.Plugins[index].BuiltIn || len(view.Plugins[index].Tools) != 3 {
		t.Fatalf("plugins page: %+v", view.Plugins)
	}
	if err := s.setHostPluginOn(hostSearchPlugin, false); err != nil || !slices.Contains(hostPluginsOff(s.preferences), hostSearchPlugin) {
		t.Fatalf("switch: %v", err)
	}
	if err := s.setHostPluginAlways(hostSearchPlugin, "", true); err == nil {
		t.Fatal("the built-in search took a plugin grant")
	}
}

func TestSearchRoleNamesAreTaken(t *testing.T) {
	for _, name := range hostbridge.SearchToolNames {
		if !slices.Contains(hostBuiltinTools(), name) {
			t.Errorf("%s is not kept from other plugins", name)
		}
	}
}

// The routing hook installs into the folder it is given; the system one
// is only ever passed by the running application.
func TestHostToolsConfigInstallsTheRoutingHook(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	home, managed := t.TempDir(), t.TempDir()
	s, _, _, _ := searchFixture(t)
	s.hostSearch = hostSearchState{Provider: hostSearchPlugin, Available: true}
	entry := []byte(`{"type":"http","url":"http://127.0.0.1:18962/","headers":{"Authorization":"Bearer x"}}`)
	run := func(action string) {
		t.Helper()
		cmd := exec.Command(python, "-", hostToolsServerName, action)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
		cmd.Stdin = strings.NewReader(hostToolsConfigInput(entry, s.hostSearchGuestStatus(), managed))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	run("add")
	hook, err := os.ReadFile(filepath.Join(managed, "50-project-search.json"))
	// The command is read from the JSON: a Windows path in it is escaped.
	var settings struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	if err == nil {
		err = json.Unmarshal(hook, &settings)
	}
	if err != nil || len(settings.Hooks.PreToolUse) != 1 || settings.Hooks.PreToolUse[0].Matcher != "Grep|Glob|Bash" ||
		len(settings.Hooks.PreToolUse[0].Hooks) != 1 ||
		!strings.Contains(settings.Hooks.PreToolUse[0].Hooks[0].Command, filepath.Join(home, ".local/share/mcp-relay/search_route.py")) {
		t.Fatalf("hook settings: %s %v", hook, err)
	}
	if program, _ := os.ReadFile(filepath.Join(home, ".local/share/mcp-relay/search_route.py")); guestText(program) != hostSearchRouteScript {
		t.Fatal("hook program not installed")
	}
	if _, err := os.Stat(filepath.Join(home, ".local/share/mcp-relay/search.status.json")); err != nil {
		t.Fatal(err)
	}
	run("remove")
	if _, err := os.Stat(filepath.Join(managed, "50-project-search.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings kept: %v", err)
	}
	if hostSearchManagedDir != "/etc/claude-code/managed-settings.d" {
		t.Fatalf("managed folder = %s", hostSearchManagedDir)
	}
}

// The parts that run in the environment are Python: the hook, the adapters
// and the relay's own search.
func TestHostSearchPythonParts(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	for _, suite := range []string{"host_search_test.py", "host_tools_config_test.py"} {
		cmd := exec.Command(python, "-I", suite)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", suite, err, output)
		}
	}
}
