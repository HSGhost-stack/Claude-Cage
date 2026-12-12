package hostbridge

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cagecmd"
)

// CLIApp adds a terminal program without assuming that it has a desktop app,
// multiple accounts or a writable MCP configuration. App is also its command
// after "cage". With NPM, command[0] names a bin provided by that package.
type CLIApp struct {
	App          string        `json:"app"`
	Title        string        `json:"title"`
	NPM          string        `json:"npm,omitempty"`
	SearchClient *SearchClient `json:"searchClient,omitempty"`
	AccountCLI
}

var cliAppsSince = [3]int{0, 2, 14}

func (m Manifest) CLIApps() []CLIApp {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.CLIApps
}

// Only literal package names with an exact version. No npm tags, URLs,
// local paths, options or scripts are accepted as an installation source.
var cliPackage = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*@(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func (m Manifest) checkCLIApps() error {
	apps := m.CLIApps()
	if len(apps) == 0 {
		return nil
	}
	if m.Kind != KindGuest || len(apps) > 4 {
		return fmt.Errorf("cliApps: at most four, for guest plugins only")
	}
	if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], cliAppsSince[:]) < 0 {
		return fmt.Errorf("cliApps need engines.cage of at least %d.%d.%d", cliAppsSince[0], cliAppsSince[1], cliAppsSince[2])
	}
	for i, app := range apps {
		if !validID(app.App) || !cagecmd.ValidAccountName(app.App) ||
			slices.ContainsFunc(apps[:i], func(other CLIApp) bool { return app.App == other.App }) ||
			slices.ContainsFunc(m.Clients(), func(c ClientDeclaration) bool { return app.App == c.App || c.CLI != nil && app.App == c.CommandName() }) ||
			slices.ContainsFunc(m.Accounts(), func(a AccountsApp) bool { return app.App == a.App || app.App == a.CommandName() }) {
			return fmt.Errorf("cliApps: app %q is invalid, reserved or repeated", app.App)
		}
		if app.Title == "" || strings.TrimSpace(app.Title) != app.Title || len(app.Title) > 80 || !validArgument(app.Title) {
			return fmt.Errorf("cliApps %s: a short title is required", app.App)
		}
		if err := app.AccountCLI.check("cliApps " + app.App); err != nil {
			return err
		}
		if app.SearchClient != nil {
			if err := checkSearchClient(*app.SearchClient, "cliApps "+app.App+": searchClient"); err != nil {
				return err
			}
		}
		if app.NPM != "" && (len(app.NPM) > 240 || !cliPackage.MatchString(app.NPM) || strings.Contains(app.Command[0], "/")) {
			return fmt.Errorf("cliApps %s: npm requires a package@x.y.z and a program name", app.App)
		}
	}
	return nil
}
