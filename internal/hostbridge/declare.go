package hostbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DeclaredTool is one tool written into the manifest exactly as the plugin's
// tools/list answers it, so what the plugin offers can be reviewed and
// checked without running it. A plugin that declares its tools is refused
// whenever the tools it offers differ from the declaration.
type DeclaredTool struct {
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Annotations  json.RawMessage `json:"annotations,omitempty"`
	Meta         json.RawMessage `json:"_meta,omitempty"`
}

// Limits on a declaration.
const (
	maxDeclaredTools      = 64
	maxDeclaredToolBytes  = 64 << 10
	maxDeclarationDiffs   = 20
	maxDiffsPerToolChange = 5
)

var declaredToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// declaredToolsSince is the first application version that reads tool
// declarations; older ones reject manifests that have them.
var declaredToolsSince = [3]int{0, 2, 2}

// Tool is the declaration as a tool.
func (d DeclaredTool) Tool() (*mcp.Tool, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	var tool mcp.Tool
	if err := json.Unmarshal(data, &tool); err != nil {
		return nil, err
	}
	return &tool, nil
}

// DeclaredTools are the tools the plugin's server declares, and whether it
// declares them at all.
func (m Manifest) DeclaredTools() ([]DeclaredTool, bool) {
	if m.Contributes == nil || len(m.Contributes.MCPServers) == 0 {
		return nil, false
	}
	tools := m.Contributes.MCPServers[0].Tools
	if tools == nil {
		return nil, false
	}
	return *tools, true
}

// checkDeclaredTools validates a declaration on its own: names, sizes,
// schemas a server can offer, and the wording rules every tool shown to the
// model keeps.
func checkDeclaredTools(plugin, server string, tools []DeclaredTool) error {
	if len(tools) > maxDeclaredTools {
		return fmt.Errorf("mcpServers %s: at most %d tools may be declared", server, maxDeclaredTools)
	}
	var names []string
	for i, declared := range tools {
		where := fmt.Sprintf("mcpServers %s: tools[%d]", server, i)
		switch {
		case !declaredToolName.MatchString(declared.Name):
			return fmt.Errorf("%s: name %q must be 1-128 letters, digits, _ . or -", where, declared.Name)
		case slices.Contains(names, declared.Name):
			return fmt.Errorf("%s: tool %s is declared twice", where, declared.Name)
		case len(declared.InputSchema) == 0:
			return fmt.Errorf("%s (%s): inputSchema is missing", where, declared.Name)
		}
		if size, _ := json.Marshal(declared); len(size) > maxDeclaredToolBytes {
			return fmt.Errorf("%s (%s): the declaration is larger than 64 KB", where, declared.Name)
		}
		var schema map[string]any
		if err := json.Unmarshal(declared.InputSchema, &schema); err != nil || schema["type"] != "object" {
			return fmt.Errorf(`%s (%s): inputSchema must be a JSON schema object with "type": "object"`, where, declared.Name)
		}
		if len(declared.OutputSchema) > 0 {
			var out map[string]any
			if err := json.Unmarshal(declared.OutputSchema, &out); err != nil || out["type"] != "object" {
				return fmt.Errorf(`%s (%s): outputSchema must be a JSON schema object with "type": "object"`, where, declared.Name)
			}
		}
		for _, raw := range []json.RawMessage{declared.Annotations, declared.Meta} {
			if len(raw) == 0 {
				continue
			}
			var object map[string]any
			if err := json.Unmarshal(raw, &object); err != nil {
				return fmt.Errorf("%s (%s): annotations and _meta must be JSON objects", where, declared.Name)
			}
		}
		tool, err := declared.Tool()
		if err != nil {
			return fmt.Errorf("%s (%s): %w", where, declared.Name, err)
		}
		if !offerable(tool) {
			return fmt.Errorf("%s (%s): the tool cannot be offered as declared", where, declared.Name)
		}
		if err := checkToolWording(plugin, tool); err != nil {
			return err
		}
		names = append(names, declared.Name)
	}
	return nil
}

// DeclarationError is a plugin whose tools differ from those its manifest
// declares. It is refused: the declaration is what the user reviewed.
type DeclarationError struct {
	Plugin string
	Diffs  []string
}

func (e *DeclarationError) Error() string {
	return fmt.Sprintf("plugin %s: the tools it offers differ from those its manifest declares, so it is refused: %s", e.Plugin, strings.Join(e.Diffs, "; "))
}

// Detail is the error without the plugin's name.
func (e *DeclarationError) Detail() string {
	return "the tools it offers differ from those its manifest declares: " + strings.Join(e.Diffs, "; ")
}

