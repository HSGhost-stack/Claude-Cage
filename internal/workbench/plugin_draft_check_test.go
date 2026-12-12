package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// writeDraft writes a draft as the plugin studio keeps it: extension.json and
// a server, whose behaviour in tests comes from the TEST_PLUGIN variables
// read by TestMain (see trialSpawn).
func writeDraft(t *testing.T, root, name, target string, permissions []string, extra map[string]any, behaviour string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if permissions == nil {
		permissions = []string{}
	}
	server := map[string]any{"id": "main", "command": []string{"python3", "server.py"}}
	for key, value := range extra {
		server[key] = value
	}
	manifest := map[string]any{"name": name, "version": "0.1.0", "description": "Does a task.", "target": target,
		"permissions": permissions, "contributes": map[string]any{"mcpServers": []any{server}}}
	data, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, hostbridge.DraftManifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.py"), []byte(behaviour), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// trialSpawn runs the test binary as the draft's server. server.py holds
// "VAR=value" lines for TestMain, as TEST_PLUGIN_TOOL=run_command.
func trialSpawn(calls *atomic.Int32) func(ctx context.Context, manifest hostbridge.Manifest, dir string) (*exec.Cmd, func(), error) {
	return func(ctx context.Context, manifest hostbridge.Manifest, dir string) (*exec.Cmd, func(), error) {
		calls.Add(1)
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "TEST_PLUGIN_SERVE=draft")
		if declared, ok := manifest.DeclaredTools(); ok && len(declared) > 0 {
			raw, _ := json.Marshal(declared[0])
			cmd.Env = append(cmd.Env, "TEST_PLUGIN_AS="+string(raw))
		}
		data, _ := os.ReadFile(filepath.Join(dir, "server.py"))
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "TEST_PLUGIN_") {
				cmd.Env = append(cmd.Env, line)
			}
		}
		return cmd, func() {}, nil
	}
}

// studioNext stands in for the plugin studio's own answer.
func studioNext(report map[string]any, calls *atomic.Int32) func(context.Context) (*mcp.CallToolResult, error) {
	return func(context.Context) (*mcp.CallToolResult, error) {
		calls.Add(1)
		data, _ := json.Marshal(report)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
	}
}

func hookReport(t *testing.T, result *mcp.CallToolResult) map[string]any {
	t.Helper()
	text := result.Content[0].(*mcp.TextContent).Text
	if _, rest, found := strings.Cut(text, "\n"); found && strings.HasPrefix(text, "validation failed") {
		text = rest
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		t.Fatalf("not a report: %v\n%s", err, text)
	}
	return report
}

