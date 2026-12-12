package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// pluginLoadFailure is the plugin a load error is about and what the plugin
// page says about it, for the errors that name a tool, a field and a word,
// or list how the tools differ from their declaration.
func pluginLoadFailure(err error) (name, message string, ok bool) {
	if wording, found := errors.AsType[*hostbridge.WordingError](err); found {
		return wording.Plugin, wordingMessage(wording), true
	}
	if declaration, found := errors.AsType[*hostbridge.DeclarationError](err); found {
		return declaration.Plugin, "插件实际提供的工具与清单里声明的不一致，已拒绝加载：" + strings.Join(declaration.Diffs, "；"), true
	}
	return "", "", false
}

// wordingMessage is a WordingError for the user, in Chinese.
func wordingMessage(e *hostbridge.WordingError) string {
	what := "工具"
	if e.Prompt {
		what = "提示词"
	}
	return fmt.Sprintf("%s %s 的 %s 用了保留词“%s”，整个插件被拒绝加载。建议：%s。", what, e.Tool, e.Field, e.Word, hostbridge.WordingSuggestionZH(e.Word))
}

// sameStrings reports whether a and b hold the same strings, in any order.
func sameStrings(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// grantsCarry reports whether "always allow" for the plugin survives the
// change from before to after: it runs in the same place and declares the
// same permissions. A fresh install has nothing to carry.
func grantsCarry(before *hostbridge.Manifest, after hostbridge.Manifest) bool {
	return before != nil && before.Kind == after.Kind && sameStrings(before.Permissions, after.Permissions) &&
		sameStrings(before.PlatformShape(), after.PlatformShape())
}

// settingsShape is what decides whether values entered for a plugin's
// settings still mean the same: each setting's id, variable and type.
func settingsShape(m hostbridge.Manifest) []string {
	var shape []string
	if m.Contributes != nil {
		for _, setting := range m.Contributes.Settings {
			shape = append(shape, setting.ID+"\x00"+setting.Env+"\x00"+setting.Type)
		}
	}
	return shape
}

// settingsCarry reports whether what the user entered for the plugin is kept
// for the new version: it runs in the same place and its settings have the
// same ids, variables and types. A plugin inside the environment gets its
// values there anyway; one on this computer is reviewed for every version,
// so no unreviewed program on this computer ever receives them.
func settingsCarry(before *hostbridge.Manifest, after hostbridge.Manifest) bool {
	return before != nil && before.Kind == after.Kind && sameStrings(settingsShape(*before), settingsShape(after))
}

// devSurfaceChanges lists what a new version of a draft changes that reaches
// beyond its own code: where it runs, its permissions, settings, the
// addresses its pages may open, and desktop applications. A version that
// changes none of them may be installed without the user's review in
// development mode.
func devSurfaceChanges(before, after hostbridge.Manifest) []string {
	var changes []string
	if before.Kind != after.Kind {
		changes = append(changes, "target")
	}
	if !sameStrings(before.Permissions, after.Permissions) {
		changes = append(changes, "permissions")
	}
	if !sameStrings(settingsShapeFull(before), settingsShapeFull(after)) {
		changes = append(changes, "settings")
	}
	if !sameStrings(openURLs(before), openURLs(after)) {
		changes = append(changes, "openUrls")
	}
	if !sameStrings(desktopApps(before), desktopApps(after)) {
		changes = append(changes, "desktopApps")
	}
	if !reflect.DeepEqual(before.CLIApps(), after.CLIApps()) {
		changes = append(changes, "cliApps")
	}
	if !sameStrings(before.Roles, after.Roles) {
		changes = append(changes, "roles")
	}
	if !reflect.DeepEqual(before.Conversations(), after.Conversations()) {
		changes = append(changes, "conversations")
	}
	if !sameStrings(before.PlatformShape(), after.PlatformShape()) {
		changes = append(changes, "platform")
	}
	if before.IsProxy() || after.IsProxy() {
		changes = append(changes, "proxy")
	}
	return changes
}

func settingsShapeFull(m hostbridge.Manifest) []string {
	var shape []string
	if m.Contributes != nil {
		for _, setting := range m.Contributes.Settings {
			shape = append(shape, fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%q", setting.ID, setting.Env, setting.Type, setting.Required, setting.Choices))
		}
	}
	return shape
}

func openURLs(m hostbridge.Manifest) []string {
	var urls []string
	if m.Contributes != nil {
		for _, view := range m.Contributes.Views {
			for _, url := range view.OpenURLs {
				urls = append(urls, view.ID+"\x00"+url)
			}
		}
	}
	return urls
}

func desktopApps(m hostbridge.Manifest) []string {
	var apps []string
	if m.Contributes != nil {
		for _, app := range m.Contributes.DesktopApps {
			data := fmt.Sprintf("%+v", app)
			apps = append(apps, data)
		}
	}
	return apps
}

// installedManifest is the manifest of the plugin installed under name, if
// one is and can be read.
func (s *Server) installedManifest(name string) *hostbridge.Manifest {
	manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name))
	if err != nil || manifest.Name != name {
		return nil
	}
	return &manifest
}