// CompareDeclaration lists how the tools a plugin offers differ from those it
// declares: tools added or missing, and for a tool in both, each field whose
// value differs. Fields compared are those the model sees: title,
// description, inputSchema, outputSchema, annotations and who the tool is
// for (_meta.ui.visibility). An empty list means they match.
func CompareDeclaration(declared []DeclaredTool, offered []*mcp.Tool) []string {
	want := map[string]map[string]any{}
	var order []string
	for _, d := range declared {
		tool, err := d.Tool()
		if err != nil {
			continue
		}
		want[d.Name] = comparableTool(tool)
		order = append(order, d.Name)
	}
	got := map[string]map[string]any{}
	var extra []string
	for _, tool := range offered {
		if tool == nil {
			continue
		}
		got[tool.Name] = comparableTool(tool)
		if _, ok := want[tool.Name]; !ok {
			extra = append(extra, tool.Name)
		}
	}
	var diffs []string
	add := func(text string) {
		if len(diffs) < maxDeclarationDiffs {
			diffs = append(diffs, text)
		} else if len(diffs) == maxDeclarationDiffs {
			diffs = append(diffs, "and more")
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		add(fmt.Sprintf("tool %s is offered but not declared", name))
	}
	for _, name := range order {
		offeredTool, ok := got[name]
		if !ok {
			add(fmt.Sprintf("tool %s is declared but not offered", name))
			continue
		}
		var changes []string
		valueDiff("", want[name], offeredTool, &changes)
		for _, change := range changes {
			add("tool " + name + ": " + change)
		}
	}
	return diffs
}

// comparableTool is what of a tool is compared with its declaration, as
// plain JSON values. Absent and empty count the same.
func comparableTool(tool *mcp.Tool) map[string]any {
	out := map[string]any{}
	set := func(key string, value any) {
		data, err := json.Marshal(value)
		if err != nil {
			return
		}
		var plain any
		if json.Unmarshal(data, &plain) != nil || empty(plain) {
			return
		}
		out[key] = plain
	}
	set("title", tool.Title)
	set("description", tool.Description)
	set("inputSchema", tool.InputSchema)
	set("outputSchema", tool.OutputSchema)
	set("annotations", tool.Annotations)
	if ui, ok := tool.Meta["ui"].(map[string]any); ok {
		set("visibility", ui["visibility"])
	}
	return out
}

func empty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// valueDiff appends where want and got differ, as "path: declared X, offered Y".
func valueDiff(path string, want, got any, out *[]string) {
	if len(*out) >= maxDiffsPerToolChange || reflect.DeepEqual(want, got) {
		return
	}
	name := func(key string) string {
		if path == "" {
			return key
		}
		return path + "." + key
	}
	wantMap, wantIsMap := want.(map[string]any)
	gotMap, gotIsMap := got.(map[string]any)
	if wantIsMap && gotIsMap {
		keys := map[string]bool{}
		for key := range wantMap {
			keys[key] = true
		}
		for key := range gotMap {
			keys[key] = true
		}
		sorted := make([]string, 0, len(keys))
		for key := range keys {
			sorted = append(sorted, key)
		}
		sort.Strings(sorted)
		for _, key := range sorted {
			valueDiff(name(key), wantMap[key], gotMap[key], out)
		}
		return
	}
	if path == "" {
		path = "(whole tool)"
	}
	*out = append(*out, fmt.Sprintf("%s differs (declared %s, offered %s)", path, shortJSON(want), shortJSON(got)))
}

func shortJSON(value any) string {
	if value == nil {
		return "nothing"
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return "?"
	}
	text := strings.TrimSpace(buffer.String())
	if len(text) > 80 {
		text = text[:77] + "..."
	}
	return text
}

// checkDeclaration refuses tools that differ from the plugin's declaration,
// when it has one.
func (m Manifest) checkDeclaration(tools []*mcp.Tool) error {
	declared, ok := m.DeclaredTools()
	if !ok {
		return nil
	}
	if diffs := CompareDeclaration(declared, tools); len(diffs) > 0 {
		return &DeclarationError{Plugin: m.Name, Diffs: diffs}
	}
	return nil
}

// ErrNoDeclaration is a draft to run on the user's computer whose tools are
// not declared.
var ErrNoDeclaration = errors.New(`a plugin with target "local" must declare its tools in contributes.mcpServers[0].tools; run plugin_validate with update_declaration=true to write them from tools/list, or write them by hand`)
