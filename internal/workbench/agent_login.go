package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
)

// An optional data file lets an older host ignore this capability without
// rejecting the plugin's strict manifest. Only an installed active adapter's
// own registry ID can opt in, and only for exact HTTPS authorization paths.
const agentLoginFile = "agent-login.json"

var agentLoginURL = regexp.MustCompile(`^https://[a-z0-9][a-z0-9.-]*\.[a-z]{2,63}/[a-zA-Z0-9_./-]+$`)

func (s *Server) agentLoginURLs(p pluginApp) []string {
	plugin := p.plugin
	if plugin == "" && p.desktop != nil {
		plugin = p.desktop.plugin
	}
	urls := s.pluginLoginURLs(plugin, p.app.App)
	if owner := p.providers[agentCapTerminal]; owner != "" && owner != plugin {
		for _, endpoint := range s.pluginLoginURLs(owner, p.app.App) {
			if !slices.Contains(urls, endpoint) {
				urls = append(urls, endpoint)
			}
		}
	}
	return urls
}

func (s *Server) pluginLoginURLs(plugin, app string) []string {
	if plugin == "" {
		return nil
	}
	file := filepath.Join(s.hostPluginDir(), plugin, agentLoginFile)
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return nil
	}
	data, err := os.ReadFile(file)
	var endpoints map[string][]string
	if err != nil || json.Unmarshal(data, &endpoints) != nil {
		return nil
	}
	urls := endpoints[app]
	if len(urls) > 8 {
		return nil
	}
	for _, endpoint := range urls {
		if len(endpoint) > 400 || !agentLoginURL.MatchString(endpoint) || strings.Contains(endpoint, "..") || strings.HasSuffix(endpoint, "/") {
			return nil
		}
	}
	return urls
}

func (s *Server) agentLoginRules(prefs agentPreferences) map[string]bool {
	rules := map[string]bool{}
	values := prefs.values()
	for _, app := range s.agentApps() {
		for _, endpoint := range s.agentLoginURLs(app) {
			// If providers share an authorization URL, the private setting wins.
			rules[endpoint] = rules[endpoint] || !values[app.app.App].ReuseLogin
		}
	}
	return rules
}

// The guest browser receives only public endpoints and their isolation
// flags. No plugin is given a new browser API or access to login data.
func (s *Server) linuxAgentLoginPreferences(prefs agentPreferences) string {
	data, _ := json.Marshal(s.agentLoginRules(prefs))
	return `(
file=/etc/workbench/agent-login.json
rules=` + shellescape.Quote(string(data)) + `
if ! test -r "$file" || [ "$(cat "$file")" != "$rules" ]; then
  tmp=$(sudo mktemp "$file.XXXXXXXX") || exit 1
  trap 'sudo rm -f "$tmp"' EXIT
  printf '%s' "$rules" | sudo tee "$tmp" >/dev/null || exit 1
  sudo chmod 0644 "$tmp" || exit 1
  sudo mv -f "$tmp" "$file" || exit 1
fi
) || exit 1`
}
