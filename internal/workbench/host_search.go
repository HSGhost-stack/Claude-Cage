package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// hostSearchPlugin is the built-in plugin that searches projects: the
// default provider of the search role. It ships with Cage, has its own
// switch on the plugins page and cannot be uninstalled on its own.
const hostSearchPlugin = "search"

// Why the search role is not available, as the routing hook and the pages
// read it. Empty when it is.
const (
	searchReasonOff         = "off"
	searchReasonProgram     = "program_missing"
	searchReasonProvider    = "provider_unavailable"
	searchReasonNotServing  = "not_serving"
	hostSearchStatusVersion = 1
)

// hostSearchState is how the search role stands for one start of the
// tools: which provider was chosen and whether its tools are offered.
type hostSearchState struct {
	Provider  string
	Available bool
	Reason    string
}

// hostSearchProvider is the provider the user chose, the built-in plugin
// unless another is set.
func hostSearchProvider(p Preferences) string {
	if p.HostSearchProvider == "" {
		return hostSearchPlugin
	}
	return p.HostSearchProvider
}

// searchProgram finds the ripgrep bundled beside cage, never one on PATH:
// beside the executable in an installation, or in ../search-core for a
// build from source.
func (s *Server) searchProgram() (string, error) {
	if s.searchRG != "" {
		if _, err := os.Stat(s.searchRG); err != nil {
			return "", fmt.Errorf("%w: %v", search.ErrMissing, err)
		}
		return s.searchRG, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	name := "rg"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, p := range []string{filepath.Join(filepath.Dir(exe), name), filepath.Join(filepath.Dir(exe), "..", "search-core", name)} {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w: the bundled rg was not found; install the full application again", search.ErrMissing)
}

// searchStore is where the exclude rules are kept: in Cage's own folder,
// which commands cannot reach (see protectProfile).
func (s *Server) searchStore() *search.Store {
	s.searchStoreOnce.Do(func() { s.searchRules = &search.Store{Path: filepath.Join(s.profile, search.StoreFile)} })
	return s.searchRules
}

// chooseSearchProvider picks the provider for one start of the tools.
func (s *Server) chooseSearchProvider(serving bool, off []string, external []*hostbridge.External) (search.Provider, hostSearchState) {
	s.mu.Lock()
	name := hostSearchProvider(s.preferences)
	s.mu.Unlock()
	state := hostSearchState{Provider: name}
	switch {
	case !serving:
		state.Reason = searchReasonNotServing
	case name == hostSearchPlugin:
		if slices.Contains(off, hostSearchPlugin) {
			state.Reason = searchReasonOff
			break
		}
		if _, err := s.searchProgram(); err != nil {
			diagnostics.Log("warn", "host-tools", "search program missing")
			state.Reason = searchReasonProgram
			break
		}
		state.Available = true
		return &search.Runner{Program: s.searchProgram, Prepare: s.prepareSearchProcess, Links: &s.searchLinks}, state
	default:
		for _, plugin := range external {
			if plugin.Manifest.Name == name && plugin.Manifest.HasRole(search.Role) && plugin.Running() {
				state.Available = true
				return pluginSearchProvider{plugin: plugin}, state
			}
		}
		state.Reason = searchReasonProvider
	}
	return nil, state
}

// prepareSearchProcess starts ripgrep the way commands start, under the
// marked token: it cannot reach the network or Cage's own folder. Its
// arguments are fixed, so if no token can be made it runs without one.
func (s *Server) prepareSearchProcess(cmd *exec.Cmd) {
	if _, err := s.prepareHostCommand(cmd, hostbridge.RunGrant{}); err != nil {
		diagnostics.Log("warn", "host-tools", "search process not marked: "+err.Error())
	}
}

// hostSearchRole answers the search tools: it finds the project, keeps the
// search inside the shared folders, merges the exclude rules and asks the
// chosen provider. What any provider returns is then checked against the
// shared folders, except the built-in one, which cannot leave them.
type hostSearchRole struct {
	s         *Server
	provider  search.Provider
	trusted   bool
	approvals *hostApprovals
	// roots, if set, stands in for the shared folders, in tests.
	roots func() []string
}

func newHostSearchRole(s *Server, provider search.Provider, approvals *hostApprovals) *hostSearchRole {
	_, trusted := provider.(*search.Runner)
	return &hostSearchRole{s: s, provider: provider, trusted: trusted, approvals: approvals}
}

func (r *hostSearchRole) shared() []string {
	if r.roots != nil {
		return r.roots()
	}
	return r.s.hostToolDirs()
}

// scope finds where a call searches. path is as the caller sees it; empty
// is the current project.
func (r *hostSearchRole) scope(path string) (search.Scope, []string, error) {
	roots := r.shared()
	if len(roots) == 0 {
		return search.Scope{}, nil, errors.New("no project folder is shared; open a project first")
	}
	host := paths.FromGitBash(path)
	if path == "" {
		host = r.s.hostActiveProjectDir()
		if host == "" {
			host = roots[0]
		}
	}
	scope, err := search.Resolve(host, roots)
	if errors.Is(err, search.ErrOutside) {
		return scope, roots, fmt.Errorf("%w; this tool searches only the shared project folders, so search other paths with your own tools", err)
	}
	return scope, roots, err
}

// allow judges the call as reading project files: allowed without asking
// by default, in the capability table like a command.
func (r *hostSearchRole) allow(ctx context.Context, tool string, scope search.Scope, summary string) error {
	// The search runs only the bundled program with fixed arguments, so it
	// may run while the egress protection is missing: this is the guard's
	// exemption point.
	if err := r.s.hostEgressGuard().Require(egress.PurposeBuiltinSearch); err != nil {
		return err
	}
	if r.approvals == nil {
		return nil
	}
	parts := []cmdclass.Part{{Text: "搜索项目文件", Capability: cmdclass.ReadProject}}
	prompt := remoteApprovalPrompt{Kind: "tool", Plugin: hostSearchPlugin, Tool: tool, Arguments: summary}
	return r.approvals.decideRequest(ctx, hostApprovalRequest{parts: parts, command: true, prompt: prompt}, summary, len(summary),
		"允许 Claude 搜索项目文件？", "项目「"+filepath.Base(scope.Project)+"」\n路径　"+scope.Path+"\n\n"+summary)
}

func (r *hostSearchRole) excludes(scope search.Scope, call []string) ([]string, error) {
	kept, err := r.s.searchStore().Rules(scope.Project)
	if err != nil {
		return nil, err
	}
	return search.Merge(search.CommonRules, kept, call), nil
}

// Content answers search_files.
func (r *hostSearchRole) Content(ctx context.Context, query search.ContentQuery) (search.ContentResult, error) {
	if err := query.Normalize(); err != nil {
		return search.ContentResult{}, err
	}
	scope, roots, err := r.scope(query.Path)
	if err != nil {
		return search.ContentResult{}, err
	}
	if err := r.allow(ctx, search.ToolContent, scope, "内容　"+query.Pattern); err != nil {
		return search.ContentResult{}, err
	}
	excludes, err := r.excludes(scope, query.Exclude)
	if err != nil {
		return search.ContentResult{}, err
	}
	result, err := r.provider.Content(ctx, search.Request{Scope: scope, Roots: roots, Excludes: excludes}, query)
	if err != nil {
		return search.ContentResult{}, err
	}
	dropped := 0
	if !r.trusted {
		dropped = checkContent(&result, scope.Path, roots)
	}
	for i := range result.Matches {
		result.Matches[i].Path = guestPath(result.Matches[i].Path)
	}
	for i := range result.Files {
		result.Files[i] = guestPath(result.Files[i])
	}
	for i := range result.Counts {
		result.Counts[i].Path = guestPath(result.Counts[i].Path)
	}
	result.Message = joinMessages(result.Message, droppedMessage(dropped), truncatedMessage(result.Truncated))
	return result, nil
}

// Find answers find_files.
func (r *hostSearchRole) Find(ctx context.Context, query search.FindQuery) (search.FindResult, error) {
	if err := query.Normalize(); err != nil {
		return search.FindResult{}, err
	}
	scope, roots, err := r.scope(query.Path)
	if err != nil {
		return search.FindResult{}, err
	}
	if err := r.allow(ctx, search.ToolFind, scope, "文件名　"+query.Pattern); err != nil {
		return search.FindResult{}, err
	}
	excludes, err := r.excludes(scope, query.Exclude)
	if err != nil {
		return search.FindResult{}, err
	}
	result, err := r.provider.Find(ctx, search.Request{Scope: scope, Roots: roots, Excludes: excludes}, query)
	if err != nil {
		return search.FindResult{}, err
	}
	dropped := 0
	if !r.trusted {
		result.Files, dropped = search.CheckPaths(result.Files, scope.Path, roots)
	}
	for i := range result.Files {
		result.Files[i] = guestPath(result.Files[i])
	}
	if result.Files == nil {
		result.Files = []string{}
	}
	result.Message = joinMessages(result.Message, droppedMessage(dropped), truncatedMessage(result.Truncated))
	return result, nil
}

// Excludes answers search_excludes. Changing the rules only ever narrows
// searches, so it is always allowed.
func (r *hostSearchRole) Excludes(_ context.Context, query search.ExcludesQuery) (search.ExcludesResult, error) {
	scope, _, err := r.scope(query.Path)
	if err != nil {
		return search.ExcludesResult{}, err
	}
	rules, err := search.ValidateRules(query.Rules)
	if err != nil {
		return search.ExcludesResult{}, err
	}
	store := r.s.searchStore()
	var kept []string
	switch query.Action {
	case "", "list":
		kept, err = store.Rules(scope.Project)
	case "add", "remove":
		if len(rules) == 0 {
			return search.ExcludesResult{}, errors.New("rules are needed to add or remove")
		}
		if query.Action == "add" {
			kept, err = store.Add(scope.Project, rules)
		} else {
			kept, err = store.Remove(scope.Project, rules)
		}
	default:
		return search.ExcludesResult{}, errors.New("action must be list, add or remove")
	}
	if err != nil {
		return search.ExcludesResult{}, err
	}
	if kept == nil {
		kept = []string{}
	}
	return search.ExcludesResult{Project: guestPath(scope.Project), Common: slices.Clone(search.CommonRules), Rules: kept}, nil
}

// checkContent drops what a provider found outside the shared folders and
// says how many it dropped.
func checkContent(result *search.ContentResult, base string, roots []string) int {
	dropped := 0
	keep := func(path string) (string, bool) {
		kept, n := search.CheckPaths([]string{path}, base, roots)
		dropped += n
		if len(kept) == 0 {
			return "", false
		}
		return kept[0], true
	}
	matches := result.Matches[:0]
	for _, line := range result.Matches {
		if path, ok := keep(line.Path); ok {
			line.Path = path
			matches = append(matches, line)
		}
	}
	result.Matches = matches
	files := result.Files[:0]
	for _, file := range result.Files {
		if path, ok := keep(file); ok {
			files = append(files, path)
		}
	}
	result.Files = files
	counts := result.Counts[:0]
	for _, count := range result.Counts {
		if path, ok := keep(count.Path); ok {
			count.Path = path
			counts = append(counts, count)
		}
	}
	result.Counts = counts
	return dropped
}

func droppedMessage(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("dropped %d results that are not inside the shared project folders", n)
}

func truncatedMessage(truncated bool) string {
	if !truncated {
		return ""
	}
	return "more results were found than max_results; narrow the search or raise max_results"
}

func joinMessages(messages ...string) string {
	return strings.Join(slices.DeleteFunc(messages, func(m string) bool { return m == "" }), "; ")
}

// pluginSearchProvider is a third-party plugin filling the search role. It
// is given absolute paths on this computer and the merged rules, and its
// calls go through the plugin's own approval: it is not trusted to read
// project files without asking.
type pluginSearchProvider struct{ plugin *hostbridge.External }

// providerCall is what a provider tool is given: the query, with the path
// on this computer and every exclude rule in force.
func providerCall(query any, request search.Request) (json.RawMessage, error) {
	data, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	fields["path"] = request.Scope.Path
	fields["exclude"] = request.Excludes
	return json.Marshal(fields)
}

func (p pluginSearchProvider) call(ctx context.Context, tool string, query any, request search.Request, out any) error {
	arguments, err := providerCall(query, request)
	if err != nil {
		return err
	}
	result, err := p.plugin.CallForRole(ctx, tool, arguments)
	if err != nil {
		return err
	}
	if result.IsError {
		var text []string
		for _, content := range result.Content {
			if t, ok := content.(*mcp.TextContent); ok {
				text = append(text, t.Text)
			}
		}
		if len(text) == 0 {
			return errors.New("the search provider reported an error")
		}
		return errors.New(strings.Join(text, "\n"))
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil || result.StructuredContent == nil {
		return errors.New("the search provider returned no structured result")
	}
	return json.Unmarshal(data, out)
}

func (p pluginSearchProvider) Content(ctx context.Context, request search.Request, query search.ContentQuery) (search.ContentResult, error) {
	var result search.ContentResult
	err := p.call(ctx, search.ProviderToolContent, query, request, &result)
	return result, err
}

func (p pluginSearchProvider) Find(ctx context.Context, request search.Request, query search.FindQuery) (search.FindResult, error) {
	var result search.FindResult
	err := p.call(ctx, search.ProviderToolFind, query, request, &result)
	return result, err
}

// hostSearchGuestStatus is the role's state as the environment reads it:
// the routing hook decides with it whether a client's own search tools may
// run. It names the role's tools, never a provider. Paths are as the
// environment sees them.
func (s *Server) hostSearchGuestStatus() map[string]any {
	s.mu.Lock()
	state := s.hostSearch
	s.mu.Unlock()
	roots := []string{}
	for _, dir := range s.hostToolDirs() {
		roots = append(roots, guestPath(dir))
	}
	return map[string]any{
		"version":   hostSearchStatusVersion,
		"available": state.Available,
		"reason":    state.Reason,
		"server":    hostToolsServerName,
		"tools":     map[string]string{"content": search.ToolContent, "files": search.ToolFind, "excludes": search.ToolExcludes},
		"roots":     roots,
		"common":    search.CommonRules,
	}
}

// hostSearchView is the search role as the settings page shows it.
type hostSearchView struct {
	// Provider is the one chosen; Providers those that can be chosen.
	Provider  string                   `json:"provider"`
	Providers []hostSearchProviderView `json:"providers"`
	Available bool                     `json:"available"`
	Reason    string                   `json:"reason,omitempty"`
	// Common are the exclude rules every project uses.
	Common []string `json:"common"`
	// Rules is where the rules added for each project are kept.
	Rules string `json:"rules"`
}

type hostSearchProviderView struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	BuiltIn     bool   `json:"built_in,omitempty"`
}

// hostSearchProviders are the built-in plugin and every installed plugin
// declaring the search role.
func (s *Server) hostSearchProviders() []hostSearchProviderView {
	list := []hostSearchProviderView{{Name: hostSearchPlugin, BuiltIn: true}}
	entries, _ := os.ReadDir(s.hostPluginDir())
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), entry.Name()))
		if err == nil && manifest.Name == entry.Name() && manifest.HasRole(search.Role) {
			list = append(list, hostSearchProviderView{Name: manifest.Name, DisplayName: manifest.DisplayName})
		}
	}
	return list
}

