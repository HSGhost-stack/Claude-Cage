package workbench

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// A live importer is bundled with the host, never selected by a path in
// a plugin. An installed adapter may only contribute its own static palettes.
type appearanceSource struct {
	ID     string       `json:"id"`
	Title  string       `json:"title"`
	Themes *agentThemes `json:"themes,omitempty"`
}

type agentThemes struct {
	Light AppearanceTheme `json:"lightTheme"`
	Dark  AppearanceTheme `json:"darkTheme"`
}

func readAgentThemes(root, plugin, id string) *agentThemes {
	if plugin == "" {
		return nil
	}
	path := filepath.Join(root, plugin, "agent-appearance.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil
	}
	raw, err := os.ReadFile(path)
	var themes map[string]agentThemes
	if err != nil || json.Unmarshal(raw, &themes) != nil {
		return nil
	}
	pair, ok := themes[id]
	if !ok || validateAppearanceTheme(pair.Light) != nil || validateAppearanceTheme(pair.Dark) != nil {
		return nil
	}
	// A package cannot claim the identity of a saved user theme.
	pair.Light.Preset, pair.Dark.Preset = "", ""
	return &pair
}

func (s *Server) appearanceSources(w http.ResponseWriter, _ *http.Request) {
	sources := []appearanceSource{}
	if local, ok := localCodexAppearanceSource(); ok {
		sources = append(sources, local)
	}
	for _, p := range s.agentApps() {
		if p.problem != "" {
			continue
		}
		if themes := readAgentThemes(s.hostPluginDir(), p.plugin, p.app.App); themes != nil {
			sources = append(sources, appearanceSource{ID: p.app.App, Title: p.app.Title, Themes: themes})
		}
	}
	jsonReply(w, map[string]any{"sources": sources})
}