func TestValidateRunsTheFullLoadCheckInTheWorkspace(t *testing.T) {
	drafts := t.TempDir()
	var runs, studio atomic.Int32
	s := &Server{profile: t.TempDir(), draftSourceOverride: drafts, pluginTrialSpawn: trialSpawn(&runs)}
	validate := func(name string) map[string]any {
		t.Helper()
		ok := map[string]any{"ok": true, "name": name, "errors": []any{}, "warnings": []any{}, "tools": []any{}}
		result, err := s.studioCallHook(context.Background(), "plugin_validate", json.RawMessage(`{"name":"`+name+`"}`), studioNext(ok, &studio))
		if err != nil {
			t.Fatal(err)
		}
		return hookReport(t, result)
	}

	writeDraft(t, drafts, "clean", "workspace", nil, nil, "")
	report := validate("clean")
	check, _ := report["load_check"].(map[string]any)
	if report["ok"] != true || check["ran"] != true || check["where"] != "workspace" || runs.Load() != 1 {
		t.Fatalf("clean draft: %v (runs %d)", report, runs.Load())
	}
	if tools, _ := report["tools"].([]any); len(tools) != 1 || tools[0].(map[string]any)["name"] != "draft_where" {
		t.Fatalf("tools are not those the run listed: %v", report["tools"])
	}

	// The bug this fixes: the studio's own checks pass, loading would not.
	writeDraft(t, drafts, "worded", "workspace", nil, nil, "TEST_PLUGIN_DESCRIPTION=Report the folder inside the VM.\n")
	report = validate("worded")
	text, _ := json.Marshal(report["errors"])
	if report["ok"] != false || !strings.Contains(string(text), `field \"description\"`) || !strings.Contains(string(text), `\"vm\"`) || !strings.Contains(string(text), "workspace") {
		t.Fatalf("worded draft: %v", report)
	}

	writeDraft(t, drafts, "clash", "workspace", nil, nil, "TEST_PLUGIN_TOOL=run_command\n")
	if report = validate("clash"); report["ok"] != false || !strings.Contains(string(mustJSON(report["errors"])), "already in use") {
		t.Fatalf("clashing draft: %v", report)
	}

	// No check, no pass.
	if report = validate("missing"); report["ok"] != false || !strings.Contains(string(mustJSON(report["errors"])), "could not run") {
		t.Fatalf("unreadable draft passed: %v", report)
	}

	// A draft for the computer is checked from its declaration and never run.
	before := runs.Load()
	declaration := []any{map[string]any{"name": "local_run", "description": "Runs the task.", "inputSchema": map[string]any{"type": "object"}}}
	writeDraft(t, drafts, "local", "local", nil, map[string]any{"tools": declaration}, "")
	report = validate("local")
	check, _ = report["load_check"].(map[string]any)
	if report["ok"] != true || check["where"] != "declaration" || runs.Load() != before {
		t.Fatalf("local draft: %v (ran %d times)", report, runs.Load()-before)
	}
	worded := []any{map[string]any{"name": "local_run", "description": "Runs in the guest.", "inputSchema": map[string]any{"type": "object"}}}
	writeDraft(t, drafts, "local-worded", "local", nil, map[string]any{"tools": worded}, "")
	report = validate("local-worded")
	if report["ok"] != false || !strings.Contains(string(mustJSON(report["errors"])), "guest") || runs.Load() != before {
		t.Fatalf("worded declaration: %v", report)
	}
	// A failing studio answer is passed on untouched, without running anything.
	studioErr := func(context.Context) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "bad"}}}, nil
	}
	if result, _ := s.studioCallHook(context.Background(), "plugin_validate", json.RawMessage(`{"name":"clean"}`), studioErr); !result.IsError {
		t.Fatal("an error answer was changed")
	}
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

func TestSubmitIsRefusedWhenTheLoadCheckFails(t *testing.T) {
	drafts := t.TempDir()
	var runs, studio atomic.Int32
	s := &Server{profile: t.TempDir(), draftSourceOverride: drafts, pluginTrialSpawn: trialSpawn(&runs)}
	writeDraft(t, drafts, "worded", "workspace", nil, nil, "TEST_PLUGIN_DESCRIPTION=Runs inside the VM.\n")
	submitted := map[string]any{"submitted": true, "id": "worded", "message": "Draft validated and submitted."}
	result, err := s.studioCallHook(context.Background(), "plugin_submit_draft", json.RawMessage(`{"name":"worded"}`), studioNext(submitted, &studio))
	if err != nil || !result.IsError || studio.Load() != 0 {
		t.Fatalf("a failing draft was submitted: %v %v (studio called %d)", result, err, studio.Load())
	}
	writeDraft(t, drafts, "clean", "workspace", nil, nil, "")
	result, err = s.studioCallHook(context.Background(), "plugin_submit_draft", json.RawMessage(`{"name":"clean"}`), studioNext(submitted, &studio))
	if err != nil || result.IsError || studio.Load() != 1 {
		t.Fatalf("a clean draft was not submitted: %v %v", result, err)
	}
}

// draftServer is a server with a draft store and a fake load check, whose
// tools restart into whatever failed says.
func draftServer(t *testing.T) (*Server, string, *atomic.Int32, map[string]bool) {
	t.Helper()
	store := t.TempDir()
	var runs atomic.Int32
	failed := map[string]bool{}
	s := &Server{profile: t.TempDir(), token: randomToken(), origin: "http://localhost:19003", draftStoreOverride: store, pluginTrialSpawn: trialSpawn(&runs)}
	s.hostToolsRestart = func() {
		done := make(chan struct{})
		close(done)
		problems := map[string]string{}
		for name := range failed {
			problems[name] = "工具 x 的 description 用了保留词“vm”"
		}
		s.mu.Lock()
		s.hostTools = &hostTools{cancel: func() {}, done: done, pluginFailed: copyFailed(failed), pluginProblems: problems}
		s.mu.Unlock()
	}
	return s, store, &runs, failed
}

