package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const declaredSchema = `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`

// declaredManifest is a host plugin manifest whose one server declares tools.
func declaredManifest(tools string) string {
	return `{"name":"declared","version":"1.0.0","description":"d","kind":"host","permissions":[],
	"engines":{"cage":">=0.2.2"},
	"contributes":{"mcpServers":[{"id":"main","command":["run.sh"],"tools":` + tools + `}]}}`
}

func TestToolDeclarationsAreChecked(t *testing.T) {
	good := `[{"name":"repeat_text","description":"Repeat the given text.","inputSchema":` + declaredSchema + `}]`
	if m, err := parseManifest([]byte(declaredManifest(good))); err != nil {
		t.Fatalf("good declaration: %v", err)
	} else if tools, ok := m.DeclaredTools(); !ok || len(tools) != 1 || tools[0].Name != "repeat_text" {
		t.Fatalf("declared %v %v", tools, ok)
	}
	if m, err := parseManifest([]byte(declaredManifest(`[]`))); err != nil {
		t.Fatalf("an empty declaration says the plugin offers no tools: %v", err)
	} else if _, ok := m.DeclaredTools(); !ok {
		t.Fatal("an empty list is still a declaration")
	}
	many := make([]string, maxDeclaredTools+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"name":"t%d","inputSchema":{"type":"object"}}`, i)
	}
	for name, tc := range map[string]struct{ manifest, want string }{
		"unknown field":   {declaredManifest(`[{"name":"a","inputSchema":{"type":"object"},"extra":1}]`), "unknown field"},
		"repeated":        {declaredManifest(`[{"name":"a","inputSchema":{"type":"object"}},{"name":"a","inputSchema":{"type":"object"}}]`), "declared twice"},
		"bad name":        {declaredManifest(`[{"name":"a b","inputSchema":{"type":"object"}}]`), "name"},
		"no schema":       {declaredManifest(`[{"name":"a"}]`), "inputSchema is missing"},
		"string schema":   {declaredManifest(`[{"name":"a","inputSchema":{"type":"string"}}]`), `"type": "object"`},
		"output schema":   {declaredManifest(`[{"name":"a","inputSchema":{"type":"object"},"outputSchema":{"type":"array"}}]`), "outputSchema"},
		"too many":        {declaredManifest("[" + strings.Join(many, ",") + "]"), "at most"},
		"reserved word":   {declaredManifest(`[{"name":"a","inputSchema":{"type":"object","properties":{"p":{"type":"string","description":"a path in the VM"}}}}]`), `field inputSchema.properties.p.description, mentions "vm"`},
		"old engine":      {strings.Replace(declaredManifest(`[]`), ">=0.2.2", ">=0.2.0", 1), "at least 0.2.2"},
		"proxy and tools": {`{"name":"fwd","version":"1.0.0","description":"d","kind":"host","permissions":[],"engines":{"cage":">=0.2.2"},"contributes":{"mcpServers":[{"id":"fwd","proxy":{"host":"127.0.0.1","port":1234},"tools":[]}]}}`, "not declared"},
	} {
		_, err := parseManifest([]byte(tc.manifest))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	// A declaration that breaks the wording rules says where and how to fix it.
	_, err := parseManifest([]byte(declaredManifest(`[{"name":"a","description":"Runs in the guest.","inputSchema":{"type":"object"}}]`)))
	var wording *WordingError
	if !errors.As(err, &wording) || wording.Tool != "a" || wording.Field != "description" || wording.Word != "guest" {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "workspace") {
		t.Errorf("no suggestion in %q", err)
	}
}

func TestEveryReservedWordHasANeutralSuggestion(t *testing.T) {
	for _, word := range reservedWords {
		for _, suggestion := range []string{WordingSuggestion(word), WordingSuggestionZH(word)} {
			if suggestion == "" || suggestion == WordingSuggestion("") {
				t.Errorf("%q has no suggestion of its own", word)
			}
			if found, hit := CheckTextWording(suggestion); hit {
				t.Errorf("suggestion for %q itself mentions %q: %s", word, found, suggestion)
			}
		}
	}
}

func TestListedToolsThatCannotBeOfferedAreRefused(t *testing.T) {
	m := Manifest{Name: "p"}
	bad := &mcp.Tool{Name: "bad", InputSchema: map[string]any{"type": "string"}}
	if err := checkListedTools(m, []*mcp.Tool{bad}); err == nil || !strings.Contains(err.Error(), "cannot be offered") {
		t.Fatalf("got %v", err)
	}
	ok := &mcp.Tool{Name: "ok", InputSchema: map[string]any{"type": "object"}}
	if err := checkListedTools(m, []*mcp.Tool{ok, ok}); err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("got %v", err)
	}
	if err := checkListedTools(m, []*mcp.Tool{ok}); err != nil {
		t.Fatal(err)
	}
}

func TestWordingFailuresNameToolFieldWordAndSuggestion(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "worded", "worded")
	writePlugin(t, root, "prompted", "prompt_worded")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, failures := LoadPlugins(ctx, root, LoadOptions{})
	var tool, prompt *WordingError
	for _, failure := range failures {
		var w *WordingError
		if errors.As(failure, &w) {
			if w.Prompt {
				prompt = w
			} else {
				tool = w
			}
		}
	}
	if tool == nil || tool.Plugin != "worded" || tool.Tool != "repeat_text" || tool.Field != "description" || tool.Word != "vm" {
		t.Fatalf("tool failure %+v in %v", tool, failures)
	}
	if prompt == nil || prompt.Tool != "bad_prompt" || prompt.Field != "description" {
		t.Fatalf("prompt failure %+v in %v", prompt, failures)
	}
	if !strings.Contains(tool.Detail(), `say "workspace"`) || strings.Contains(tool.Detail(), "plugin worded") {
		t.Errorf("detail %q", tool.Detail())
	}
}

// probeTools runs the test plugin of kind once and returns what it lists.
func probeTools(t *testing.T, kind string) []*mcp.Tool {
	t.Helper()
	dir := writePlugin(t, t.TempDir(), "probe", kind)
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tools, _, err := Probe(ctx, manifest, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

// declare writes the tools into the plugin's manifest as its declaration.
func declare(t *testing.T, dir string, tools []*mcp.Tool, kind string) {
	t.Helper()
	var declared []DeclaredTool
	for _, tool := range tools {
		data, _ := json.Marshal(tool)
		var d DeclaredTool
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatal(err)
		}
		declared = append(declared, d)
	}
	if declared == nil {
		declared = []DeclaredTool{}
	}
	name := filepath.Base(dir)
	manifest := Manifest{Name: name, Version: "1.0.0", Description: "d", Kind: kind, Permissions: []string{}, Engines: &Engines{Cage: ">=0.2.2"},
		Contributes: &Contributes{MCPServers: []MCPServer{{ID: "main", Command: []string{"run.sh"}, Tools: &declared}}}}
	data, _ := json.Marshal(manifest)
	if _, err := parseManifest(data); err != nil {
		t.Fatalf("declaration does not parse: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPluginIsRefusedWhenItsToolsDifferFromItsDeclaration(t *testing.T) {
	listed := probeTools(t, "plain")
	if len(listed) != 1 {
		t.Fatalf("listed %d tools", len(listed))
	}
	changedDescription := *listed[0]
	changedDescription.Description = "Something else."
	changedSchema := *listed[0]
	changedSchema.InputSchema = map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "number"}}}
	invented := &mcp.Tool{Name: "invented", InputSchema: map[string]any{"type": "object"}}
	for name, tc := range map[string]struct {
		tools []*mcp.Tool
		want  []string
	}{
		"matches":     {listed, nil},
		"description": {[]*mcp.Tool{&changedDescription}, []string{"tool repeat_text: description differs", `declared "Something else."`}},
		"schema":      {[]*mcp.Tool{&changedSchema}, []string{"inputSchema.properties.text.type differs", `declared "number"`, `offered "string"`}},
		"undeclared":  {nil, []string{"tool repeat_text is offered but not declared"}},
		"missing":     {append(listed, invented), []string{"tool invented is declared but not offered"}},
	} {
		root := t.TempDir()
		dir := writePlugin(t, root, "declared", "plain")
		declare(t, dir, tc.tools, KindHost)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		plugins, failures := LoadPlugins(ctx, root, LoadOptions{})
		cancel()
		for _, plugin := range plugins {
			plugin.Close()
		}
		if tc.want == nil {
			if len(failures) != 0 || len(plugins) != 1 {
				t.Errorf("%s: plugins %d failures %v", name, len(plugins), failures)
			}
			continue
		}
		var declaration *DeclarationError
		if len(plugins) != 0 || len(failures) != 1 || !errors.As(failures[0], &declaration) {
			t.Errorf("%s: plugins %d failures %v", name, len(plugins), failures)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(failures[0].Error(), want) {
				t.Errorf("%s: %q does not say %q", name, failures[0], want)
			}
		}
	}
}

func TestPluginWithoutDeclarationLoadsAsBefore(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "plain", "plain")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	plugins, failures := LoadPlugins(ctx, root, LoadOptions{})
	for _, plugin := range plugins {
		defer plugin.Close()
	}
	if len(plugins) != 1 || len(failures) != 0 {
		t.Fatalf("plugins %d failures %v", len(plugins), failures)
	}
	if _, declared := plugins[0].Manifest.DeclaredTools(); declared {
		t.Fatal("no declaration expected")
	}
}

func TestProbeStopsTheProgram(t *testing.T) {
	dir := writePlugin(t, t.TempDir(), "probe", "plain")
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	var started *exec.Cmd
	spawn := func(context.Context) (*exec.Cmd, error) {
		started = exec.Command(filepath.Join(dir, "run.sh"))
		return started, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tools, _, err := Probe(ctx, manifest, dir, spawn, nil)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools %v err %v", tools, err)
	}
	if started == nil || started.ProcessState == nil {
		t.Fatal("the program was not waited for after the probe")
	}
	worded := writePlugin(t, t.TempDir(), "worded", "worded")
	wordedManifest, _ := LoadManifest(worded)
	if _, _, err := Probe(ctx, wordedManifest, worded, nil, nil); err == nil {
		t.Fatal("probe passed a plugin that loading refuses")
	}
}

func TestCallHookWrapsOnlyTheModelsCalls(t *testing.T) {
	root := t.TempDir()
	writePlugin(t, root, "repeater", "plain")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var seen []string
	hook := func(ctx context.Context, tool string, arguments json.RawMessage, next func(context.Context) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error) {
		seen = append(seen, tool)
		result, err := next(ctx)
		if err == nil {
			result.Content = append(result.Content, &mcp.TextContent{Text: "checked"})
		}
		return result, err
	}
	plugins, failures := LoadPlugins(ctx, root, LoadOptions{CallHooks: map[string]CallHook{"repeater": hook}})
	if len(plugins) != 1 || len(failures) != 0 {
		t.Fatalf("plugins %d failures %v", len(plugins), failures)
	}
	defer plugins[0].Close()
	result, err := plugins[0].CallForModel(ctx, "repeat_text", json.RawMessage(`{"text":"ab"}`))
	if err != nil {
		t.Fatal(err)
	}
	last, _ := result.Content[len(result.Content)-1].(*mcp.TextContent)
	if last == nil || last.Text != "checked" || len(seen) != 1 {
		t.Fatalf("hook not applied: %v %v", seen, result.Content)
	}
	if _, err := plugins[0].CallFromView(ctx, "repeat_text", json.RawMessage(`{"text":"ab"}`), 0); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatal("the hook wrapped a call from the plugin's page")
	}
}
