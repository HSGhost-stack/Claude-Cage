package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
	"github.com/Lee-xeo/Claude-Cage/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ManifestFile is the file that makes a directory a plugin.
const ManifestFile = "plugin.json"

// Manifest describes a plugin that runs as its own program and speaks MCP
// on its standard input and output.
type Manifest struct {
	// Name identifies the plugin: lowercase letters, digits and hyphens.
	Name string `json:"name"`
	// DisplayName is the name shown to the user; Name when empty.
	DisplayName string `json:"displayName,omitempty"`
	Version     string `json:"version"`
	Description string `json:"description"`
	// Engines is required with Contributes.
	Engines *Engines `json:"engines,omitempty"`
	// Kind is host or guest. After parsing it is never empty.
	Kind string `json:"kind,omitempty"`
	// Platforms lists the systems a host plugin runs on, as darwin, linux or
	// windows. Empty means all.
	Platforms []string `json:"platforms,omitempty"`
	// Permissions declares what the plugin does on the computer, for the
	// user to read before enabling it. See KnownPermissions.
	Permissions []string `json:"permissions"`
	// Categories place the plugin in the market's sections, at most three of
	// KnownCategories. Ones this application does not know are kept but not
	// shown, so the list can grow without breaking older applications.
	Categories       []string `json:"categories,omitempty"`
	ActivationEvents []string `json:"activationEvents,omitempty"`
	// Command is the first format's single MCP server. After parsing, read
	// Contributes.MCPServers instead: it holds this one too.
	Command []string `json:"command,omitempty"`
	// Icon is a PNG or SVG picture inside the plugin's directory, shown
	// beside its name. Optional.
	Icon string `json:"icon,omitempty"`
	// Contributes makes the manifest the second format. After parsing it is
	// never nil.
	Contributes *Contributes `json:"contributes,omitempty"`
	// Roles are the roles the plugin offers to fill for Cage, of KnownRoles.
	// A plugin with the search role implements the provider tools of
	// package search; those are called by Cage only, never offered to the
	// model, and the user chooses it as provider in settings. A plugin of
	// the environment with the accounts role describes applications whose
	// accounts Cage keeps (contributes.accounts) and implements the tools
	// of package accounts, called by Cage only as well.
	Roles []string `json:"roles,omitempty"`
}

// KnownRoles are the roles a plugin may declare.
var KnownRoles = []string{search.Role, accounts.Role, conversations.Role}

// HasRole reports whether the plugin declares role.
func (m Manifest) HasRole(role string) bool { return slices.Contains(m.Roles, role) }

// roleTools are the tools a role reserves for Cage.
var roleTools = map[string][]string{
	search.Role:        {search.ProviderToolContent, search.ProviderToolFind},
	accounts.Role:      accounts.RoleTools,
	conversations.Role: conversations.RoleTools,
}

// forRole reports whether a tool is reserved for one of the plugin's
// roles, and so is not the model's to see or call.
func (m Manifest) forRole(tool string) bool {
	for _, role := range m.Roles {
		if slices.Contains(roleTools[role], tool) {
			return true
		}
	}
	return false
}

// validIcon reports whether name is a picture path inside the plugin.
func validIcon(name string) bool { return validFile(name, ".png", ".svg") }

// IconLimit is the largest picture shown for a plugin.
const IconLimit = 256 << 10

// ReadIcon returns the picture of the plugin in dir and its media type.
func ReadIcon(dir string) ([]byte, string, error) {
	manifest, err := LoadManifest(dir)
	if err != nil {
		return nil, "", err
	}
	if manifest.Icon == "" {
		return nil, "", os.ErrNotExist
	}
	file := filepath.Join(dir, filepath.FromSlash(manifest.Icon))
	// The picture must be a file of the plugin itself, not a link out of it.
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Size() > IconLimit {
		return nil, "", os.ErrNotExist
	}
	data, err := os.ReadFile(file)
	return data, IconType(manifest.Icon), err
}

// IconType is the media type of a picture by its name.
func IconType(name string) string {
	if strings.ToLower(path.Ext(name)) == ".svg" {
		return "image/svg+xml"
	}
	return "image/png"
}

// KnownPermissions are the values a manifest may declare.
var KnownPermissions = []string{"files", "commands", "screen", "input", "network"}

// KnownCategories are the market's sections, in the order they are shown.
var KnownCategories = []string{"desktop", "developer", "system", "network", "files", "productivity", "example"}

// ShownCategories are those of categories this application knows, in their
// given order.
func ShownCategories(categories []string) []string {
	var shown []string
	for _, category := range categories {
		if slices.Contains(KnownCategories, category) && !slices.Contains(shown, category) {
			shown = append(shown, category)
		}
	}
	return shown
}

var pluginName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// LoadManifest reads and checks the manifest of the plugin in dir.
func LoadManifest(dir string) (Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return Manifest{}, err
	}
	return parseManifest(data)
}

// Supported reports whether the plugin runs on this system.
func (m Manifest) Supported() bool {
	return len(m.Platforms) == 0 || slices.Contains(m.Platforms, runtime.GOOS)
}

// ToolRequest is one call to a plugin's tool awaiting approval.
type ToolRequest struct {
	Plugin    string
	Tool      string
	Arguments string
	// FromView says the plugin's own page made the call, not the model.
	FromView bool
}