func copyFailed(in map[string]bool) map[string]bool {
	out := map[string]bool{}
	for key, value := range in {
		out[key] = value
	}
	return out
}

func installDraft(t *testing.T, s *Server, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	digest := reviewedDigest(t, s, id)
	rec := httptest.NewRecorder()
	s.installHostPluginDraft(rec, trustedPluginRequest(s, http.MethodPost, "/api/host-tools/drafts/install", `{"id":"`+id+`","digest":"`+digest+`"`+body+`}`))
	return rec
}

func installedVersionText(t *testing.T, s *Server, id string) string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(s.hostPluginDir(), id, "server.py"))
	return string(data)
}

func TestGuestDraftInstallRunsTheLoadCheckFirst(t *testing.T) {
	s, store, runs, _ := draftServer(t)
	writeTestSubmission(t, store, "helper", "workspace", nil, "TEST_PLUGIN_DESCRIPTION=Runs inside the VM.\n")
	rec := installDraft(t, s, "helper", ``)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "保留词") || !strings.Contains(rec.Body.String(), "description") {
		t.Fatalf("a draft that fails to load was installed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(s.hostPluginDir(), "helper")); !os.IsNotExist(err) {
		t.Fatal("the failing draft was put in place")
	}
	if _, err := os.Lstat(filepath.Join(store, "helper")); err != nil {
		t.Fatal("the submission was discarded although nothing was installed")
	}
	writeTestSubmission(t, store, "helper", "workspace", nil, "")
	before := runs.Load()
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("clean draft: %d %s", rec.Code, rec.Body.String())
	}
	if runs.Load() != before+1 {
		t.Fatal("the reviewed copy was not run once before installing")
	}
	// Development mode is available for it, but off until the user turns it on.
	if origin, found := s.pluginOriginOf("helper"); !found || origin.Source != pluginOriginDraft || origin.Kind != hostbridge.KindGuest || origin.Dev || !devModeAvailable(origin, found) {
		t.Fatalf("origin %+v", origin)
	}
}

func TestNewVersionThatFailsToLoadPutsTheOldOneBack(t *testing.T) {
	s, store, _, failed := draftServer(t)
	writeTestSubmission(t, store, "helper", "local", nil, "print('v1')\n")
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.setHostPluginAlways("helper", "", true); err != nil {
		t.Fatal(err)
	}
	// v2 adds a permission, so its install takes the grant back; it then
	// fails to load, so v1 and its grant return.
	writeTestSubmission(t, store, "helper", "local", []string{"files"}, "print('v2')\n")
	failed["helper"] = true
	rec := installDraft(t, s, "helper", `,"replace":true`)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "已恢复旧版本") {
		t.Fatalf("a failing version stayed: %d %s", rec.Code, rec.Body.String())
	}
	if text := installedVersionText(t, s, "helper"); !strings.Contains(text, "v1") {
		t.Fatalf("installed %q", text)
	}
	if !s.hostGrantStore().allowed(hostGrantPlugin+"helper", []string{}) {
		t.Fatal("the old version's grant was not put back")
	}
	if kept, _ := filepath.Glob(filepath.Join(s.profile, "plugins-removed", "helper-*-failed")); len(kept) != 1 {
		t.Fatalf("the failed version was not kept aside: %v", kept)
	}
	if _, err := os.Lstat(filepath.Join(store, "helper")); err != nil {
		t.Fatal("the submission of the refused version was discarded")
	}
}

