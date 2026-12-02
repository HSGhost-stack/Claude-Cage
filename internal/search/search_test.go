package search

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

func TestRulesOnlyNarrow(t *testing.T) {
	for _, rule := range []string{"!Library/", "#note", `Assets\Big`, "../other/", "a/../../b", "C:/Users/", "//server/share", "", "bad\x00", "a\u200bb"} {
		if _, err := ValidateRule(rule); err == nil {
			t.Errorf("rule %q was accepted", rule)
		}
	}
	for _, rule := range []string{"Logs/", "*.meta", "/Build/", "Assets/**/Generated/", " spaced/ "} {
		if _, err := ValidateRule(rule); err != nil {
			t.Errorf("rule %q was refused: %v", rule, err)
		}
	}
	if _, err := ValidateRules([]string{"ok/", "!ok/"}); err == nil {
		t.Fatal("a call with a negation was accepted")
	}
	merged := Merge(CommonRules, []string{"Logs/", ".git/"}, []string{"*.tmp", "Logs/"})
	if len(merged) != len(CommonRules)+2 {
		t.Fatalf("merge did not drop repeats: %v", merged)
	}
	for _, rule := range merged {
		if strings.HasPrefix(rule, "!") {
			t.Fatalf("merged rules widen the search: %v", merged)
		}
	}
}