// RefusedError is a call the user, or the rules, did not let through.
type RefusedError struct{ Reason error }

func (e *RefusedError) Error() string { return e.Reason.Error() }
func (e *RefusedError) Unwrap() error { return e.Reason }

// ErrNotForPage is a page asking for a tool its plugin does not offer pages.
var ErrNotForPage = errors.New("the tool is not offered to pages")

// ProjectDirPlaceholder is replaced in plugin command arguments with the active
// project directory (the host path for host plugins, the guest workspace path
// for guest plugins).
const ProjectDirPlaceholder = "${PROJECT_DIR}"

// ErrNoProjectDir is returned when a plugin's command uses ProjectDirPlaceholder
// but no project folder is currently open.
var ErrNoProjectDir = errors.New("no project folder is open")

// MissingProgramError reports that a host plugin's runtime program (such as uv,
// uvx, npx, node or python3) could not be found on PATH.
type MissingProgramError struct {
	Plugin  string
	Program string
	Err     error
}

func (e *MissingProgramError) Error() string {
	hint := programInstallHint(e.Program)
	if hint != "" {
		return fmt.Sprintf("plugin %s: %s was not found on PATH (%s)", e.Plugin, e.Program, hint)
	}
	return fmt.Sprintf("plugin %s: %s was not found on PATH", e.Plugin, e.Program)
}

func (e *MissingProgramError) Unwrap() error { return e.Err }

func programInstallHint(program string) string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(program), ".exe"))
	switch base {
	case "uv", "uvx":
		return "install uv from https://docs.astral.sh/uv/ and reload plugins"
	case "npx", "node", "npm":
		return "install Node.js from https://nodejs.org/ and reload plugins"
	case "python3", "python":
		return "install Python 3 from https://www.python.org/ and reload plugins"
	default:
		return ""
	}
}

// MissingSettingsError reports that a plugin is not started because settings
// it requires have no value.
type MissingSettingsError struct {
	Plugin string
	// Settings are the titles of the settings to fill in.
	Settings []string
}

func (e *MissingSettingsError) Error() string {
	return fmt.Sprintf("plugin %s needs these settings: %s", e.Plugin, strings.Join(e.Settings, ", "))
}

// MissingProjectDirError reports that a plugin needs an open project folder to
// expand ProjectDirPlaceholder.
type MissingProjectDirError struct {
	Plugin string
}

func (e *MissingProjectDirError) Error() string {
	return fmt.Sprintf("plugin %s requires an open project folder (%s)", e.Plugin, ProjectDirPlaceholder)
}

func (e *MissingProjectDirError) Unwrap() error { return ErrNoProjectDir }

// CommandUsesProjectDir reports whether any argument in command references
// ProjectDirPlaceholder.
func CommandUsesProjectDir(command []string) bool {
	for _, arg := range command[min(1, len(command)):] {
		if strings.Contains(arg, ProjectDirPlaceholder) {
			return true
		}
	}
	return false
}

// ExpandCommand returns a copy of command with ProjectDirPlaceholder in
// arguments (never the executable name itself) replaced by projectDir.
func ExpandCommand(command []string, projectDir string) ([]string, error) {
	if len(command) == 0 {
		return nil, nil
	}
	out := slices.Clone(command)
	for i := 1; i < len(out); i++ {
		if !strings.Contains(out[i], ProjectDirPlaceholder) {
			continue
		}
		if strings.TrimSpace(projectDir) == "" {
			return nil, ErrNoProjectDir
		}
		out[i] = strings.ReplaceAll(out[i], ProjectDirPlaceholder, projectDir)
	}
	return out, nil
}

// External is a plugin run as a child program. Its tools are offered under
// their own names once they pass CheckWording; every call first goes
// through Approve, if set.
type External struct {
	Manifest Manifest
	Dir      string
	// ProjectDir is substituted for ${PROJECT_DIR} in host plugin arguments.
	ProjectDir   string
	CheckProject func(string) error
	Approve      func(context.Context, ToolRequest) error
	// Env, if set, gives the variables added for the plugin's program on
	// this computer, read again each time it starts.
	Env func(context.Context) ([]string, error)
	// Spawn, if set, makes the command that runs the plugin's program
	// somewhere other than this computer; Dir is then only where its files
	// are kept here.
	Spawn func(context.Context) (*exec.Cmd, error)
	// Jobs, if set, takes over a model's call while the user still decides
	// after HandOffAfter: the caller gets a job id, and the job calls the
	// tool once allowed.
	Jobs *Jobs
	// Scrub, if set, hides this computer's details in what a model's call
	// returns, and turns path placeholders in its arguments back into paths.
	// Calls from the plugin's own page are shown only here and left alone.
	Scrub *Scrubber
	// CallHook, if set, wraps each of the model's calls once approved; next
	// makes the call itself.
	CallHook CallHook
	// Redact, if set, replaces secret values in everything the plugin
	// returns: results and errors of every call, the model's and its page's,
	// and prompts. It is applied whichever side the plugin runs on.
	Redact func(string) string

	mu      sync.Mutex
	session *mcp.ClientSession
	tools   []*mcp.Tool
	prompts []*mcp.Prompt
	// restarting serializes Restart, which starts the program outside mu.
	restarting sync.Mutex
}

