package hostbridge

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cagecmd"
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
//
// A declaration that names the application's terminal program (CLI) also
// makes it an agent of the workbench without an accounts plugin: it is
// offered where a new terminal is chosen and answers `cage <command>`, with
// the sign-in of the real home. An accounts plugin for the same application
// replaces that with its accounts.
type ClientDeclaration struct {
	// App names the application, as an accounts plugin names it: its
	// accounts' homes are given the server too.
	App string `json:"app"`
	// Title is the application's name as people know it; App when empty.
	Title string `json:"title,omitempty"`
	// Command is the word after `cage` that starts CLI; App when empty.
	Command string `json:"command,omitempty"`
	// CLI is the application's terminal program, if it has one.
	CLI *AccountCLI `json:"cli,omitempty"`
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

// agentTraitsSince is the first application version that reads what makes
// a declared application an agent of the workbench: a client's title,
// command and cli, and a terminal program's resume arguments. Older ones
// reject the fields.
var agentTraitsSince = [3]int{0, 2, 12}

// usesAgentTraits reports whether the declaration has a field older
// application versions reject.
func (c ClientDeclaration) usesAgentTraits() bool {
	return c.Title != "" || c.Command != "" || c.CLI != nil
}

// DisplayTitle is the application's name for people.
func (c ClientDeclaration) DisplayTitle() string {
	if c.Title != "" {
		return c.Title
	}
	return c.App
}

// CommandName is the word after `cage` that starts the terminal program.
func (c ClientDeclaration) CommandName() string {
	if c.Command != "" {
		return c.Command
	}
	return c.App
}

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
	if err := c.checkAgent(where); err != nil {
		return err
	}
	return checkSearchClient(SearchClient{MCPConfig: c.MCPConfig, Route: c.Route}, where)
}

// checkAgent validates what makes the application an agent of the
// workbench: its name, and the terminal program with the word that starts
// it, which must not be a command the application has.
func (c ClientDeclaration) checkAgent(where string) error {
	if strings.TrimSpace(c.Title) != c.Title || len(c.Title) > 80 {
		return fmt.Errorf("%s: title is too long, or has spaces around it", where)
	}
	if c.CLI == nil {
		if c.Command != "" {
			return fmt.Errorf("%s: command needs a cli, the terminal program it starts", where)
		}
		return nil
	}
	switch {
	case c.Command != "" && (!pluginName.MatchString(c.Command) || len(c.Command) > 40 || !cagecmd.ValidAccountName(c.Command)):
		return fmt.Errorf("%s: command %q must be lowercase letters, digits and hyphens, and not a command the application has", where, c.Command)
	case c.Command == "" && !cagecmd.ValidAccountName(c.App):
		return fmt.Errorf("%s: app %q is a command the application has; give another command", where, c.App)
	}
	return c.CLI.check(where + ": cli")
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
	var desktopApps, apps, commands []string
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
		if !client.usesAgentTraits() {
			continue
		}
		if floor, ok := engineFloor(engines); !ok || slices.Compare(floor[:], agentTraitsSince[:]) < 0 {
			return fmt.Errorf("clients %s: title, command and cli need engines.cage of at least %d.%d.%d", client.App, agentTraitsSince[0], agentTraitsSince[1], agentTraitsSince[2])
		}
		if client.CLI != nil {
			if slices.Contains(commands, client.CommandName()) {
				return fmt.Errorf("clients %s: command is repeated", client.App)
			}
			commands = append(commands, client.CommandName())
		}
	}
	return nil
}
