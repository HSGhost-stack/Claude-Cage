package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// draftChanges is how a draft under review differs from the version of the
// same plugin installed now, for the review page: what files changed, and,
// apart from those, what it is allowed to do.
type draftChanges struct {
	PreviousVersion string            `json:"previous_version"`
	PreviousKind    string            `json:"previous_kind"`
	Files           []draftFileChange `json:"files"`
	// PermissionsAdded and PermissionsRemoved compare declared permissions.
	PermissionsAdded   []string `json:"permissions_added"`
	PermissionsRemoved []string `json:"permissions_removed"`
	// Surface lists the other declarations reaching beyond the plugin's own
	// code that changed: settings, openUrls, desktopApps, proxy.
	Surface []string `json:"surface"`
	// Tools compare the two declarations, where both declare their tools.
	ToolsAdded   []string `json:"tools_added"`
	ToolsRemoved []string `json:"tools_removed"`
	ToolsChanged []string `json:"tools_changed"`
	// HadAlways says the installed version is allowed without asking.
	HadAlways bool `json:"had_always"`
	// SettingsSame says its settings have the same ids, variables and
	// types; with the same place to run, what the user entered is kept.
	SettingsSame bool `json:"settings_same"`
	// HadSettings says the user entered something for the installed version.
	HadSettings bool `json:"had_settings"`
}

type draftFileChange struct {
	Path string `json:"path"`
	// Status is added, removed or changed.
	Status string `json:"status"`
}

// fileDigests are the plain files below dir by path, without those named in
// skip.
func fileDigests(dir string, skip ...string) map[string]string {
	digests := map[string]string{}
	_ = filepath.WalkDir(dir, func(current string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, current)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if slices.Contains(skip, rel) {
			return nil
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		digests[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	return digests
}

// draftForm is a manifest in the form of a draft's extension.json, so the
// installed version and the draft compare field by field.
func draftForm(m hostbridge.Manifest) string {
	target := hostbridge.DraftTargetWorkspace
	if m.Kind == hostbridge.KindHost {
		target = hostbridge.DraftTargetLocal
	}
	perms := m.Permissions
	if perms == nil {
		perms = []string{}
	}
	data, _ := json.MarshalIndent(hostbridge.DraftManifest{Name: m.Name, DisplayName: m.DisplayName, Version: m.Version, Description: m.Description,
		Icon: m.Icon, Target: target, Platforms: m.Platforms, Permissions: perms, Categories: m.Categories, Roles: m.Roles, Contributes: m.Contributes}, "", "  ")
	return string(data) + "\n"
}

// normalizedDraftManifest is the draft's extension.json in draftForm.
func normalizedDraftManifest(raw []byte) (string, bool) {
	draft, err := hostbridge.ParseDraftManifest(raw)
	if err != nil {
		return "", false
	}
	if draft.Permissions == nil {
		draft.Permissions = []string{}
	}
	data, _ := json.MarshalIndent(draft, "", "  ")
	return string(data) + "\n", true
}

// draftChangesFor compares the review copy in reviewDir, translated as
// manifest, with the plugin installed under its name.
func (s *Server) draftChangesFor(reviewDir string, manifest hostbridge.Manifest) *draftChanges {
	installedDir := filepath.Join(s.hostPluginDir(), manifest.Name)
	before := s.installedManifest(manifest.Name)
	if before == nil {
		return nil
	}
	changes := &draftChanges{PreviousVersion: before.Version, PreviousKind: before.Kind, Files: []draftFileChange{},
		PermissionsAdded: []string{}, PermissionsRemoved: []string{}, Surface: []string{},
		ToolsAdded: []string{}, ToolsRemoved: []string{}, ToolsChanged: []string{}}
	now := fileDigests(reviewDir, hostbridge.DraftManifestFile)
	was := fileDigests(installedDir, hostbridge.ManifestFile)
	var paths []string
	for path := range now {
		paths = append(paths, path)
	}
	for path := range was {
		if _, ok := now[path]; !ok {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	if raw, err := os.ReadFile(filepath.Join(reviewDir, hostbridge.DraftManifestFile)); err == nil {
		if normal, ok := normalizedDraftManifest(raw); !ok || normal != draftForm(*before) {
			changes.Files = append(changes.Files, draftFileChange{Path: hostbridge.DraftManifestFile, Status: "changed"})
		}
	}
	for _, path := range paths {
		switch newSum, oldSum := now[path], was[path]; {
		case oldSum == "":
			changes.Files = append(changes.Files, draftFileChange{Path: path, Status: "added"})
		case newSum == "":
			changes.Files = append(changes.Files, draftFileChange{Path: path, Status: "removed"})
		case newSum != oldSum:
			changes.Files = append(changes.Files, draftFileChange{Path: path, Status: "changed"})
		}
	}
	for _, permission := range manifest.Permissions {
		if !slices.Contains(before.Permissions, permission) {
			changes.PermissionsAdded = append(changes.PermissionsAdded, permission)
		}
	}
	for _, permission := range before.Permissions {
		if !slices.Contains(manifest.Permissions, permission) {
			changes.PermissionsRemoved = append(changes.PermissionsRemoved, permission)
		}
	}
	for _, change := range devSurfaceChanges(*before, manifest) {
		if change != "target" && change != "permissions" {
			changes.Surface = append(changes.Surface, change)
		}
	}
	oldTools, oldDeclared := before.DeclaredTools()
	newTools, newDeclared := manifest.DeclaredTools()
	if oldDeclared && newDeclared {
		oldByName := map[string]string{}
		for _, tool := range oldTools {
			data, _ := json.Marshal(tool)
			oldByName[tool.Name] = string(data)
		}
		for _, tool := range newTools {
			data, _ := json.Marshal(tool)
			old, found := oldByName[tool.Name]
			switch {
			case !found:
				changes.ToolsAdded = append(changes.ToolsAdded, tool.Name)
			case old != string(data):
				changes.ToolsChanged = append(changes.ToolsChanged, tool.Name)
			}
			delete(oldByName, tool.Name)
		}
		for name := range oldByName {
			changes.ToolsRemoved = append(changes.ToolsRemoved, name)
		}
		sort.Strings(changes.ToolsRemoved)
	}
	changes.HadAlways = s.hostGrantStore().allowed(hostGrantPlugin+manifest.Name, before.Permissions)
	changes.SettingsSame = sameStrings(settingsShape(*before), settingsShape(manifest))
	s.pluginSettingsMu.Lock()
	_, changes.HadSettings = s.readPluginSettings()[manifest.Name]
	s.pluginSettingsMu.Unlock()
	return changes
}