// Start runs the program and reads its tools and prompts. It fails, leaving
// nothing running, if a tool or prompt's wording is not acceptable.
func (e *External) Start(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startLocked(ctx)
}

func (e *External) startLocked(ctx context.Context) error {
	session, tools, prompts, err := e.open(ctx, e.ProjectDir)
	if err != nil {
		return err
	}
	e.session, e.tools, e.prompts = session, tools, prompts
	return nil
}

// UsesProjectDir reports whether the plugin's server command takes
// ProjectDirPlaceholder, so it has to run again when the project changes.
func (e *External) UsesProjectDir() bool {
	return CommandUsesProjectDir(e.Manifest.serverCommand())
}

// Running reports whether the plugin's program is up.
func (e *External) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.session != nil
}

// Restart stops the program and runs it again, as for a new project folder.
// projectDir, if set, gives the folder when the program starts. Calls to
// this plugin fail while it restarts; other plugins are not affected, and
// its tools stay readable meanwhile. On failure nothing runs and the plugin
// offers no tools until it is restarted.
func (e *External) Restart(ctx context.Context, projectDir func() string) error {
	e.restarting.Lock()
	defer e.restarting.Unlock()
	e.mu.Lock()
	old := e.session
	e.session = nil
	if projectDir != nil {
		e.ProjectDir = projectDir()
	}
	dir := e.ProjectDir
	e.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	session, tools, prompts, err := e.open(ctx, dir)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.tools, e.prompts = nil, nil
		return err
	}
	e.session, e.tools, e.prompts = session, tools, prompts
	return nil
}

// open runs the program for projectDir and reads its tools and prompts. It
// fails, leaving nothing running, if a tool or prompt's wording is not acceptable.
func (e *External) open(ctx context.Context, projectDir string) (*mcp.ClientSession, []*mcp.Tool, []*mcp.Prompt, error) {
	if !e.Manifest.Supported() {
		return nil, nil, nil, fmt.Errorf("plugin %s does not support %s", e.Manifest.Name, runtime.GOOS)
	}
	command := e.Manifest.serverCommand()
	if len(command) == 0 {
		return nil, nil, nil, fmt.Errorf("plugin %s has no MCP server", e.Manifest.Name)
	}
	var cmd *exec.Cmd
	bareProgram := ""
	if e.Spawn != nil {
		var err error
		if cmd, err = e.Spawn(ctx); err != nil {
			if errors.Is(err, ErrNoProjectDir) {
				return nil, nil, nil, &MissingProjectDirError{Plugin: e.Manifest.Name}
			}
			if missing, ok := errors.AsType[*MissingSettingsError](err); ok {
				return nil, nil, nil, missing
			}
			return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
		}
	} else {
		expanded, err := ExpandCommand(command, projectDir)
		if err != nil {
			if errors.Is(err, ErrNoProjectDir) {
				return nil, nil, nil, &MissingProjectDirError{Plugin: e.Manifest.Name}
			}
			return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
		}
		program := expanded[0]
		localFile := !filepath.IsAbs(program) && (filepath.Base(program) != program || fileExists(filepath.Join(e.Dir, program)))
		if localFile {
			program = filepath.Join(e.Dir, program)
		} else if filepath.Base(program) == program {
			bareProgram = program
		}
		env := userEnv()
		if e.Env != nil {
			extra, err := e.Env(ctx)
			if err != nil {
				if missing, ok := errors.AsType[*MissingSettingsError](err); ok {
					return nil, nil, nil, missing
				}
				return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
			}
			env = withEnv(env, extra)
		}
		// A bare name is found on the PATH the program is given, which may
		// be longer than this process's own.
		args := expanded[1:]
		if filepath.Base(program) == program {
			resolved, prefix, err := resolveHostCommand(ctx, program, env)
			if err != nil {
				if bareProgram != "" && (errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist)) {
					return nil, nil, nil, &MissingProgramError{Plugin: e.Manifest.Name, Program: bareProgram, Err: err}
				}
				return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
			}
			program = resolved
			if len(prefix) > 0 {
				args = append(slices.Clone(prefix), args...)
			}
		}
		// The program outlives the call that starts it.
		cmd = exec.Command(program, args...)
		cmd.Dir = e.Dir
		cmd.Env = env
		hideWindow(cmd)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "computer", Version: "1"}, nil)
	connect, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	session, err := client.Connect(connect, &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, nil)
	if err != nil {
		if bareProgram != "" && (errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist)) {
			return nil, nil, nil, &MissingProgramError{Plugin: e.Manifest.Name, Program: bareProgram, Err: err}
		}
		return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
	}
	listed, err := session.ListTools(connect, nil)
	if err != nil {
		_ = session.Close()
		return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
	}
	if err := checkListedTools(e.Manifest, listed.Tools); err != nil {
		_ = session.Close()
		return nil, nil, nil, err
	}
	var prompts []*mcp.Prompt
	if initRes := session.InitializeResult(); initRes != nil && initRes.Capabilities != nil && initRes.Capabilities.Prompts != nil {
		listedPrompts, err := session.ListPrompts(connect, nil)
		if err != nil {
			_ = session.Close()
			return nil, nil, nil, fmt.Errorf("plugin %s: %w", e.Manifest.Name, err)
		}
		seenPrompts := map[string]bool{}
		for _, prompt := range listedPrompts.Prompts {
			if prompt == nil || strings.TrimSpace(prompt.Name) == "" || seenPrompts[prompt.Name] {
				continue
			}
			if err := checkPromptWording(e.Manifest.Name, prompt); err != nil {
				_ = session.Close()
				return nil, nil, nil, err
			}
			seenPrompts[prompt.Name] = true
			prompts = append(prompts, prompt)
		}
	}
	return session, listed.Tools, prompts, nil
}

