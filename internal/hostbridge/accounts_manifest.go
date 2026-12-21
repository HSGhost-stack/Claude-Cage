package hostbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/cagecmd"
)

// AccountsApp makes the sign-ins of one application accounts the user can
// keep several of, the way Claude's are: each account runs with a home
// folder of its own in the environment, so its sign-in, keyring and data
// stay apart; a few paths are shared with the application's own default
// instance, the real home folder, which is left as it is.
//
// The plugin only describes the application. Cage creates the folders,
// starts and stops the instances and links the shared paths; the plugin's
// accounts role tools (see package accounts) only read who is signed in and
// what quota is left.
type AccountsApp struct {
	// App identifies the application's accounts: lowercase letters, digits
	// and hyphens, unique among installed plugins.
	App   string `json:"app"`
	Title string `json:"title"`
	// Command is the terminal command that picks an account, as in
	// "<command> <account>"; App when empty. An account of Claude's with
	// the same name comes first.
	Command string `json:"command,omitempty"`
	// DesktopApp is the desktop application each account opens: the id of
	// one of this plugin's desktopApps, or "<plugin>/<id>" for one another
	// plugin brings.
	DesktopApp string `json:"desktopApp,omitempty"`
	// CLI is the application's terminal program, if it has one.
	CLI *AccountCLI `json:"cli,omitempty"`
	// Login is how a new account signs in.
	Login AccountLogin `json:"login"`
	// Home lists what an account's home folder shares with the real one.
	Home *AccountHome `json:"home,omitempty"`
	// Launch adds to how an account's instance or terminal program starts.
	Launch *AccountLaunch `json:"launch,omitempty"`
	// Quota names the kinds of quota reading the adapter reports. Omitted
	// for an application without quotas.
	Quota *AccountQuota `json:"quota,omitempty"`
	// Extensions are the optional features of the adapter, of
	// accounts.ExtensionTools.
	Extensions []string `json:"extensions,omitempty"`
	// SearchClient registers the project search tools in the application
	// and routes its own searches to them. Required.
	SearchClient *SearchClient `json:"searchClient"`
}

// AccountCLI is a terminal program: a name found on the PATH, or an
// absolute path under /usr or /opt, and its arguments.
type AccountCLI struct {
	Command []string `json:"command"`
	// Resume are the arguments that make the program continue the most
	// recent conversation of the folder it starts in, such as
	// ["resume", "--last"]. With them a new terminal can be asked to
	// continue instead of starting afresh. Optional.
	Resume []string `json:"resume,omitempty"`
}

// check validates the program and its resume arguments.
func (c AccountCLI) check(where string) error {
	if err := checkProgram(c.Command, where+".command"); err != nil {
		return err
	}
	if len(c.Resume) > 8 {
		return fmt.Errorf("%s.resume: at most eight arguments", where)
	}
	for _, argument := range c.Resume {
		if argument == "" || !validArgument(argument) || strings.Contains(argument, "${") {
			return fmt.Errorf("%s.resume: argument is not valid", where)
		}
	}
	return nil
}

// Ways an account signs in.
const (
	// LoginDesktop opens the account's own instance of the desktop
	// application, where the user signs in.
	LoginDesktop = "desktop"
	// LoginCLI runs a command in a terminal with the account's home.
	LoginCLI = "cli"
)

// AccountLogin is how a new account signs in.
type AccountLogin struct {
	Kind string `json:"kind"`
	// Command is the sign-in command for LoginCLI, a terminal program as
	// AccountCLI's.
	Command []string `json:"command,omitempty"`
}

// AccountHome lists the paths an account's home shares with the real home.
// Everything else in it is the account's own.
type AccountHome struct {
	// Shared paths are linked to the real home's, so every account and the
	// default instance see one copy: instructions, extensions, settings
	// that are not a sign-in.
	Shared []SharedPath `json:"shared,omitempty"`
	// Passthrough paths are linked too, but are the user's rather than the
	// application's; DefaultPassthrough always are.
	Passthrough []string `json:"passthrough,omitempty"`
}

// SharedPath is a file or a folder of the real home.
type SharedPath struct {
	Path string `json:"path"`
	// Kind is "file" or "dir".
	Kind string `json:"kind"`
}