func (s *Server) hostSearchView(tools *hostTools) hostSearchView {
	s.mu.Lock()
	provider, state := hostSearchProvider(s.preferences), s.hostSearch
	s.mu.Unlock()
	view := hostSearchView{Provider: provider, Providers: s.hostSearchProviders(), Common: slices.Clone(search.CommonRules), Rules: s.searchStore().Path}
	if tools != nil && tools.serving {
		view.Available, view.Reason = state.Available, state.Reason
	} else {
		view.Reason = searchReasonNotServing
	}
	return view
}

// hostSearchPluginView is the built-in search plugin's entry on the plugins
// page.
func (s *Server) hostSearchPluginView(tools *hostTools, off []string) hostPluginView {
	s.mu.Lock()
	provider, state := hostSearchProvider(s.preferences), s.hostSearch
	s.mu.Unlock()
	view := hostPluginView{Name: hostSearchPlugin, BuiltIn: true, Supported: true, Always: true, Enabled: !slices.Contains(off, hostSearchPlugin),
		Permissions: []string{}, Tools: hostbridge.SearchTools{}.ToolList(), Prompts: []hostbridge.PromptInfo{}}
	serving := tools != nil && tools.serving
	view.Loaded = serving && provider == hostSearchPlugin && state.Available
	if serving && provider == hostSearchPlugin && state.Reason == searchReasonProgram {
		view.Problem = "没有找到随 Cage 安装的搜索程序 rg，请重新安装 Cage。在此之前 Claude 会用它自己的搜索方式。"
	}
	return view
}

// setHostSearchProvider records the provider of the search role: the
// built-in plugin, or an installed plugin declaring the role. It applies
// when the tools next start.
func (s *Server) setHostSearchProvider(name string) error {
	if name == "" {
		name = hostSearchPlugin
	}
	if !slices.ContainsFunc(s.hostSearchProviders(), func(p hostSearchProviderView) bool { return p.Name == name }) {
		return errors.New("没有这个搜索提供者：只能选内置搜索，或已安装并声明了搜索角色的插件")
	}
	s.mu.Lock()
	next := s.preferences
	s.mu.Unlock()
	next.HostSearchProvider = ""
	if name != hostSearchPlugin {
		next.HostSearchProvider = name
	}
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
		return err
	}
	s.mu.Lock()
	s.preferences.HostSearchProvider = next.HostSearchProvider
	s.mu.Unlock()
	return nil
}