// checkListedTools are the checks every listed tool passes before a plugin
// loads: wording, a schema a server can offer, a name given once, and, if
// the manifest declares its tools, exactly those tools.
func checkListedTools(manifest Manifest, tools []*mcp.Tool) error {
	var names []string
	for _, tool := range tools {
		if tool == nil {
			return fmt.Errorf("plugin %s: tools/list returned an empty tool", manifest.Name)
		}
		if err := checkToolWording(manifest.Name, tool); err != nil {
			return err
		}
		if strings.TrimSpace(tool.Name) == "" || slices.Contains(names, tool.Name) {
			return fmt.Errorf("plugin %s: tool name %q is empty or repeated", manifest.Name, tool.Name)
		}
		if !offerable(tool) {
			return fmt.Errorf(`plugin %s: tool %s cannot be offered: its inputSchema (and outputSchema, if any) must be a JSON schema object with "type": "object"`, manifest.Name, tool.Name)
		}
		names = append(names, tool.Name)
	}
	return manifest.checkDeclaration(tools)
}

// CallHook wraps a model's call to one of a plugin's tools.
type CallHook func(ctx context.Context, tool string, arguments json.RawMessage, next func(context.Context) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error)

// Probe runs the plugin's program once, as loading it would, applies every
// check loading applies to what it lists, and stops it again. spawn, if set,
// makes the command that runs it elsewhere, as External.Spawn; env, if set,
// gives its variables, as External.Env.
func Probe(ctx context.Context, manifest Manifest, dir string, spawn func(context.Context) (*exec.Cmd, error), env func(context.Context) ([]string, error)) ([]*mcp.Tool, []*mcp.Prompt, error) {
	e := &External{Manifest: manifest, Dir: dir, Spawn: spawn, Env: env}
	session, tools, prompts, err := e.open(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	_ = session.Close()
	return tools, prompts, nil
}

// Tools are the names of the tools the plugin offers the model, once
// started.
func (e *External) Tools() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var names []string
	for _, tool := range e.tools {
		if e.modelTool(tool) {
			names = append(names, tool.Name)
		}
	}
	return names
}

// ToolInfo is a tool's name and what it says it does.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// PageOnly says the tool is for the plugin's own page and is not
	// offered to the model.
	PageOnly bool `json:"page_only,omitempty"`
	// ForRole says Cage calls the tool for a role the plugin fills; the
	// model does not see it.
	ForRole bool `json:"for_role,omitempty"`
}

// Who a tool is for, as the tool itself says in _meta.ui.visibility, the
// field MCP Apps defines: a list of "model" and "app". A tool that says
// nothing is for both.
const (
	forModel = "model"
	forPage  = "app"
)

// modelTool reports whether the model sees and may call tool: one for the
// model that no role reserves for Cage.
func (e *External) modelTool(tool *mcp.Tool) bool {
	return toolFor(tool, forModel) && !e.Manifest.forRole(tool.Name)
}

func toolFor(tool *mcp.Tool, who string) bool {
	ui, _ := tool.Meta["ui"].(map[string]any)
	list, stated := ui["visibility"].([]any)
	if !stated {
		return true
	}
	return slices.Contains(list, any(who))
}

// ToolList describes the plugin's tools, once started.
func (e *External) ToolList() []ToolInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]ToolInfo, len(e.tools))
	for i, tool := range e.tools {
		list[i] = ToolInfo{Name: tool.Name, Description: tool.Description, PageOnly: !toolFor(tool, forModel), ForRole: e.Manifest.forRole(tool.Name)}
	}
	return list
}

// Prompts are the names of the prompts the plugin offers the model, once
// started. This includes prompts declared by the plugin itself and an
// automatic slash prompt for plugins that expose model tools.
func (e *External) Prompts() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var names []string
	for _, prompt := range e.prompts {
		names = append(names, prompt.Name)
	}
	if fallback, _ := e.defaultPromptLocked(); fallback != nil {
		names = append(names, fallback.Name)
	}
	return names
}

// PromptList describes the plugin's prompts, once started.
func (e *External) PromptList() []PromptInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]PromptInfo, 0, len(e.prompts)+1)
	for _, prompt := range e.prompts {
		list = append(list, PromptInfo{Name: prompt.Name, Description: prompt.Description})
	}
	if fallback, _ := e.defaultPromptLocked(); fallback != nil {
		list = append(list, PromptInfo{Name: fallback.Name, Description: fallback.Description})
	}
	return list
}

