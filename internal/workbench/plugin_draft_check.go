package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// guestDraftRoot is where the plugin studio keeps drafts being written,
// under the user's home in the environment.
const guestDraftRoot = ".local/share/plugin-drafts"

const guestTarDraftScript = `set -e
dir="$HOME/$1/$2"
[ -d "$dir" ] && [ ! -L "$dir" ] || exit 2
tar -cf - -C "$dir" .`

// guestTrialCleanupScript removes the folder a plugin ran from once, with
// the notes the run script leaves beside it.
const guestTrialCleanupScript = `dir="$HOME/$1"
if [ -f "$dir.pid" ]; then kill "$(cat "$dir.pid")" 2>/dev/null; fi
rm -rf -- "$dir" "$dir.pid" "$dir.env"`

// draftLoadTimeout bounds one load check: reading the draft, running it once
// and its checks.
const draftLoadTimeout = 90 * time.Second

// draftCheck is what a load check found.
type draftCheck struct {
	// Tools are those the plugin offers: listed by running it, or, for one
	// that runs on this computer, as declared.
	Tools []*mcp.Tool
	// Where is "workspace" when the plugin was run once inside the
	// environment, "declaration" when its declaration was checked instead,
	// or "manifest" for a forwarded service.
	Where    string
	Warnings []string
}

// studioCallHook adds this computer's checks to the plugin studio's own:
// plugin_validate also runs the full load check, and plugin_submit_draft
// refuses a draft that fails it and, for a draft the user installed in
// development mode, installs the new version when nothing but its code
// changed.
func (s *Server) studioCallHook(ctx context.Context, tool string, arguments json.RawMessage, next func(context.Context) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error) {
	switch tool {
	case "plugin_validate":
		result, err := next(ctx)
		if err != nil || result == nil || result.IsError {
			return result, err
		}
		report, ok := studioReport(result)
		if !ok || report["ok"] != true {
			return result, nil
		}
		name, _ := report["name"].(string)
		check, checkErr := s.draftLoadCheck(ctx, name)
		mergeLoadCheck(report, check, checkErr)
		return studioResult(report, false), nil
	case "plugin_submit_draft":
		var args struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(arguments, &args)
		check, checkErr := s.draftLoadCheck(ctx, args.Name)
		if checkErr != nil {
			report := map[string]any{"ok": false, "name": args.Name, "errors": []any{}, "warnings": []any{}}
			mergeLoadCheck(report, check, checkErr)
			data, _ := json.MarshalIndent(report, "", "  ")
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "validation failed; fix errors before submitting:\n" + string(data)}}}, nil
		}
		result, err := next(ctx)
		if err != nil || result == nil || result.IsError {
			return result, err
		}
		report, ok := studioReport(result)
		if !ok || report["submitted"] != true {
			return result, nil
		}
		if message := s.devReload(ctx, args.Name); message != "" {
			report["message"] = "Draft validated and submitted. " + message
			return studioResult(report, false), nil
		}
		return result, nil
	}
	return next(ctx)
}

// studioReport is the JSON object a plugin studio tool answered with.
func studioReport(result *mcp.CallToolResult) (map[string]any, bool) {
	if len(result.Content) != 1 {
		return nil, false
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		return nil, false
	}
	var report map[string]any
	if json.Unmarshal([]byte(text.Text), &report) != nil || report == nil {
		return nil, false
	}
	return report, true
}

func studioResult(report map[string]any, isError bool) *mcp.CallToolResult {
	data, _ := json.MarshalIndent(report, "", "  ")
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

// mergeLoadCheck adds what the load check found to a studio report.
func mergeLoadCheck(report map[string]any, check draftCheck, err error) {
	list := func(key string) []any {
		items, _ := report[key].([]any)
		return items
	}
	warnings := list("warnings")
	for _, warning := range check.Warnings {
		warnings = append(warnings, warning)
	}
	report["warnings"] = warnings
	if err != nil {
		report["errors"] = append(list("errors"), forModel(err))
		report["ok"] = false
		report["load_check"] = map[string]any{"ran": false}
		return
	}
	tools := []any{}
	for _, tool := range check.Tools {
		pageOnly := false
		if ui, ok := tool.Meta["ui"].(map[string]any); ok {
			if who, ok := ui["visibility"].([]any); ok {
				pageOnly = !slices.Contains(who, any("model")) && slices.Contains(who, any("app"))
			}
		}
		tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "page_only": pageOnly})
	}
	if check.Where != "manifest" {
		report["tools"] = tools
	}
	report["load_check"] = map[string]any{"ran": true, "where": check.Where}
}