// prepareUpgrade applies, before a new version of a plugin is put in place,
// what the user agreed to and entered for the old one that the new one does
// not keep: "always allow" is taken back and settings are forgotten. The
// grants are taken back first, so the new program never runs under one it
// does not keep; undo puts them back if the old version is restored.
// Settings forgotten stay forgotten, as they always were on replacing.
func (s *Server) prepareUpgrade(name string, before *hostbridge.Manifest, after hostbridge.Manifest) (keptGrants, keptSettings bool, undo func()) {
	grants := s.hostGrantStore()
	saved := grants.pluginGrants(name)
	keptGrants, keptSettings = grantsCarry(before, after), settingsCarry(before, after)
	if !keptGrants {
		_ = grants.revokePlugin(name)
	}
	if !keptSettings && before != nil {
		s.forgetPluginSettings(name)
	}
	return keptGrants, keptSettings, func() { grants.restore(saved) }
}

// pluginHardFailure is why the plugin just loaded failed, when it failed
// for a reason of its own rather than one that waits for the user.
func (s *Server) pluginHardFailure(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tools := s.hostTools
	if tools == nil || !tools.pluginFailed[name] {
		return "", false
	}
	return tools.pluginProblems[name], true
}

// installedPluginFailed reports whether the installed plugin failed to load
// for a reason of its own, or its manifest cannot be read: a new version
// replaces it without asking twice.
func (s *Server) installedPluginFailed(name string) (bool, string) {
	if _, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name)); err != nil && !os.IsNotExist(err) {
		return true, err.Error()
	}
	if problem, failed := s.pluginHardFailure(name); failed {
		return true, problem
	}
	return false, ""
}

// reloadAndVerify starts the tools again after a plugin was put in place,
// and, if the new version fails to load for a reason of its own, puts the
// previous state back: the new folder goes to plugins-removed marked as
// failed, the old one (aside, if any) returns, undo restores its grants, and
// the tools start once more. It reports why the new version was refused.
// Nothing is verified while the tools cannot start (the environment is not
// running for a plugin inside it); the plugin is then checked whenever it
// loads.
func (s *Server) reloadAndVerify(name, aside string, undo func()) error {
	restart := s.hostToolsRestart
	if restart == nil {
		restart = func() {
			s.closeHostTools()
			s.ensureHostToolsIfReady()
		}
	}
	s.closeHostTools()
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready && s.hostToolsView().Enabled && s.hostToolsRestart == nil {
		return nil
	}
	restart()
	problem, failed := s.pluginHardFailure(name)
	if !failed {
		return nil
	}
	diagnostics.Log("warn", "host-tools", fmt.Sprintf("plugin %s new version failed to load; restoring the previous one", name))
	s.closeHostTools()
	target := filepath.Join(s.hostPluginDir(), name)
	removed := filepath.Join(s.profile, "plugins-removed")
	if err := os.MkdirAll(removed, 0o700); err == nil {
		_ = os.Rename(target, filepath.Join(removed, name+"-"+time.Now().Format("20060102-150405")+"-failed"))
	}
	if _, err := os.Lstat(target); err == nil {
		_ = os.RemoveAll(target)
	}
	if aside != "" {
		_ = os.Rename(aside, target)
	}
	if undo != nil {
		undo()
	}
	restart()
	if aside != "" {
		return errors.New("新版本加载失败，已恢复旧版本：" + problem)
	}
	return errors.New("插件加载失败，没有安装：" + problem)
}