// AccountLaunch adds arguments and environment variables to an account's
// instance and terminal program. Values may use ${ACCOUNT_HOME}.
type AccountLaunch struct {
	Args []string          `json:"args,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

// AccountQuota names the kinds of quota reading, of accounts.KindWindow
// and accounts.KindModel.
type AccountQuota struct {
	Kinds []string `json:"kinds"`
}

// SearchClient says where the application keeps its MCP servers and its
// global instructions, so that Cage registers the search tools for it, in
// every account's home and the real one, and asks it to use them. It is a
// declaration, not code: the files are written by Cage's own program.
type SearchClient struct {
	MCPConfig ClientConfig `json:"mcpConfig"`
	Route     ClientRoute  `json:"route"`
}

// ClientConfig is a configuration file and where in it the MCP servers
// are: Key, the path to the servers object of a JSON file, or Table, the
// servers table of a TOML file.
type ClientConfig struct {
	// ProxyScope adds forwarded servers under stable per-project names
	// (global), in a JSON projects map (project), or not at all (off).
	ProxyScope string `json:"proxyScope,omitempty"`
	// Format is "json" or "toml".
	Format string `json:"format"`
	File   string `json:"file"`
	// FallbackFiles are where other versions of the application keep the
	// same file, newest first. In each home Cage writes the first of File
	// and these whose folder exists, and File when none does, so a version
	// that has not moved its configuration yet still gets the servers.
	FallbackFiles []string `json:"fallbackFiles,omitempty"`
	Key           []string `json:"key,omitempty"`
	Table         string   `json:"table,omitempty"`
}

// fallbackFilesSince is the first application version that reads
// searchClient.mcpConfig.fallbackFiles; older ones reject the field.
var fallbackFilesSince = [3]int{0, 2, 9}

// ClientRoute steers the application's own searches to the search tools:
// a block Cage keeps in its global instructions file and, when its
// configuration can turn its own search tools off, that setting.
type ClientRoute struct {
	Instructions string        `json:"instructions"`
	DisableTools *ClientSwitch `json:"disableTools,omitempty"`
}

// ClientSwitch is one value of a configuration file: Key is its path in a
// JSON file, or the table then the key in a TOML file.
type ClientSwitch struct {
	Format string          `json:"format"`
	File   string          `json:"file"`
	Key    []string        `json:"key"`
	Value  json.RawMessage `json:"value"`
}

// SearchClientSpec is a declared client as the environment's
// configuration program receives it.
type SearchClientSpec struct {
	App       string       `json:"app"`
	MCPConfig ClientConfig `json:"mcpConfig"`
	Route     ClientRoute  `json:"route"`
	// Always gives every home the server, as for an accounts plugin's
	// application. Otherwise a home is given it when DesktopRecord, the
	// installation record of the declared desktop application in the
	// environment, says that is installed, or when the home already has
	// the application's configuration folder.
	Always        bool   `json:"always,omitempty"`
	DesktopRecord string `json:"desktopRecord,omitempty"`
}

// accountsSince is the first application version that keeps accounts for
// plugin applications; older ones reject the field as unknown.
var accountsSince = [3]int{0, 2, 2}

// rolesSince is the first application version that reads roles.
var rolesSince = [3]int{0, 2, 2}

// AccountHomeVariable is the only variable launch values may use.
const AccountHomeVariable = "${ACCOUNT_HOME}"

// DefaultPassthrough are linked into every account's home.
var DefaultPassthrough = []string{"~/.gitconfig", "~/.config/git", "~/.ssh"}

// protectedHomePaths are Cage's own and Claude's, and the keyring: an
// account's home never shares them, nor a folder holding them.
var protectedHomePaths = []string{
	".local/share/workbench", ".local/share/cage", ".local/share/desktop-profiles", ".local/share/desktop-apps",
	".local/share/keyrings", ".local/share/mcp-relay", ".local/share/plugins",
	".local/share/plugin-drafts", ".config/mcp-relay", ".config/Claude",
	".claude", ".claude.json",
}

var (
	cliProgram = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	configKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	appRef     = regexp.MustCompile(`^(?:([a-z0-9]+(?:-[a-z0-9]+)*)/)?([a-z0-9]+(?:-[a-z0-9]+)*)$`)
)

// validHomePath reports whether name is a path inside the home folder,
// written ~/..., that is not Cage's.
func validHomePath(name string) bool {
	rel, ok := strings.CutPrefix(name, "~/")
	if !ok || !validRelative(rel) || rel == "." {
		return false
	}
	for _, protected := range protectedHomePaths {
		if pathsOverlap(rel, protected) {
			return false
		}
	}
	return true
}

// pathsOverlap reports whether one path is the other or inside it.
func pathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// ValidAgentCommand validates user overrides just like declarations.
func ValidAgentCommand(args []string) bool { return checkProgram(args, "command") == nil }

// checkProgram validates a terminal program and its arguments.
func checkProgram(command []string, where string) error {
	switch {
	case len(command) == 0 || len(command) > 16:
		return fmt.Errorf("%s is missing or too long", where)
	case strings.HasPrefix(command[0], "/"):
		if !strings.HasPrefix(command[0], "/usr/") && !strings.HasPrefix(command[0], "/opt/") || path.Clean(command[0]) != command[0] || !validArgument(command[0]) {
			return fmt.Errorf("%s must start with a program name or an absolute path under /usr or /opt", where)
		}
	case !cliProgram.MatchString(command[0]):
		return fmt.Errorf("%s must start with a program name or an absolute path under /usr or /opt", where)
	}
	for _, argument := range command[1:] {
		if !validArgument(argument) || strings.Contains(argument, "${") {
			return fmt.Errorf("%s: argument is not valid", where)
		}
	}
	return nil
}

// validLaunchValue allows ${ACCOUNT_HOME} and no other variable.
func validLaunchValue(value string) bool {
	return validArgument(value) && !strings.Contains(strings.ReplaceAll(value, AccountHomeVariable, ""), "${")
}

func (c ClientConfig) check(where string) error {
	switch c.ProxyScope {
	case "", "global", "off":
	case "project":
		if c.Format != "json" {
			return fmt.Errorf("%s.proxyScope: project needs a JSON configuration", where)
		}
	default:
		return fmt.Errorf("%s.proxyScope must be global, project or off", where)
	}
	switch {
	case !validHomePath(c.File):
		return fmt.Errorf("%s.file must be a path in the home folder, written ~/...", where)
	case len(c.FallbackFiles) > 3:
		return fmt.Errorf("%s.fallbackFiles: at most three", where)
	}
	for i, file := range c.FallbackFiles {
		if !validHomePath(file) || file == c.File || slices.Contains(c.FallbackFiles[:i], file) {
			return fmt.Errorf("%s.fallbackFiles: %q must be another path in the home folder, written ~/...", where, file)
		}
	}
	switch {
	case c.Format == "json":
		if c.Table != "" || len(c.Key) == 0 || len(c.Key) > 4 {
			return fmt.Errorf("%s: a json file names the servers object by key, one to four names", where)
		}
		for _, key := range c.Key {
			if !configKey.MatchString(key) {
				return fmt.Errorf("%s: key %q is not valid", where, key)
			}
		}
	case c.Format == "toml":
		if len(c.Key) > 0 || !portField.MatchString(c.Table) {
			return fmt.Errorf("%s: a toml file names the servers table, such as mcp_servers", where)
		}
	default:
		return fmt.Errorf("%s.format must be json or toml", where)
	}
	return nil
}

func (s ClientSwitch) check(where string) error {
	if !validHomePath(s.File) {
		return fmt.Errorf("%s.file must be a path in the home folder, written ~/...", where)
	}
	if s.Format != "json" && s.Format != "toml" {
		return fmt.Errorf("%s.format must be json or toml", where)
	}
	if len(s.Key) == 0 || len(s.Key) > 4 || s.Format == "toml" && len(s.Key) < 2 {
		return fmt.Errorf("%s.key must name the value: one to four names, the table then the key for toml", where)
	}
	for _, key := range s.Key {
		if !configKey.MatchString(key) {
			return fmt.Errorf("%s: key %q is not valid", where, key)
		}
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(s.Value))
	decoder.UseNumber()
	if len(s.Value) == 0 || len(s.Value) > 200 || decoder.Decode(&value) != nil {
		return fmt.Errorf("%s.value must be true, false, a number or a short string", where)
	}
	switch value.(type) {
	case bool, json.Number, string:
	default:
		return fmt.Errorf("%s.value must be true, false, a number or a short string", where)
	}
	return nil
}

func (a AccountsApp) check(desktopApps []string) error {
	where := "accounts " + a.App
	switch {
	case !validID(a.App):
		return fmt.Errorf("accounts: app %q is not valid", a.App)
	case strings.TrimSpace(a.Title) == "" || len(a.Title) > 80:
		return fmt.Errorf("%s: title is missing or too long", where)
	case a.Command != "" && (!pluginName.MatchString(a.Command) || len(a.Command) > 40 || !cagecmd.ValidAccountName(a.Command)):
		return fmt.Errorf("%s: command %q must be lowercase letters, digits and hyphens, and not a command the application has", where, a.Command)
	case a.Command == "" && !cagecmd.ValidAccountName(a.App):
		return fmt.Errorf("%s: app %q is a command the application has; give another command", where, a.App)
	case a.DesktopApp == "" && a.CLI == nil:
		return fmt.Errorf("%s: name a desktopApp, a cli, or both", where)
	case a.SearchClient == nil:
		return fmt.Errorf("%s: searchClient is required, so that the application uses the project search tools", where)
	}
	if a.DesktopApp != "" {
		match := appRef.FindStringSubmatch(a.DesktopApp)
		switch {
		case match == nil || len(a.DesktopApp) > 81:
			return fmt.Errorf("%s: desktopApp must be one of this plugin's desktopApps, or <plugin>/<id>", where)
		case match[1] == "" && !slices.Contains(desktopApps, match[2]):
			return fmt.Errorf("%s: desktopApp %q is not one of this plugin's desktopApps", where, a.DesktopApp)
		}
	}
	if a.CLI != nil {
		if err := a.CLI.check(where + ": cli"); err != nil {
			return err
		}
	}
	switch a.Login.Kind {
	case LoginDesktop:
		if a.DesktopApp == "" || len(a.Login.Command) > 0 {
			return fmt.Errorf("%s: a desktop sign-in needs a desktopApp and no command", where)
		}
	case LoginCLI:
		if err := checkProgram(a.Login.Command, where+": login.command"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s: login.kind must be desktop or cli", where)
	}
	if err := a.checkHome(where); err != nil {
		return err
	}
	if a.Launch != nil {
		if len(a.Launch.Args) > 16 || len(a.Launch.Env) > 16 {
			return fmt.Errorf("%s: at most sixteen launch args and sixteen env", where)
		}
		for _, argument := range a.Launch.Args {
			if !validLaunchValue(argument) {
				return fmt.Errorf("%s: launch argument is not valid; the only variable is %s", where, AccountHomeVariable)
			}
		}
		for name, value := range a.Launch.Env {
			if !settingEnv.MatchString(name) || slices.Contains(reservedEnv, name) || strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "CAGE_") {
				return fmt.Errorf("%s: launch env %q must be uppercase letters, digits and underscores, and not one the application sets", where, name)
			}
			if !validLaunchValue(value) {
				return fmt.Errorf("%s: launch env %s is not valid; the only variable is %s", where, name, AccountHomeVariable)
			}
		}
	}
	if a.Quota != nil {
		if len(a.Quota.Kinds) == 0 || len(a.Quota.Kinds) > 2 {
			return fmt.Errorf("%s: quota.kinds lists window, model or both", where)
		}
		for i, kind := range a.Quota.Kinds {
			if kind != accounts.KindWindow && kind != accounts.KindModel || slices.Contains(a.Quota.Kinds[:i], kind) {
				return fmt.Errorf("%s: quota kind %q is unknown or repeated", where, kind)
			}
		}
	}
	for i, extension := range a.Extensions {
		if _, known := accounts.ExtensionTools[extension]; !known || slices.Contains(a.Extensions[:i], extension) {
			return fmt.Errorf("%s: extension %q is unknown or repeated", where, extension)
		}
	}
	if err := a.SearchClient.MCPConfig.check(where + ": searchClient.mcpConfig"); err != nil {
		return err
	}
	if !validHomePath(a.SearchClient.Route.Instructions) {
		return fmt.Errorf("%s: searchClient.route.instructions must be the application's global instructions file, written ~/...", where)
	}
	if a.SearchClient.Route.DisableTools != nil {
		if err := a.SearchClient.Route.DisableTools.check(where + ": searchClient.route.disableTools"); err != nil {
			return err
		}
	}
	return nil
}

func (a AccountsApp) checkHome(where string) error {
	linked := slices.Clone(DefaultPassthrough)
	if a.Home == nil {
		return nil
	}
	if len(a.Home.Shared) > 32 || len(a.Home.Passthrough) > 32 {
		return fmt.Errorf("%s: at most thirty-two shared and thirty-two passthrough paths", where)
	}
	add := func(name, field string) error {
		if !validHomePath(name) {
			return fmt.Errorf("%s: home.%s %q must be a path in the home folder, written ~/..., and not one the application keeps", where, field, name)
		}
		for _, other := range linked {
			if pathsOverlap(name, other) {
				if name == other && field == "passthrough" && slices.Contains(DefaultPassthrough, name) {
					return nil
				}
				return fmt.Errorf("%s: home.%s %q overlaps %q", where, field, name, other)
			}
		}
		linked = append(linked, name)
		return nil
	}
	for _, shared := range a.Home.Shared {
		if shared.Kind != "file" && shared.Kind != "dir" {
			return fmt.Errorf("%s: home.shared %q: kind must be file or dir", where, shared.Path)
		}
		if err := add(shared.Path, "shared"); err != nil {
			return err
		}
	}
	for _, name := range a.Home.Passthrough {
		if err := add(name, "passthrough"); err != nil {
			return err
		}
	}
	return nil
}

// checkAccounts validates the applications whose accounts the plugin
// describes: a plugin of the environment with the accounts role and one
// program of its own that implements the role's tools.
func (m *Manifest) checkAccounts() error {
	apps := m.Contributes.Accounts
	role := m.HasRole(accounts.Role)
	switch {
	case len(apps) == 0 && !role:
		return nil
	case len(apps) == 0:
		return fmt.Errorf("the accounts role needs contributes.accounts")
	case !role:
		return fmt.Errorf("contributes.accounts needs roles [\"accounts\"]")
	case m.Kind != KindGuest:
		return fmt.Errorf("contributes.accounts is for plugins that run in the environment")
	case len(apps) > 4:
		return fmt.Errorf("at most four accounts")
	case len(m.Contributes.MCPServers) != 1 || m.Contributes.MCPServers[0].Proxy != nil:
		return fmt.Errorf("contributes.accounts needs one mcpServers program that implements the accounts tools")
	}
	if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], accountsSince[:]) < 0 {
		return fmt.Errorf("contributes.accounts needs engines.cage of at least %d.%d.%d", accountsSince[0], accountsSince[1], accountsSince[2])
	}
	for _, app := range apps {
		if app.SearchClient != nil && len(app.SearchClient.MCPConfig.FallbackFiles) > 0 {
			if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], fallbackFilesSince[:]) < 0 {
				return fmt.Errorf("searchClient.mcpConfig.fallbackFiles needs engines.cage of at least %d.%d.%d", fallbackFilesSince[0], fallbackFilesSince[1], fallbackFilesSince[2])
			}
		}
	}
	for _, app := range apps {
		if app.CLI != nil && len(app.CLI.Resume) > 0 {
			if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], agentTraitsSince[:]) < 0 {
				return fmt.Errorf("cli.resume needs engines.cage of at least %d.%d.%d", agentTraitsSince[0], agentTraitsSince[1], agentTraitsSince[2])
			}
		}
	}
	var desktopApps []string
	for _, app := range m.Contributes.DesktopApps {
		desktopApps = append(desktopApps, app.ID)
	}
	var ids, commands []string
	for _, app := range apps {
		if err := app.check(desktopApps); err != nil {
			return err
		}
		if slices.Contains(ids, app.App) || slices.Contains(commands, app.CommandName()) {
			return fmt.Errorf("accounts %s: app or command is repeated", app.App)
		}
		ids, commands = append(ids, app.App), append(commands, app.CommandName())
	}
	if declared := m.Contributes.MCPServers[0].Tools; declared != nil {
		need := slices.Clone(accounts.RequiredTools)
		for _, app := range apps {
			for _, extension := range app.Extensions {
				need = append(need, accounts.ExtensionTools[extension]...)
			}
		}
		for _, tool := range need {
			if !slices.ContainsFunc(*declared, func(d DeclaredTool) bool { return d.Name == tool }) {
				return fmt.Errorf("mcpServers %s: the accounts role needs the tool %s, which tools does not declare", m.Contributes.MCPServers[0].ID, tool)
			}
		}
	}
	return nil
}

// CommandName is the terminal command of the application's accounts.
func (a AccountsApp) CommandName() string {
	if a.Command != "" {
		return a.Command
	}
	return a.App
}

// DesktopAppRef splits DesktopApp into the plugin bringing the desktop
// application, plugin itself when the reference is local, and its id.
func (a AccountsApp) DesktopAppRef(plugin string) (string, string) {
	owner, id, found := strings.Cut(a.DesktopApp, "/")
	if !found {
		return plugin, a.DesktopApp
	}
	return owner, id
}

// Accounts are the applications whose accounts the plugin describes.
func (m Manifest) Accounts() []AccountsApp {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.Accounts
}