func TestFailedVersionIsReplacedWithoutAskingTwice(t *testing.T) {
	s, store, _, failed := draftServer(t)
	writeTestSubmission(t, store, "helper", "local", nil, "print('v1')\n")
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	// A working version still needs the user's go-ahead to be replaced.
	writeTestSubmission(t, store, "helper", "local", nil, "print('v2')\n")
	if rec := installDraft(t, s, "helper", ``); rec.Code == http.StatusOK {
		t.Fatal("replaced a working version without being asked")
	}
	// Once it fails to load, the next version replaces it.
	failed["helper"] = true
	s.hostToolsRestart()
	delete(failed, "helper")
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("failed version not replaced: %d %s", rec.Code, rec.Body.String())
	}
	if text := installedVersionText(t, s, "helper"); !strings.Contains(text, "v2") {
		t.Fatalf("installed %q", text)
	}
	// A manifest that no longer reads is a failed version too.
	if err := os.WriteFile(filepath.Join(s.hostPluginDir(), "helper", hostbridge.ManifestFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestSubmission(t, store, "helper", "local", nil, "print('v3')\n")
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("unreadable version not replaced: %d %s", rec.Code, rec.Body.String())
	}
}

func TestHostDraftWithoutDeclarationIsRefused(t *testing.T) {
	s, store, runs, _ := draftServer(t)
	writeTestSubmission(t, store, "helper", "workspace", nil, "")
	manifestPath := filepath.Join(store, "helper", "files", hostbridge.DraftManifestFile)
	var manifest map[string]any
	data, _ := os.ReadFile(manifestPath)
	_ = json.Unmarshal(data, &manifest)
	delete(manifest["contributes"].(map[string]any)["mcpServers"].([]any)[0].(map[string]any), "tools")
	data, _ = json.Marshal(manifest)
	if err := os.WriteFile(manifestPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	before := runs.Load()
	rec := installDraft(t, s, "helper", `,"kind":"host"`)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "声明") {
		t.Fatalf("undeclared host install: %d %s", rec.Code, rec.Body.String())
	}
	if runs.Load() != before {
		t.Fatal("something ran for a plugin meant for the computer")
	}
	// The same draft inside the environment needs no declaration.
	if rec := installDraft(t, s, "helper", `,"kind":"guest"`); rec.Code != http.StatusOK {
		t.Fatalf("guest install: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpgradeKeepsGrantsAndSettingsOnlyWhenUnchanged(t *testing.T) {
	setting := func(id, env, typ string) hostbridge.Setting {
		return hostbridge.Setting{ID: id, Title: id, Type: typ, Env: env}
	}
	manifest := func(kind string, permissions []string, settings ...hostbridge.Setting) hostbridge.Manifest {
		return hostbridge.Manifest{Name: "p", Kind: kind, Permissions: permissions, Contributes: &hostbridge.Contributes{Settings: settings}}
	}
	base := manifest(hostbridge.KindHost, []string{"files"}, setting("key", "KEY", hostbridge.SettingSecret))
	for name, tc := range map[string]struct {
		after          hostbridge.Manifest
		grant, setting bool
	}{
		"same":               {manifest(hostbridge.KindHost, []string{"files"}, setting("key", "KEY", hostbridge.SettingSecret)), true, true},
		"permission added":   {manifest(hostbridge.KindHost, []string{"files", "screen"}, setting("key", "KEY", hostbridge.SettingSecret)), false, true},
		"permission removed": {manifest(hostbridge.KindHost, nil, setting("key", "KEY", hostbridge.SettingSecret)), false, true},
		"moved":              {manifest(hostbridge.KindGuest, []string{"files"}, setting("key", "KEY", hostbridge.SettingSecret)), false, false},
		"network":            {manifest(hostbridge.KindHost, []string{"files", "network"}, setting("key", "KEY", hostbridge.SettingSecret)), false, true},
		"setting env":        {manifest(hostbridge.KindHost, []string{"files"}, setting("key", "TOKEN", hostbridge.SettingSecret)), true, false},
		"setting type":       {manifest(hostbridge.KindHost, []string{"files"}, setting("key", "KEY", hostbridge.SettingString)), true, false},
		"setting added":      {manifest(hostbridge.KindHost, []string{"files"}, setting("key", "KEY", hostbridge.SettingSecret), setting("url", "URL", hostbridge.SettingString)), true, false},
	} {
		if got := grantsCarry(&base, tc.after); got != tc.grant {
			t.Errorf("%s: grants carry = %v", name, got)
		}
		if got := settingsCarry(&base, tc.after); got != tc.setting {
			t.Errorf("%s: settings carry = %v", name, got)
		}
	}
	if grantsCarry(nil, base) || settingsCarry(nil, base) {
		t.Error("a first install carried something")
	}
	// Network permission is like any other: the same set keeps the grant,
	// adding it takes the grant back.
	network := manifest(hostbridge.KindHost, []string{"network"})
	if !grantsCarry(&network, network) {
		t.Error("a plugin declaring the same network permission lost always-allow")
	}
	if none := manifest(hostbridge.KindHost, nil); grantsCarry(&none, network) {
		t.Error("a plugin that now reaches the network kept always-allow")
	}

	// prepareUpgrade applies it, local and remote, and undo restores.
	s := &Server{profile: t.TempDir()}
	grants := s.hostGrantStore()
	_ = grants.grant(hostGrantPlugin+"p", []string{"files"})
	_ = grants.grant(hostGrantRemotePlugin+"p", []string{"files"})
	if kept, _, _ := s.prepareUpgrade("p", &base, base); !kept || len(grants.pluginGrants("p")) != 2 {
		t.Fatal("same permissions lost the grants")
	}
	changed := manifest(hostbridge.KindHost, []string{"files", "input"})
	kept, _, undo := s.prepareUpgrade("p", &base, changed)
	if kept || len(grants.pluginGrants("p")) != 0 {
		t.Fatal("changed permissions kept the grants")
	}
	undo()
	if len(grants.pluginGrants("p")) != 2 {
		t.Fatal("undo did not restore the grants")
	}
}

func TestStaleGrantNeverAllowsNetworkWithoutAsking(t *testing.T) {
	approvals := newHostApprovals()
	asked := 0
	approvals.ask = func(context.Context, string, string) (desktop.Scope, bool) {
		asked++
		return desktop.Once, true
	}
	s := &Server{profile: t.TempDir()}
	approvals.grants = s.hostGrantStore()
	approvals.capabilities = s.hostCapabilityStore()
	// A record left from before the plugin declared network.
	_ = approvals.grants.grant(hostGrantPlugin+"net", []string{})
	approvals.permissions = map[string][]string{"net": {"network"}}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "net", Tool: "fetch", Arguments: "{}"}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("a call reaching the network was allowed without asking (asked %d)", asked)
	}
}