func (e *External) defaultPromptLocked() (*mcp.Prompt, mcp.PromptHandler) {
	var modelTools []string
	for _, tool := range e.tools {
		if e.modelTool(tool) {
			modelTools = append(modelTools, tool.Name)
		}
	}
	if len(modelTools) == 0 {
		return nil, nil
	}
	for _, prompt := range e.prompts {
		if prompt.Name == e.Manifest.Name {
			return nil, nil
		}
	}
	return buildPluginPrompt(e.Manifest.Name, e.Manifest.DisplayName, e.Manifest.Description, modelTools)
}

// Register offers the plugin's tools and prompts on server.
func (e *External) Register(server *mcp.Server) {
	e.mu.Lock()
	tools := slices.Clone(e.tools)
	prompts := slices.Clone(e.prompts)
	fallbackPrompt, fallbackHandler := e.defaultPromptLocked()
	e.mu.Unlock()
	for _, tool := range tools {
		// A tool for the plugin's page alone is not the model's to see or call.
		if !e.modelTool(tool) {
			continue
		}
		toolName := tool.Name
		server.AddTool(tool, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			result, err := e.call(ctx, toolName, request.Params.Arguments, false)
			if err != nil {
				refused := &mcp.CallToolResult{}
				refused.SetError(err)
				return refused, nil
			}
			return result, nil
		})
	}
	for _, prompt := range prompts {
		promptName := prompt.Name
		server.AddPrompt(prompt, func(ctx context.Context, request *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			var args map[string]string
			if request != nil && request.Params != nil {
				args = request.Params.Arguments
			}
			result, err := e.getPrompt(ctx, promptName, args)
			e.Scrub.scrubPrompt(result)
			return result, e.Scrub.ScrubError(err)
		})
	}
	if fallbackPrompt != nil && fallbackHandler != nil {
		server.AddPrompt(fallbackPrompt, fallbackHandler)
	}
}

// ModelTools are the tools the plugin offers the model, once started.
func (e *External) ModelTools() []*mcp.Tool {
	e.mu.Lock()
	defer e.mu.Unlock()
	var tools []*mcp.Tool
	for _, tool := range e.tools {
		if e.modelTool(tool) {
			tools = append(tools, tool)
		}
	}
	return tools
}

// CallForModel calls one of the plugin's model-visible tools through the
// plugin's normal approval gate.
func (e *External) CallForModel(ctx context.Context, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	if !slices.ContainsFunc(e.ModelTools(), func(tool *mcp.Tool) bool { return tool.Name == name }) {
		return nil, &RefusedError{fmt.Errorf("tool %s is not offered", name)}
	}
	return e.call(ctx, name, arguments, false)
}

// CallForRole calls a tool the plugin offers for one of its roles, on
// Cage's behalf. It goes through the plugin's approval like a model's call,
// and is never handed off as a job: Cage needs the result itself. The
// result is scrubbed like a model's.
func (e *External) CallForRole(ctx context.Context, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	offered := false
	e.mu.Lock()
	for _, tool := range e.tools {
		offered = offered || tool.Name == name && e.Manifest.forRole(name)
	}
	e.mu.Unlock()
	if !offered {
		return nil, &RefusedError{fmt.Errorf("plugin %s does not offer %s", e.Manifest.Name, name)}
	}
	return e.callWithin(ctx, name, arguments, false, roleCallWait)
}

// Routed is a copy of the plugin whose program spawn starts instead, for
// role calls that must run somewhere else than the plugin's own program:
// in an account's own network, so what the plugin sends leaves from that
// account's egress. It keeps the plugin's manifest, approval and scrubbing.
// The caller starts it, checks it offers the same tools, and closes it.
func (e *External) Routed(spawn func(context.Context) (*exec.Cmd, error)) *External {
	return &External{Manifest: e.Manifest, Dir: e.Dir, ProjectDir: e.ProjectDir, CheckProject: e.CheckProject,
		Approve: e.Approve, Spawn: spawn, Scrub: e.Scrub}
}

// SameTools reports whether both started copies of a plugin offer the same
// tools, so a call to one is the call the other was approved for.
func (e *External) SameTools(other *External) bool {
	e.mu.Lock()
	tools := e.tools
	e.mu.Unlock()
	other.mu.Lock()
	defer other.mu.Unlock()
	return sameTools(tools, other.tools)
}

// OffersRoleTool reports whether the started plugin offers name, a tool of
// one of its roles.
func (e *External) OffersRoleTool(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, tool := range e.tools {
		if tool.Name == name && e.Manifest.forRole(name) {
			return e.session != nil
		}
	}
	return false
}

// OffersRoleStringArgument checks the running tool's declared schema. An
// adapter accepting arbitrary additional properties does not opt into a
// feature that gives an argument new semantics.
func (e *External) OffersRoleStringArgument(name, argument string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session == nil || !e.Manifest.forRole(name) {
		return false
	}
	for _, tool := range e.tools {
		if tool.Name == name {
			schema, _ := tool.InputSchema.(map[string]any)
			properties, _ := schema["properties"].(map[string]any)
			field, _ := properties[argument].(map[string]any)
			return field["type"] == "string"
		}
	}
	return false
}