// forModel is a load check's error for the one who wrote the draft: what is
// wrong and where, without this computer's details.
func forModel(err error) string {
	if wording, ok := errors.AsType[*hostbridge.WordingError](err); ok {
		return wording.Detail()
	}
	if declaration, ok := errors.AsType[*hostbridge.DeclarationError](err); ok {
		return declaration.Detail()
	}
	return err.Error()
}

// forUser is a load check's error for the plugin page, in Chinese where it
// names a tool, field and word or a declaration's differences.
func forUser(err error) string {
	if _, message, ok := pluginLoadFailure(err); ok {
		return message
	}
	return err.Error()
}

// draftLoadCheck reads the draft as it is now in the environment and runs
// the full load check on it.
func (s *Server) draftLoadCheck(ctx context.Context, name string) (draftCheck, error) {
	if !hostbridge.ValidPluginName(name) {
		return draftCheck{}, errors.New("invalid draft name")
	}
	ctx, cancel := context.WithTimeout(ctx, draftLoadTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "draft-check-*")
	if err != nil {
		return draftCheck{}, fmt.Errorf("the full load check could not run (%v); try again", err)
	}
	defer os.RemoveAll(dir)
	if err := s.fetchDraftSource(ctx, name, dir); err != nil {
		return draftCheck{}, fmt.Errorf("the full load check could not run: %v; try again", err)
	}
	manifest, _, err := hostbridge.ValidateDraftDir(dir, name, "", "")
	if err != nil {
		return draftCheck{}, err
	}
	return s.checkDraftLoad(ctx, dir, manifest)
}

// fetchDraftSource copies the draft being written in the environment to dst.
func (s *Server) fetchDraftSource(ctx context.Context, name, dst string) error {
	if s.draftSourceOverride != "" {
		return copyPlainTree(filepath.Join(s.draftSourceOverride, name), dst)
	}
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		return errors.New("the workspace is not running")
	}
	run, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := s.sshCommand(run, "-T", s.sshTarget(), "--", "sh -c "+shellQuote(guestTarDraftScript)+" sh "+shellQuote(guestDraftRoot)+" "+shellQuote(name))
	out, err := cmd.Output()
	if err != nil {
		return errors.New("the draft folder could not be read")
	}
	if int64(len(out)) > draftTarLimit {
		return errors.New("the draft is too large")
	}
	return extractPlainTar(bytes.NewReader(out), dst)
}

// checkDraftLoad applies to a draft in dir (with its extension.json) every
// check loading it would apply. A plugin inside the environment is run there
// once, from a folder of its own, and stopped again; one on this computer is
// never run before the user reviews it, so its declaration is checked
// instead; a forwarded service is checked when it is installed.
func (s *Server) checkDraftLoad(ctx context.Context, dir string, manifest hostbridge.Manifest) (draftCheck, error) {
	if manifest.IsProxy() || len(manifest.ServerCommand()) == 0 {
		return draftCheck{Where: "manifest"}, nil
	}
	if manifest.Kind != hostbridge.KindGuest {
		declared, _ := manifest.DeclaredTools()
		var tools []*mcp.Tool
		for _, item := range declared {
			tool, err := item.Tool()
			if err != nil {
				return draftCheck{}, err
			}
			tools = append(tools, tool)
		}
		return draftCheck{Tools: tools, Where: "declaration"}, s.checkToolNames(manifest.Name, tools, nil)
	}
	spawnFor := s.pluginTrialSpawn
	if spawnFor == nil {
		spawnFor = s.guestTrialCommand
	}
	var cleanups []func()
	defer func() {
		for _, cleanup := range cleanups {
			cleanup()
		}
	}()
	spawn := func(ctx context.Context) (*exec.Cmd, error) {
		cmd, cleanup, err := spawnFor(ctx, manifest, dir)
		if cleanup != nil {
			cleanups = append(cleanups, cleanup)
		}
		return cmd, err
	}
	tools, prompts, err := hostbridge.Probe(ctx, manifest, dir, spawn, nil)
	if err != nil {
		var wording *hostbridge.WordingError
		var declaration *hostbridge.DeclarationError
		if requiredSettings(manifest) && !errors.As(err, &wording) && !errors.As(err, &declaration) {
			return draftCheck{Where: "workspace", Warnings: []string{"the server could not be started without the settings the user enters (" + err.Error() + "); it is checked again once installed and set up"}}, nil
		}
		return draftCheck{}, err
	}
	var promptNames []string
	for _, prompt := range prompts {
		promptNames = append(promptNames, prompt.Name)
	}
	return draftCheck{Tools: tools, Where: "workspace"}, s.checkToolNames(manifest.Name, tools, promptNames)
}