func TestDevModeInstallsOnlyCodeChangesOfAReviewedGuestDraft(t *testing.T) {
	previous := devReloadDelay
	devReloadDelay = 0
	defer func() { devReloadDelay = previous }()
	s, store, _, _ := draftServer(t)
	reloaded := make(chan struct{}, 4)
	restart := s.hostToolsRestart
	s.hostToolsRestart = func() { restart(); reloaded <- struct{}{} }

	// Not installed yet: development mode does nothing.
	writeTestSubmission(t, store, "helper", "workspace", nil, "print('v1')\n")
	if message := s.devReload(context.Background(), "helper"); message != "" {
		t.Fatalf("a draft never reviewed was installed: %s", message)
	}
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	<-reloaded

	// Off by default: a new version waits for review.
	writeTestSubmission(t, store, "helper", "workspace", nil, "print('v2')\n")
	if message := s.devReload(context.Background(), "helper"); message != "" {
		t.Fatalf("development mode was on without the user turning it on: %s", message)
	}
	if err := s.setPluginDevMode("helper", true); err != nil {
		t.Fatal(err)
	}

	// Turned on, and only code changed: installed without review.
	message := s.devReload(context.Background(), "helper")
	if !strings.Contains(message, "installed automatically") {
		t.Fatalf("v2: %s", message)
	}
	select {
	case <-reloaded:
	case <-time.After(10 * time.Second):
		t.Fatal("the tools were not started again")
	}
	if text := installedVersionText(t, s, "helper"); !strings.Contains(text, "v2") {
		t.Fatalf("installed %q", text)
	}
	s.op.Lock() // the reload has finished with the lock
	s.op.Unlock()
	if _, err := os.Lstat(filepath.Join(store, "helper")); !os.IsNotExist(err) {
		t.Fatal("the installed submission was kept")
	}
	if origin, _ := s.pluginOriginOf("helper"); origin.LastVersion != "0.2.0" || origin.LastReload == "" || origin.ReviewedAt == "" {
		t.Fatalf("origin %+v", origin)
	}

	// A new permission waits for review.
	writeTestSubmission(t, store, "helper", "workspace", []string{"files"}, "print('v3')\n")
	if message := s.devReload(context.Background(), "helper"); !strings.Contains(message, "permissions") || !strings.Contains(message, "review") {
		t.Fatalf("v3: %s", message)
	}
	if text := installedVersionText(t, s, "helper"); !strings.Contains(text, "v2") {
		t.Fatal("a permission change was installed without review")
	}
	// The user reviews and installs it: the choice to use development mode stays.
	if rec := installDraft(t, s, "helper", `,"replace":true`); rec.Code != http.StatusOK {
		t.Fatalf("v3: %d %s", rec.Code, rec.Body.String())
	}
	<-reloaded
	if origin, _ := s.pluginOriginOf("helper"); !origin.Dev {
		t.Fatal("a reviewed install of the same draft turned development mode off")
	}
	// Installed on the computer instead, it is off and cannot be turned on.
	writeTestSubmission(t, store, "helper", "workspace", []string{"files"}, "print('v3-host')\n")
	if rec := installDraft(t, s, "helper", `,"replace":true,"kind":"host"`); rec.Code != http.StatusOK {
		t.Fatalf("host: %d %s", rec.Code, rec.Body.String())
	}
	<-reloaded
	if origin, found := s.pluginOriginOf("helper"); origin.Dev || devModeAvailable(origin, found) {
		t.Fatalf("development mode survived moving to the computer: %+v", origin)
	}
	writeTestSubmission(t, store, "helper", "workspace", []string{"files"}, "print('v3-guest')\n")
	if rec := installDraft(t, s, "helper", `,"replace":true,"kind":"guest"`); rec.Code != http.StatusOK {
		t.Fatalf("back to guest: %d %s", rec.Code, rec.Body.String())
	}
	<-reloaded
	if origin, _ := s.pluginOriginOf("helper"); origin.Dev {
		t.Fatal("development mode came back on by itself")
	}
	_ = s.setPluginDevMode("helper", true)

	// Turned off: nothing is installed.
	if err := s.setPluginDevMode("helper", false); err != nil {
		t.Fatal(err)
	}
	writeTestSubmission(t, store, "helper", "workspace", []string{"files"}, "print('v4')\n")
	if message := s.devReload(context.Background(), "helper"); message != "" {
		t.Fatalf("development mode off: %s", message)
	}
	_ = s.setPluginDevMode("helper", true)

	// Busy: left for review.
	s.op.Lock()
	message = s.devReload(context.Background(), "helper")
	s.op.Unlock()
	if !strings.Contains(message, "busy") {
		t.Fatalf("busy: %s", message)
	}
}

