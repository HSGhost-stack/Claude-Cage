package hostbridge

import (
	"fmt"
	"slices"
	"strings"
)

// ClientDeclaration says where an assistant application in the environment
// keeps its MCP servers and its global instructions, so that Cage gives it
// the computer server and asks it to use the project search tools. It is
// data, not code: Cage's own program writes the files.
//
// Cage ships declarations of its own (Codex and Antigravity); a plugin adds
// one with contributes.clients, and an accounts plugin's searchClient is
// one too. Of declarations for the same app, a plugin's replaces Cage's
// whole, and of two plugins' the first by plugin name is used.
type ClientDeclaration struct {
	// App names the application, as an accounts plugin names it: its
	// accounts' homes are given the server too.
	App string `json:"app"`
	// DesktopApp is the desktop application it is: one of the plugin's
	// desktopApps, or <plugin>/<id>. Once that is installed the files are
	// written even before the application first starts. Without it, or
	// before it is installed, a home is given the server when it already
	// has the application's configuration folder.
	DesktopApp string       `json:"desktopApp,omitempty"`
	MCPConfig  ClientConfig `json:"mcpConfig"`
	Route      ClientRoute  `json:"route"`
}

// clientsSince is the first application version that reads
// contributes.clients; older ones reject the field.
var clientsSince = [3]int{0, 2, 9}

// DesktopAppRef is the plugin and id of the declaration's desktop
// application, plugin being the declaring plugin's name.
func (c ClientDeclaration) DesktopAppRef(plugin string) (string, string) {
	owner, id, found := strings.Cut(c.DesktopApp, "/")
	if !found {
		return plugin, c.DesktopApp
	}
	return owner, id
}

// Check validates a declaration. desktopApps are the declaring plugin's
// own desktop applications; nil skips that check (Cage's own declarations).
func (c ClientDeclaration) Check(where string, desktopApps []string) error {
	if !validID(c.App) {
		return fmt.Errorf("%s: app %q is not valid", where, c.App)
	}
	where += " " + c.App
	if c.DesktopApp != "" {
		match := appRef.FindStringSubmatch(c.DesktopApp)
		switch {
		case match == nil || len(c.DesktopApp) > 81:
			return fmt.Errorf("%s: desktopApp must be one of this plugin's desktopApps, or <plugin>/<id>", where)
		case desktopApps != nil && match[1] == "" && !slices.Contains(desktopApps, match[2]):
			return fmt.Errorf("%s: desktopApp %q is not one of this plugin's desktopApps", where, c.DesktopApp)
		}
	}
	return checkSearchClient(SearchClient{MCPConfig: c.MCPConfig, Route: c.Route}, where)
}

// checkSearchClient validates the files a client declaration names.
func checkSearchClient(client SearchClient, where string) error {
	if err := client.MCPConfig.check(where + ": mcpConfig"); err != nil {
		return err
	}
	if !validHomePath(client.Route.Instructions) {
		return fmt.Errorf("%s: route.instructions must be the application's global instructions file, written ~/...", where)
	}
	if client.Route.DisableTools != nil {
		if err := client.Route.DisableTools.check(where + ": route.disableTools"); err != nil {
			return err
		}
	}
	return nil
}

// Clients are the client declarations the plugin adds.
func (m Manifest) Clients() []ClientDeclaration {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.Clients
}

func (m Manifest) checkClients() error {
	clients := m.Clients()
	if len(clients) == 0 {
		return nil
	}
	if len(clients) > 4 {
		return fmt.Errorf("clients: at most four")
	}
	engines := ""
	if m.Engines != nil {
		engines = m.Engines.Cage
	}
	if floor, ok := engineFloor(engines); !ok || slices.Compare(floor[:], clientsSince[:]) < 0 {
		return fmt.Errorf("contributes.clients needs engines.cage of at least %d.%d.%d", clientsSince[0], clientsSince[1], clientsSince[2])
	}
	var desktopApps, apps []string
	for _, app := range m.Contributes.DesktopApps {
		desktopApps = append(desktopApps, app.ID)
	}
	for _, client := range clients {
		if err := client.Check("clients", desktopApps); err != nil {
			return err
		}
		if slices.Contains(apps, client.App) {
			return fmt.Errorf("clients %s: app is repeated", client.App)
		}
		apps = append(apps, client.App)
	}
	return nil
}
