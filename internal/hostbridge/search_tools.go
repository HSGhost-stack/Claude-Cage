package hostbridge

import (
	"context"

	"github.com/Lee-xeo/Claude-Cage/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SearchHandler carries out the search tools' calls: it finds the project,
// checks the path, applies the exclude rules and asks the provider. Paths
// in and out are spelled as the caller sees them.
type SearchHandler interface {
	Content(ctx context.Context, query search.ContentQuery) (search.ContentResult, error)
	Find(ctx context.Context, query search.FindQuery) (search.FindResult, error)
	Excludes(ctx context.Context, query search.ExcludesQuery) (search.ExcludesResult, error)
}

// SearchTools offers the project search role's three tools. Which provider
// answers is the handler's business; the tools, their wording and their
// results stay the same whatever it is.
//
// Scrub, if set, hides this computer's details in the lines found and in
// messages, and turns placeholders back into paths in what the caller
// names. Paths found are in shared projects, which are not scrubbed.
type SearchTools struct {
	Handler SearchHandler
	Scrub   *Scrubber
}

// SearchToolNames are the tool names the role registers.
var SearchToolNames = []string{search.ToolContent, search.ToolFind, search.ToolExcludes}

// Tools reports the model tool names registered by SearchTools.
func (SearchTools) Tools() []string { return append([]string(nil), SearchToolNames...) }

// ToolList describes the tools, for the plugins page.
func (t SearchTools) ToolList() []ToolInfo {
	var list []ToolInfo
	for _, tool := range t.tools() {
		list = append(list, ToolInfo{Name: tool.Name, Description: tool.Description})
	}
	return list
}

func (SearchTools) tools() []*mcp.Tool {
	return []*mcp.Tool{
		{
			Name: search.ToolContent,
			Description: "Search the contents of project files. Use this tool to search project files: it searches on the computer that holds them, " +
				"far faster than recursive grep, rg or find through the shared folder. Searches every file, hidden ones included, skips binary contents " +
				"and ignores .gitignore; only the exclude rules (see search_excludes) leave folders out. Returns matching lines with paths you can open directly.",
		},
		{
			Name: search.ToolFind,
			Description: "Find project files by name or path glob. Use this tool to look for files in a project instead of find, fd or ls -R: " +
				"it lists files on the computer that holds them, far faster. Applies the same exclude rules as search_files.",
		},
		{
			Name: search.ToolExcludes,
			Description: "View or change the exclude rules project searches apply. Rules are written like .gitignore lines and only leave folders or files out. " +
				"Rules shared by every project cannot be removed; rules added here are kept for this project.",
		},
	}
}

// Register adds the three tools.
func (t SearchTools) Register(server *mcp.Server) {
	tools := t.tools()
	mcp.AddTool(server, tools[0], func(ctx context.Context, _ *mcp.CallToolRequest, in search.ContentQuery) (*mcp.CallToolResult, search.ContentResult, error) {
		in.Path = t.Scrub.Restore(in.Path)
		out, err := t.Handler.Content(ctx, in)
		for i := range out.Matches {
			out.Matches[i].Text = t.Scrub.Scrub(out.Matches[i].Text)
		}
		out.Message = t.Scrub.Scrub(out.Message)
		return nil, out, t.Scrub.ScrubError(err)
	})
	mcp.AddTool(server, tools[1], func(ctx context.Context, _ *mcp.CallToolRequest, in search.FindQuery) (*mcp.CallToolResult, search.FindResult, error) {
		in.Path = t.Scrub.Restore(in.Path)
		out, err := t.Handler.Find(ctx, in)
		out.Message = t.Scrub.Scrub(out.Message)
		return nil, out, t.Scrub.ScrubError(err)
	})
	mcp.AddTool(server, tools[2], func(ctx context.Context, _ *mcp.CallToolRequest, in search.ExcludesQuery) (*mcp.CallToolResult, search.ExcludesResult, error) {
		in.Path = t.Scrub.Restore(in.Path)
		out, err := t.Handler.Excludes(ctx, in)
		out.Message = t.Scrub.Scrub(out.Message)
		return nil, out, t.Scrub.ScrubError(err)
	})
}