func TestDevModeIsNeverForPluginsOnTheComputerOrFromElsewhere(t *testing.T) {
	s, store, _, _ := draftServer(t)
	writeTestSubmission(t, store, "local", "local", nil, "print('v1')\n")
	if rec := installDraft(t, s, "local", ``); rec.Code != http.StatusOK {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.setPluginDevMode("local", true); err == nil {
		t.Fatal("development mode was turned on for a plugin on the computer")
	}
	writeTestSubmission(t, store, "local", "local", nil, "print('v2')\n")
	if message := s.devReload(context.Background(), "local"); message != "" {
		t.Fatalf("a plugin on the computer was reloaded: %s", message)
	}
	// Installed from a draft as guest, then replaced from the market.
	writeTestSubmission(t, store, "worker", "workspace", nil, "print('v1')\n")
	if rec := installDraft(t, s, "worker", ``); rec.Code != http.StatusOK {
		t.Fatalf("worker: %d %s", rec.Code, rec.Body.String())
	}
	s.recordPluginOrigin("worker", pluginOriginMarket, hostbridge.KindGuest)
	writeTestSubmission(t, store, "worker", "workspace", nil, "print('v2')\n")
	if message := s.devReload(context.Background(), "worker"); message != "" {
		t.Fatalf("a market plugin was reloaded from a draft: %s", message)
	}
}

func TestReviewShowsChangesSinceTheInstalledVersion(t *testing.T) {
	s, store, _, _ := draftServer(t)
	writeTestSubmission(t, store, "helper", "workspace", nil, "print('v1')\n")
	if err := os.WriteFile(filepath.Join(store, "helper", "files", "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := installDraft(t, s, "helper", ``); rec.Code != http.StatusOK {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	writeTestSubmission(t, store, "helper", "workspace", []string{"files"}, "print('v2')\n")
	if err := os.WriteFile(filepath.Join(store, "helper", "files", "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(store, "helper", "files", "old.txt"))
	rec := httptest.NewRecorder()
	s.getHostPluginDrafts(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/drafts", nil))
	var list pluginDraftsListView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Drafts) != 1 {
		t.Fatalf("%v %s", err, rec.Body.String())
	}
	draft := list.Drafts[0]
	changes := draft.Changes
	if changes == nil || changes.PreviousVersion != "0.2.0" || changes.PreviousKind != hostbridge.KindGuest {
		t.Fatalf("changes %+v", changes)
	}
	status := map[string]string{}
	for _, file := range changes.Files {
		status[file.Path] = file.Status
	}
	if status["server.py"] != "changed" || status["new.txt"] != "added" || status["old.txt"] != "removed" || status[hostbridge.DraftManifestFile] != "changed" {
		t.Fatalf("files %v", status)
	}
	if len(changes.PermissionsAdded) != 1 || changes.PermissionsAdded[0] != "files" || len(changes.PermissionsRemoved) != 0 {
		t.Fatalf("permissions %+v", changes)
	}
	if !draft.Declared || draft.DevMode {
		t.Fatalf("declared %v dev %v (development mode is off by default)", draft.Declared, draft.DevMode)
	}
	// The manifest compares in one form, so only real changes differ.
	rec = httptest.NewRecorder()
	s.getHostPluginDraftFile(rec, trustedPluginRequest(s, http.MethodGet, "/api/host-tools/drafts/file?id=helper&path=extension.json", ""))
	var file struct {
		InstalledContent string `json:"installed_content"`
		CompareContent   string `json:"compare_content"`
		Changed          bool   `json:"changed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || !file.Changed {
		t.Fatalf("%v %s", err, rec.Body.String())
	}
	if !strings.Contains(file.CompareContent, `"files"`) || strings.Contains(file.InstalledContent, `"files"`) || !strings.Contains(file.InstalledContent, `"target": "workspace"`) {
		t.Fatalf("manifest forms:\n%s\n---\n%s", file.InstalledContent, file.CompareContent)
	}
}

func TestConversationDraftNeedsReviewWhenCapabilitiesChange(t *testing.T) {
	before := hostbridge.Manifest{Name: "adapter", Kind: hostbridge.KindGuest, Roles: []string{"conversations"}, Contributes: &hostbridge.Contributes{
		Conversations: []hostbridge.ConversationsApp{{App: "demo", Sources: []hostbridge.ConversationSource{{ID: "desktop", Kind: "desktop"}}}},
	}}
	if !strings.Contains(draftForm(before), `"conversations"`) || !strings.Contains(draftForm(before), `"roles"`) {
		t.Fatal("the review diff must preserve the installed role")
	}
	if changes := devSurfaceChanges(before, before); len(changes) != 0 {
		t.Fatalf("unchanged capabilities: %v", changes)
	}
	after := before
	after.Contributes = &hostbridge.Contributes{Conversations: []hostbridge.ConversationsApp{{App: "demo", Sources: []hostbridge.ConversationSource{{ID: "desktop", Kind: "desktop", Continue: &hostbridge.ConversationContinue{Send: true}}}}}}
	if changes := devSurfaceChanges(before, after); len(changes) != 1 || changes[0] != "conversations" {
		t.Fatalf("sending must require review: %v", changes)
	}
}