func requiredSettings(manifest hostbridge.Manifest) bool {
	if manifest.Contributes == nil {
		return false
	}
	return slices.ContainsFunc(manifest.Contributes.Settings, func(setting hostbridge.Setting) bool { return setting.Required })
}

// checkToolNames refuses tool and prompt names already offered by the
// built-in tools or by another plugin loaded now.
func (s *Server) checkToolNames(name string, tools []*mcp.Tool, prompts []string) error {
	taken := hostBuiltinTools()
	takenPrompts := []string{hostCommandsPlugin}
	s.mu.Lock()
	if current := s.hostTools; current != nil {
		for _, plugin := range current.plugins {
			if plugin.Manifest.Name != name {
				taken = append(taken, plugin.Tools()...)
				takenPrompts = append(takenPrompts, plugin.Prompts()...)
			}
		}
	}
	s.mu.Unlock()
	for _, tool := range tools {
		// A tool for the plugin's page alone takes no name from the model's.
		if ui, ok := tool.Meta["ui"].(map[string]any); ok {
			if who, ok := ui["visibility"].([]any); ok && !slices.Contains(who, any("model")) {
				continue
			}
		}
		if slices.Contains(taken, tool.Name) {
			return fmt.Errorf("tool name %s is already in use by the built-in tools or another installed plugin; choose another name", tool.Name)
		}
	}
	for _, prompt := range prompts {
		if slices.Contains(takenPrompts, prompt) {
			return fmt.Errorf("prompt name %s is already in use; choose another name", prompt)
		}
	}
	return nil
}

// guestTrialCommand copies a draft into a folder of its own in the
// environment and returns the command that runs its server there once, as
// the run script runs an installed plugin, with only the defaults of its
// settings. cleanup removes the folder.
func (s *Server) guestTrialCommand(ctx context.Context, manifest hostbridge.Manifest, dir string) (*exec.Cmd, func(), error) {
	command, err := hostbridge.ExpandCommand(manifest.ServerCommand(), s.guestActiveProjectDir())
	if err != nil {
		return nil, nil, err
	}
	archive, digest, err := packPlugin(dir)
	if err != nil {
		return nil, nil, err
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	folder := guestPluginRoot + "/.check-" + guestPluginFolder(manifest.Name) + "-" + hex.EncodeToString(suffix)
	cleanup := func() {
		done, cancel := context.WithTimeout(s.lifetimeContext(), 15*time.Second)
		defer cancel()
		_ = s.sshCommand(done, "-T", s.sshTarget(), "--", "sh -c "+shellQuote(guestTrialCleanupScript)+" sh "+shellQuote(folder)).Run()
	}
	prepare, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	sync := s.sshCommand(prepare, "-T", s.sshTarget(), "--", "sh -c "+shellQuote(guestPluginSyncScript)+" sh "+shellQuote(folder)+" "+shellQuote(digest))
	sync.Stdin = bytes.NewReader(archive)
	if output, err := sync.CombinedOutput(); err != nil {
		return nil, cleanup, fmt.Errorf("copying the draft: %w: %s", err, strings.TrimSpace(string(output)))
	}
	settings := "0"
	var defaults []string
	if manifest.Contributes != nil {
		for _, setting := range manifest.Contributes.Settings {
			if setting.Type != hostbridge.SettingSecret && setting.Default != "" {
				defaults = append(defaults, setting.Env+"="+setting.Default)
			}
		}
	}
	if len(defaults) > 0 {
		write := s.sshCommand(prepare, "-T", s.sshTarget(), "--", "sh -c "+shellQuote(guestPluginSettingsScript)+" sh "+shellQuote(folder))
		write.Stdin = strings.NewReader(guestPluginSettingsFile(defaults))
		if output, err := write.CombinedOutput(); err != nil {
			return nil, cleanup, fmt.Errorf("writing the draft's settings: %w: %s", err, strings.TrimSpace(string(output)))
		}
		settings = "1"
	}
	line := "sh -c " + shellQuote(guestPluginRunScript) + " sh " + shellQuote(folder) + " " + settings
	for _, argument := range command {
		line += " " + shellQuote(argument)
	}
	return s.sshCommand(s.lifetimeContext(), "-T", s.sshTarget(), "--", line), cleanup, nil
}