func TestMatcher(t *testing.T) {
	m := NewMatcher(Merge(CommonRules, []string{"/Build/", "*.meta"}))
	cases := map[string]bool{
		"Library":           true,
		"Packages/Library":  true,
		"Assets/x.meta":     true,
		"Build":             true,
		"Assets/Build":      false,
		"Assets/Scripts":    false,
		"node_modules/a/b":  true,
		"src/obj/Debug/x.c": true,
	}
	for rel, want := range cases {
		if got := m.Excluded(rel, !strings.Contains(rel, ".")); got != want {
			t.Errorf("Excluded(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestStoreKeepsRulesPerProjectAndRefusesWidening(t *testing.T) {
	dir := t.TempDir()
	store := &Store{Path: filepath.Join(dir, StoreFile)}
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if rules, err := store.Add(a, []string{"Logs/", ".git/", "Logs/"}); err != nil || !slices.Equal(rules, []string{"Logs/"}) {
		t.Fatalf("add: %v %v", rules, err)
	}
	if rules, _ := store.Rules(b); len(rules) != 0 {
		t.Fatalf("rules leaked to another project: %v", rules)
	}
	if _, err := store.Remove(a, []string{"Library/"}); err == nil {
		t.Fatal("a common rule was removed")
	}
	// A rule written into the file by hand that would widen a search is
	// never applied.
	data, _ := os.ReadFile(store.Path)
	tampered := strings.Replace(string(data), `"Logs/"`, `"Logs/", "!Library/"`, 1)
	if err := os.WriteFile(store.Path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if rules, _ := store.Rules(a); !slices.Equal(rules, []string{"Logs/"}) {
		t.Fatalf("hand-written negation applied: %v", rules)
	}
	if rules, err := store.Remove(a, []string{"Logs/"}); err != nil || len(slices.DeleteFunc(rules, func(r string) bool { return r == "!Library/" })) != 0 {
		t.Fatalf("remove: %v %v", rules, err)
	}
}

// fixture makes two shared projects, main and clone, and a folder outside
// both. clone/Assets links back into main; clone/escape links outside.
func fixture(t *testing.T) (main, clone, outside string) {
	t.Helper()
	dir := t.TempDir()
	main, clone, outside = filepath.Join(dir, "main"), filepath.Join(dir, "clone"), filepath.Join(dir, "outside")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(main, "Assets/Scripts/Player.cs"), "class Player { // needle\n}\n")
	write(filepath.Join(main, "Assets/Scripts/Player.cs.meta"), "needle in meta\n")
	write(filepath.Join(main, "Library/cache.txt"), "needle in library\n")
	write(filepath.Join(main, ".hidden/secret.txt"), "needle hidden\n")
	write(filepath.Join(main, "ignored/by-gitignore.txt"), "needle ignored\n")
	write(filepath.Join(main, ".gitignore"), "ignored/\n")
	write(filepath.Join(main, "bin.dat"), "needle\x00binary\x00")
	write(filepath.Join(main, "top.json"), "{}\n")
	write(filepath.Join(main, "Assets/deep.json"), "{}\n")
	write(filepath.Join(clone, "Own/clone.cs"), "needle clone\n")
	write(filepath.Join(outside, "private.txt"), "needle outside\n")
	if err := os.Symlink(filepath.Join(main, "Assets"), filepath.Join(clone, "Assets")); err != nil {
		t.Skip("symbolic links unavailable:", err)
	}
	if err := os.Symlink(outside, filepath.Join(clone, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(main, "Assets/escape")); err != nil {
		t.Fatal(err)
	}
	return main, clone, outside
}

func TestResolveRefusesPathsOutsideAndEscapingLinks(t *testing.T) {
	main, clone, outside := fixture(t)
	roots := []string{main, clone}
	if _, err := Resolve(outside, roots); err == nil {
		t.Fatal("a folder outside the projects was accepted")
	}
	if _, err := Resolve(filepath.Join(main, "..", "outside"), roots); err == nil {
		t.Fatal("a path leaving the project with .. was accepted")
	}
	if _, err := Resolve(filepath.Join(clone, "escape"), roots); err == nil {
		t.Fatal("a link leading out of the projects was accepted")
	}
	if _, err := Resolve("relative/path", roots); err == nil {
		t.Fatal("a relative path was accepted")
	}
	scope, err := Resolve(filepath.Join(clone, "Assets"), roots)
	if err != nil {
		t.Fatalf("a link into another shared project was refused: %v", err)
	}
	if scope.Project != paths.Host(clone) || scope.Rel != "Assets" {
		t.Fatalf("scope = %+v", scope)
	}
}

func TestCheckPathsDropsResultsOutside(t *testing.T) {
	main, clone, outside := fixture(t)
	found := []string{
		filepath.Join(main, "Assets/Scripts/Player.cs"),
		filepath.Join(outside, "private.txt"),
		filepath.Join(clone, "escape/private.txt"),
		filepath.Join(main, "missing.txt"),
		"Scripts/Player.cs",
	}
	kept, dropped := CheckPaths(found, filepath.Join(main, "Assets"), []string{main, clone})
	if dropped != 3 || len(kept) != 2 {
		t.Fatalf("kept %v, dropped %d", kept, dropped)
	}
}

func TestLinkFinderTakesOnlyLinksIntoSharedProjects(t *testing.T) {
	main, clone, _ := fixture(t)
	roots := []string{main, clone}
	scope, err := Resolve(clone, roots)
	if err != nil {
		t.Fatal(err)
	}
	finder := &LinkFinder{}
	rules := Merge(CommonRules)
	links := finder.Find(scope, roots, NewMatcher(rules), rules)
	if !slices.Equal(links, []string{"Assets"}) {
		t.Fatalf("links = %v", links)
	}
	excluded := Merge(CommonRules, []string{"Assets/"})
	if links := (&LinkFinder{}).Find(scope, roots, NewMatcher(excluded), excluded); len(links) != 0 {
		t.Fatalf("an excluded link was taken: %v", links)
	}
	// Searching main itself needs no extra start: its links lead outside.
	mainScope, _ := Resolve(main, roots)
	if links := finder.Find(mainScope, roots, NewMatcher(rules), rules); len(links) != 0 {
		t.Fatalf("links from main = %v", links)
	}
}

func TestLinkFinderRemembersForAWhile(t *testing.T) {
	main, clone, _ := fixture(t)
	roots := []string{main, clone}
	scope, _ := Resolve(clone, roots)
	now := time.Now()
	finder := &LinkFinder{Now: func() time.Time { return now }}
	first := finder.Find(scope, roots, nil, nil)
	if err := os.Remove(filepath.Join(clone, "Assets")); err != nil {
		t.Fatal(err)
	}
	if again := finder.Find(scope, roots, nil, nil); !slices.Equal(first, again) {
		t.Fatal("not remembered")
	}
	now = now.Add(2 * linkCacheFor)
	if later := finder.Find(scope, roots, nil, nil); len(later) != 0 {
		t.Fatalf("not looked at again: %v", later)
	}
}

func TestArgsAreFixed(t *testing.T) {
	q := ContentQuery{Pattern: "-rf --pre=evil", Glob: []string{"*.cs", "Scripts/**/*.cs"}, Context: 2}
	if err := q.Normalize(); err != nil {
		t.Fatal(err)
	}
	args := ContentArgs(q, "Assets", "/tmp/ignore", []string{"Assets"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"--no-config", "--no-ignore", "--hidden", "--ignore-file /tmp/ignore", "--json", "--context 2",
		"--glob *.cs", "--glob /Assets/Scripts/**/*.cs", "--regexp -rf --pre=evil --"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %s", want, joined)
		}
	}
	for _, unwanted := range []string{"--follow", "-L", "--pre ", "--search-zip"} {
		if slices.Contains(args, strings.TrimSpace(unwanted)) {
			t.Errorf("args contain %q", unwanted)
		}
	}
	// The pattern is a value, never an option, and paths come after --.
	if i := slices.Index(args, "--"); i < 0 || args[i-1] != q.Pattern || args[i+1] != "Assets" {
		t.Fatalf("pattern or targets out of place: %v", args)
	}
	find := FindArgs(FindQuery{Pattern: "*.json"}, ".", "/tmp/ignore", []string{"."})
	if !slices.Contains(find, "/*.json") {
		t.Fatalf("file pattern not anchored at the search path: %v", find)
	}
	if got := relativeGlob("**/*.cs", "Assets/[Old]", true); got != `/Assets/\[Old\]/**/*.cs` {
		t.Fatalf("relativeGlob = %q", got)
	}
}

func TestQueryValidation(t *testing.T) {
	bad := []ContentQuery{
		{Pattern: ""}, {Pattern: "x", Output: "lines"}, {Pattern: "x", Context: 11},
		{Pattern: "x", Glob: []string{"!*.cs"}}, {Pattern: "x", Glob: []string{"../*.cs"}}, {Pattern: "x", Exclude: []string{"!Library/"}},
	}
	for _, q := range bad {
		if err := q.Normalize(); err == nil {
			t.Errorf("query %+v was accepted", q)
		}
	}
	q := ContentQuery{Pattern: "x", MaxResults: 1e6}
	if err := q.Normalize(); err != nil || q.MaxResults != maxMaxResults || q.Output != OutputMatches {
		t.Fatalf("defaults: %+v %v", q, err)
	}
}

func ripgrep(t *testing.T) *Runner {
	t.Helper()
	program, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg unavailable")
	}
	return &Runner{Program: func() (string, error) { return program, nil }, Links: &LinkFinder{}}
}

func request(t *testing.T, path string, roots []string, extra ...string) Request {
	t.Helper()
	scope, err := Resolve(path, roots)
	if err != nil {
		t.Fatal(err)
	}
	return Request{Scope: scope, Roots: roots, Excludes: Merge(CommonRules, extra)}
}

func TestRunnerSearchesEverythingButExcludesAndBinaries(t *testing.T) {
	runner := ripgrep(t)
	main, clone, _ := fixture(t)
	roots := []string{main, clone}
	q := ContentQuery{Pattern: "needle", Output: OutputFiles}
	_ = q.Normalize()
	result, err := runner.Content(context.Background(), request(t, main, roots), q)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, file := range result.Files {
		rel, _ := paths.In(file, paths.Host(main))
		got[rel] = true
	}
	for _, want := range []string{"Assets/Scripts/Player.cs", "Assets/Scripts/Player.cs.meta", ".hidden/secret.txt", "ignored/by-gitignore.txt"} {
		if !got[want] {
			t.Errorf("%s not found in %v", want, result.Files)
		}
	}
	for _, unwanted := range []string{"Library/cache.txt", "bin.dat", "Assets/escape/private.txt"} {
		if got[unwanted] {
			t.Errorf("%s was searched: %v", unwanted, result.Files)
		}
	}
	// Rules of the project and of the call only narrow.
	narrowed, err := runner.Content(context.Background(), request(t, main, roots, "*.meta", "/.hidden/"), q)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range narrowed.Files {
		if strings.HasSuffix(file, ".meta") || strings.Contains(file, ".hidden") {
			t.Errorf("excluded file found: %s", file)
		}
	}
	if len(narrowed.Files) >= len(result.Files) {
		t.Errorf("excludes did not narrow: %v vs %v", narrowed.Files, result.Files)
	}
}

func TestRunnerFollowsLinksIntoSharedProjectsOnly(t *testing.T) {
	runner := ripgrep(t)
	main, clone, _ := fixture(t)
	roots := []string{main, clone}
	q := ContentQuery{Pattern: "needle"}
	_ = q.Normalize()
	result, err := runner.Content(context.Background(), request(t, clone, roots), q)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, line := range result.Matches {
		files = append(files, line.Path)
		if strings.Contains(line.Text, "outside") {
			t.Fatalf("a link out of the projects was followed: %+v", line)
		}
	}
	want := []string{paths.Host(filepath.Join(clone, "Assets/Scripts/Player.cs")), paths.Host(filepath.Join(clone, "Assets/Scripts/Player.cs.meta")),
		paths.Host(filepath.Join(clone, "Own/clone.cs"))}
	if !slices.Equal(files, want) {
		t.Fatalf("files = %v, want %v", files, want)
	}
}

func TestRunnerFindAndLimits(t *testing.T) {
	runner := ripgrep(t)
	main, clone, _ := fixture(t)
	roots := []string{main, clone}
	top := FindQuery{Pattern: "*.json"}
	_ = top.Normalize()
	result, err := runner.Find(context.Background(), request(t, main, roots), top)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Files, []string{paths.Host(filepath.Join(main, "top.json"))}) {
		t.Fatalf("*.json = %v", result.Files)
	}
	any := FindQuery{Pattern: "**/*.json"}
	_ = any.Normalize()
	if result, _ = runner.Find(context.Background(), request(t, main, roots), any); len(result.Files) != 2 {
		t.Fatalf("**/*.json = %v", result.Files)
	}
	limited := ContentQuery{Pattern: "needle", MaxResults: 1}
	_ = limited.Normalize()
	content, err := runner.Content(context.Background(), request(t, main, roots), limited)
	if err != nil || len(content.Matches) != 1 || !content.Truncated {
		t.Fatalf("limit: %+v %v", content, err)
	}
	counts := ContentQuery{Pattern: "needle", Output: OutputCount}
	_ = counts.Normalize()
	if content, err = runner.Content(context.Background(), request(t, filepath.Join(main, "Assets"), roots), counts); err != nil || len(content.Counts) != 2 || content.Counts[0].Count != 1 {
		t.Fatalf("count: %+v %v", content, err)
	}
	broken := ContentQuery{Pattern: "("}
	_ = broken.Normalize()
	if _, err = runner.Content(context.Background(), request(t, main, roots), broken); err == nil {
		t.Fatal("a bad pattern gave no error")
	}
	missing := &Runner{Program: func() (string, error) { return "", ErrMissing }}
	if _, err = missing.Content(context.Background(), request(t, main, roots), limited); err == nil {
		t.Fatal("a missing program gave no error")
	}
}