// roleCallWait bounds how long a role tool may take once allowed.
const roleCallWait = 2 * time.Minute

// PageTools are the tools the plugin's own page may call, as the plugin
// describes them, once started.
func (e *External) PageTools() []*mcp.Tool {
	e.mu.Lock()
	defer e.mu.Unlock()
	var tools []*mcp.Tool
	for _, tool := range e.tools {
		if toolFor(tool, forPage) && !e.Manifest.forRole(tool.Name) {
			tools = append(tools, tool)
		}
	}
	return tools
}

// ErrCallTimedOut is a tool that did not answer within the time it was given.
var ErrCallTimedOut = errors.New("the tool did not answer in time")

// CallFromView calls one of the plugin's tools for the plugin's own page.
// It goes through the same approval as a call from the model. A call not
// let through fails with a RefusedError. The tool has wait to answer once
// the call is let through, or it fails with ErrCallTimedOut; the time the
// user takes to decide does not count.
func (e *External) CallFromView(ctx context.Context, name string, arguments json.RawMessage, wait time.Duration) (*mcp.CallToolResult, error) {
	if !slices.ContainsFunc(e.PageTools(), func(tool *mcp.Tool) bool { return tool.Name == name }) {
		return nil, &RefusedError{fmt.Errorf("plugin %s, tool %s: %w", e.Manifest.Name, name, ErrNotForPage)}
	}
	return e.callWithin(ctx, name, arguments, true, wait)
}

func (e *External) call(ctx context.Context, name string, arguments json.RawMessage, fromView bool) (*mcp.CallToolResult, error) {
	return e.callWithin(ctx, name, arguments, fromView, 0)
}

func (e *External) callWithin(ctx context.Context, name string, arguments json.RawMessage, fromView bool, wait time.Duration) (*mcp.CallToolResult, error) {
	scrub := e.Scrub
	if fromView {
		scrub = nil
	}
	arguments = scrub.RestoreJSON(arguments)
	if e.Approve != nil {
		request := ToolRequest{Plugin: e.Manifest.Name, Tool: name, Arguments: string(arguments), FromView: fromView}
		approval := startApproval(ctx, func(ctx context.Context) error { return e.Approve(ctx, request) })
		// A page waits for the user itself; only a model's call is handed
		// off, as its caller gives up after about a minute.
		var limit time.Duration
		if !fromView && wait == 0 && e.Jobs != nil {
			limit = handOffAfter
		}
		answered, err := approval.await(ctx, limit)
		if !answered {
			return e.handOff(approval, name, arguments)
		}
		if err != nil {
			return nil, &RefusedError{scrub.ScrubError(err)}
		}
	}
	result, err := e.runWithin(ctx, name, arguments, fromView, wait)
	scrub.ScrubResult(result)
	return result, scrub.ScrubError(err)
}

func (e *External) runWithin(ctx context.Context, name string, arguments json.RawMessage, fromView bool, wait time.Duration) (*mcp.CallToolResult, error) {
	if !fromView && e.CallHook != nil {
		return e.CallHook(ctx, name, arguments, func(ctx context.Context) (*mcp.CallToolResult, error) {
			return e.runPlain(ctx, name, arguments, fromView, wait)
		})
	}
	return e.runPlain(ctx, name, arguments, fromView, wait)
}

func (e *External) runPlain(ctx context.Context, name string, arguments json.RawMessage, fromView bool, wait time.Duration) (*mcp.CallToolResult, error) {
	if wait > 0 {
		outer := ctx
		limited, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		ctx = limited
		result, err := e.run(ctx, name, arguments, fromView)
		if err != nil && limited.Err() != nil && outer.Err() == nil {
			return nil, ErrCallTimedOut
		}
		return result, err
	}
	return e.run(ctx, name, arguments, fromView)
}

// handOff gives a model's call still awaiting the user to a job, which
// calls the tool once allowed, and tells the caller the job's id.
func (e *External) handOff(approval *pendingApproval, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	out, err := e.Jobs.startApproved(approval, func(ctx context.Context, _ *jobBuffer) (commandOutput, *mcp.CallToolResult, error) {
		result, err := e.run(ctx, name, arguments, false)
		e.Scrub.ScrubResult(result)
		return commandOutput{}, result, e.Scrub.ScrubError(err)
	})
	if err != nil {
		return nil, err
	}
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.Message}}}
	// A tool that promises structured output would be held to it; a
	// result marked as an error is not, and still reads as a message.
	for _, tool := range e.ModelTools() {
		if tool.Name == name && tool.OutputSchema != nil {
			result.IsError = true
		}
	}
	return result, nil
}

// run calls the tool and redacts what it returns.
func (e *External) run(ctx context.Context, name string, arguments json.RawMessage, fromView bool) (*mcp.CallToolResult, error) {
	result, err := e.runSession(ctx, name, arguments, fromView)
	if e.Redact != nil {
		MapResultText(result, e.Redact)
		err = redactError(err, e.Redact)
	}
	return result, err
}

// redactError is err with its text changed, keeping what it wraps.
func redactError(err error, change func(string) string) error {
	if err == nil {
		return nil
	}
	if text := change(err.Error()); text != err.Error() {
		return scrubbedError{text, err}
	}
	return err
}

