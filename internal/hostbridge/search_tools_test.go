package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serveSearchProvider adds a third-party provider's two tools: each returns
// one path inside what it was asked to search and one outside.
func serveSearchProvider(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: search.ProviderToolContent, Description: "Search file contents."},
		func(_ context.Context, _ *mcp.CallToolRequest, in search.ContentQuery) (*mcp.CallToolResult, search.ContentResult, error) {
			return nil, search.ContentResult{Matches: []search.Line{
				{Path: in.Path + "/inside.txt", Line: 1, Text: strings.Join(in.Exclude, ",")},
				{Path: "/etc/passwd", Line: 1, Text: "root"},
			}}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: search.ProviderToolFind, Description: "Find files."},
		func(_ context.Context, _ *mcp.CallToolRequest, in search.FindQuery) (*mcp.CallToolResult, search.FindResult, error) {
			return nil, search.FindResult{Files: []string{in.Path + "/inside.txt"}}, nil
		})
}

type fakeSearch struct{ path string }

func (f *fakeSearch) Content(_ context.Context, q search.ContentQuery) (search.ContentResult, error) {
	f.path = q.Path
	return search.ContentResult{Matches: []search.Line{{Path: "/p/a.txt", Line: 3, Text: "owner zelda wrote this"}}, Message: "seen by zelda"}, nil
}

func (f *fakeSearch) Find(_ context.Context, q search.FindQuery) (search.FindResult, error) {
	f.path = q.Path
	return search.FindResult{Files: []string{"/p/a.txt"}}, nil
}

func (f *fakeSearch) Excludes(context.Context, search.ExcludesQuery) (search.ExcludesResult, error) {
	return search.ExcludesResult{}, errors.New("not here for zelda")
}

func TestSearchToolsWordingAndScrubbing(t *testing.T) {
	home := t.TempDir()
	scrub := NewScrubber(func() HostIdentity { return HostIdentity{Users: []string{"zelda"}, Homes: []string{home}} })
	handler := &fakeSearch{}
	token, _ := NewToken()
	bridge, err := Start(token, SearchTools{Handler: handler, Scrub: scrub})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := bridge.connect(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
		if word, found := CheckWording(tool); found {
			t.Errorf("tool %s mentions %q", tool.Name, word)
		}
		if tool.Name != search.ToolExcludes && !strings.Contains(tool.Description, "Use this tool") {
			t.Errorf("tool %s does not say to use it for project search", tool.Name)
		}
	}
	if !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(SearchToolNames))) {
		t.Fatalf("tools = %v", names)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: search.ToolContent, Arguments: map[string]any{"pattern": "x", "path": PlaceholderHome + "/proj"}})
	if err != nil || result.IsError {
		t.Fatalf("call: %v %+v", err, result)
	}
	if handler.path != filepath.ToSlash(home)+"/proj" {
		t.Fatalf("placeholder not turned back into a path: %q", handler.path)
	}
	data, _ := json.Marshal(result.StructuredContent)
	if strings.Contains(string(data), "zelda") || !strings.Contains(string(data), PlaceholderUser) {
		t.Fatalf("result not scrubbed: %s", data)
	}
	failed, err := session.CallTool(ctx, &mcp.CallToolParams{Name: search.ToolExcludes, Arguments: map[string]any{"action": "list"}})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(failed.Content)
	if !failed.IsError || strings.Contains(string(text), "zelda") {
		t.Fatalf("error not scrubbed: %s", text)
	}
}

// A plugin filling the search role keeps its provider tools for Cage: the
// model neither sees nor calls them, they take no name from the role's own
// tools, and Cage's calls go through the plugin's approval.
func TestSearchRoleToolsAreForCageOnly(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "finder", "search_provider")
	manifest, _ := json.Marshal(Manifest{Name: "finder", Version: "1.0.0", Description: "d", Permissions: []string{"files"}, Command: []string{"run.sh"}, Roles: []string{search.Role}})
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var asked []string
	plugins, failures := LoadPlugins(ctx, root, LoadOptions{Taken: SearchToolNames, Approve: func(_ context.Context, r ToolRequest) error {
		asked = append(asked, r.Tool)
		return nil
	}})
	if len(failures) != 0 || len(plugins) != 1 {
		t.Fatalf("plugins %d, failures %v", len(plugins), failures)
	}
	plugin := plugins[0]
	defer plugin.Close()
	if names := plugin.Tools(); len(names) != 1 || names[0] != "repeat_text" {
		t.Fatalf("offered to the model: %v", names)
	}
	for _, info := range plugin.ToolList() {
		if info.ForRole != (info.Name != "repeat_text") {
			t.Fatalf("%s for role: %t", info.Name, info.ForRole)
		}
	}
	var refused *RefusedError
	if _, err := plugin.CallForModel(ctx, search.ProviderToolContent, json.RawMessage(`{"pattern":"x"}`)); !errors.As(err, &refused) {
		t.Fatalf("the model called a role tool: %v", err)
	}
	if _, err := plugin.CallForRole(ctx, "repeat_text", json.RawMessage(`{"text":"x"}`)); !errors.As(err, &refused) {
		t.Fatalf("a tool outside the role was called for it: %v", err)
	}
	result, err := plugin.CallForRole(ctx, search.ProviderToolContent, json.RawMessage(`{"pattern":"x","path":"/p","exclude":["Library/"]}`))
	if err != nil || result.IsError {
		t.Fatalf("role call: %v %+v", err, result)
	}
	if !slices.Equal(asked, []string{search.ProviderToolContent}) {
		t.Fatalf("approval asked about %v", asked)
	}
	if _, err := parseManifest([]byte(`{"name":"x","version":"1","description":"d","permissions":[],"command":["a"],"roles":["shell"]}`)); err == nil {
		t.Fatal("an unknown role was accepted")
	}
}