// runSession calls the tool, starting the plugin's program again once if it is gone.
func (e *External) runSession(ctx context.Context, name string, arguments json.RawMessage, fromView bool) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: name}
	if len(arguments) > 0 {
		params.Arguments = arguments
	}
	e.mu.Lock()
	session, project := e.session, e.ProjectDir
	e.mu.Unlock()
	if session == nil {
		return nil, errors.New("the extension is not running")
	}
	if err := e.checkModelProject(project, fromView); err != nil {
		return nil, err
	}
	result, err := session.CallTool(ctx, params)
	if err == nil || ctx.Err() != nil {
		return result, err
	}
	// The program may have exited; run it again once. Its tools must be the
	// ones already offered, or the call is not what was approved.
	e.mu.Lock()
	if e.session == session {
		_ = session.Close()
		e.session = nil
		offered, offeredPrompts := e.tools, e.prompts
		if restart := e.startLocked(ctx); restart != nil {
			e.mu.Unlock()
			return nil, errors.Join(err, restart)
		}
		if !sameTools(offered, e.tools) || !samePrompts(offeredPrompts, e.prompts) {
			_ = e.session.Close()
			e.session, e.tools, e.prompts = nil, offered, offeredPrompts
			e.mu.Unlock()
			return nil, errors.New("the extension changed its tools while running")
		}
	}
	session, project = e.session, e.ProjectDir
	e.mu.Unlock()
	if session == nil {
		return nil, err
	}
	if err := e.checkModelProject(project, fromView); err != nil {
		return nil, err
	}
	return session.CallTool(ctx, params)
}

// getPrompt fetches a prompt declared by the plugin's own server, restarting
// the program once if it exited, and refuses responses containing reserved wording.
func (e *External) getPrompt(ctx context.Context, name string, arguments map[string]string) (*mcp.GetPromptResult, error) {
	params := &mcp.GetPromptParams{Name: name, Arguments: arguments}
	e.mu.Lock()
	session, project := e.session, e.ProjectDir
	e.mu.Unlock()
	if session == nil {
		return nil, errors.New("the extension is not running")
	}
	if err := e.checkModelProject(project, false); err != nil {
		return nil, err
	}
	result, err := session.GetPrompt(ctx, params)
	if err != nil && ctx.Err() == nil {
		e.mu.Lock()
		if e.session == session {
			_ = session.Close()
			e.session = nil
			offered, offeredPrompts := e.tools, e.prompts
			if restart := e.startLocked(ctx); restart != nil {
				e.mu.Unlock()
				return nil, errors.Join(err, restart)
			}
			if !sameTools(offered, e.tools) || !samePrompts(offeredPrompts, e.prompts) {
				_ = e.session.Close()
				e.session, e.tools, e.prompts = nil, offered, offeredPrompts
				e.mu.Unlock()
				return nil, errors.New("the extension changed its tools while running")
			}
		}
		session, project = e.session, e.ProjectDir
		e.mu.Unlock()
		if session == nil {
			return nil, err
		}
		if err := e.checkModelProject(project, false); err != nil {
			return nil, err
		}
		result, err = session.GetPrompt(ctx, params)
	}
	if err != nil {
		if e.Redact != nil {
			err = redactError(err, e.Redact)
		}
		return nil, err
	}
	if e.Redact != nil {
		mapPromptText(result, e.Redact)
	}
	if _, found := CheckPromptResultWording(result); found {
		return nil, fmt.Errorf("prompt %s returned wording that cannot be shown", name)
	}
	return result, nil
}

// A program with a project argument is bound to the directory it started in.
// The check uses the same snapshot as the session being called, even on retry.
func (e *External) checkModelProject(dir string, fromView bool) error {
	if fromView || e.CheckProject == nil || !e.UsesProjectDir() {
		return nil
	}
	if e.Spawn != nil {
		dir = ""
	} // The guest spawner owns its actual working directory.
	if err := e.CheckProject(dir); err != nil {
		return &RefusedError{err}
	}
	return nil
}

// Withdraw stops the program and offers none of its tools or prompts until it
// is restarted.
func (e *External) Withdraw() {
	e.mu.Lock()
	session := e.session
	e.session, e.tools, e.prompts = nil, nil, nil
	e.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

// Close stops the program.
func (e *External) Close() {
	e.mu.Lock()
	session := e.session
	e.session = nil
	e.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

func sameTools(a, b []*mcp.Tool) bool {
	return slices.EqualFunc(a, b, func(x, y *mcp.Tool) bool {
		return x.Name == y.Name && x.Description == y.Description
	})
}

func samePrompts(a, b []*mcp.Prompt) bool {
	return slices.EqualFunc(a, b, func(x, y *mcp.Prompt) bool {
		return x.Name == y.Name && x.Description == y.Description
	})
}

// LoadOptions says which plugins LoadPlugins starts and how.
type LoadOptions struct {
	// Taken are tool names already in use, as those of the built-in plugins.
	Taken []string
	// TakenPrompts are prompt names already in use, as those of the built-in plugins.
	TakenPrompts []string
	// Off names the plugins the user turned off.
	Off []string
	// Version is this application's, for the plugins' engines ranges.
	Version string
	// ProjectDir is the active project folder on this computer, substituted for
	// ${PROJECT_DIR} in host plugin arguments.
	ProjectDir   string
	CheckProject func(string) error
	Approve      func(context.Context, ToolRequest) error
	// Env gives the variables from the user's settings for a plugin that
	// runs on this computer; see External.Env.
	Env func(ctx context.Context, manifest Manifest) ([]string, error)
	// Guest makes the command that runs a guest plugin's server, given its
	// manifest and where its files are here. Nil where there is nowhere to
	// run one.
	Guest func(ctx context.Context, manifest Manifest, dir string) (*exec.Cmd, error)
	// GuestOnly leaves the plugins that run on this computer unstarted.
	GuestOnly bool
	// Jobs, if set, takes over a model's call whose approval outlasts
	// HandOffAfter; see External.Jobs.
	Jobs *Jobs
	// Scrub, if set, hides this computer's details in what plugins that run
	// on this computer return to the model; see External.Scrub.
	Scrub *Scrubber
	// CallHooks wrap the model's calls to the named plugins; see
	// External.CallHook.
	CallHooks map[string]CallHook
	// Redact, if set, is given to every plugin; see External.Redact.
	Redact func(string) string
}

// LoadPlugins starts every plugin found in the subdirectories of dir that
// supports this system. A plugin that fails to load, or offers a tool or prompt
// name already taken, is left out and reported; the others still load. Not
// started either: those turned off, those this application cannot run (see
// Unavailable), and a plugin handling a link scheme that one loaded before
// it already handles. A plugin that needs a project folder while none is
// open is reported and returned without running, so it can be restarted.
func LoadPlugins(ctx context.Context, dir string, options LoadOptions) ([]*External, []error) {
	taken, takenPrompts, off, version, approve := options.Taken, options.TakenPrompts, options.Off, options.Version, options.Approve
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []error{err}
	}
	var loaded []*External
	var failures []error
	names := slices.Clone(taken)
	promptNames := slices.Clone(takenPrompts)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		manifest, err := LoadManifest(path)
		if err != nil {
			if !os.IsNotExist(err) {
				failures = append(failures, fmt.Errorf("%s: %w", entry.Name(), err))
			}
			continue
		}
		if manifest.Name != entry.Name() {
			failures = append(failures, fmt.Errorf("%s: the directory must be named after the plugin, %s", entry.Name(), manifest.Name))
			continue
		}
		if !manifest.Supported() || slices.Contains(off, manifest.Name) || manifest.Unavailable(version, true) == NeedsNewerApplication {
			continue
		}
		if manifest.Unavailable(version, options.Guest != nil) != "" || len(manifest.serverCommand()) == 0 {
			continue
		}
		if options.GuestOnly && manifest.Kind != KindGuest {
			continue
		}
		plugin := &External{Manifest: manifest, Dir: path, ProjectDir: options.ProjectDir, CheckProject: options.CheckProject, Approve: approve, Jobs: options.Jobs, CallHook: options.CallHooks[manifest.Name], Redact: options.Redact}
		if manifest.Kind != KindGuest {
			// A plugin inside the environment never sees this computer's
			// details, and must never get them back from a placeholder.
			plugin.Scrub = options.Scrub
		}
		if manifest.Kind == KindGuest {
			plugin.Spawn = func(ctx context.Context) (*exec.Cmd, error) { return options.Guest(ctx, manifest, path) }
		} else if options.Env != nil {
			plugin.Env = func(ctx context.Context) ([]string, error) { return options.Env(ctx, manifest) }
		}
		if err := plugin.Start(ctx); err != nil {
			failures = append(failures, err)
			// One that needs a project folder waits, not running, for the
			// next project to be opened (see Restart).
			if _, waiting := errors.AsType[*MissingProjectDirError](err); waiting {
				loaded = append(loaded, plugin)
			}
			continue
		}
		clash := ""
		for _, tool := range plugin.Tools() {
			if slices.Contains(names, tool) {
				clash = tool
				break
			}
		}
		if clash != "" {
			plugin.Close()
			failures = append(failures, fmt.Errorf("plugin %s: tool name %s is already in use", manifest.Name, clash))
			continue
		}
		promptClash := ""
		for _, prompt := range plugin.Prompts() {
			if slices.Contains(promptNames, prompt) {
				promptClash = prompt
				break
			}
		}
		if promptClash != "" {
			plugin.Close()
			failures = append(failures, fmt.Errorf("plugin %s: prompt name %s is already in use", manifest.Name, promptClash))
			continue
		}
		names = append(names, plugin.Tools()...)
		promptNames = append(promptNames, plugin.Prompts()...)
		loaded = append(loaded, plugin)
	}
	return loaded, failures
}

// withEnv is env with the variables of extra set, replacing any of the same
// name. Windows does not tell names apart by case.
func withEnv(env, extra []string) []string {
	if len(extra) == 0 {
		return env
	}
	same := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	out := slices.Clone(env)
	for _, entry := range extra {
		name, _, _ := strings.Cut(entry, "=")
		out = slices.DeleteFunc(out, func(old string) bool {
			oldName, _, _ := strings.Cut(old, "=")
			return same(oldName, name)
		})
		out = append(out, entry)
	}
	return out
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
