package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/hostproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// hostPluginView is one plugin as the plugin page shows it.
type hostPluginView struct {
	Name        string                              `json:"name"`
	DisplayName string                              `json:"display_name,omitempty"`
	Version     string                              `json:"version,omitempty"`
	Description string                              `json:"description,omitempty"`
	I18n        map[string]hostbridge.LocalizedText `json:"i18n,omitempty"`
	Permissions []string                            `json:"permissions"`
	// Categories are the plugin's market sections this application knows.
	Categories []string `json:"categories,omitempty"`
	// Kind is host or guest: where the plugin's programs run.
	Kind          string               `json:"kind,omitempty"`
	Contributes   *hostContributesView `json:"contributes,omitempty"`
	BuiltIn       bool                 `json:"built_in,omitempty"`
	Default       bool                 `json:"default,omitempty"`
	DefaultUpdate string               `json:"default_update,omitempty"`
	// Icon says the plugin has a picture, served by the icon route.
	Icon      bool `json:"icon,omitempty"`
	Supported bool `json:"supported"`
	// Always says calls to the plugin's tools are allowed without asking.
	// AlwaysProjects, for the built-in plugin, are the folders in which
	// commands are.
	Always         bool     `json:"always"`
	AlwaysProjects []string `json:"always_projects,omitempty"`
	// Enabled is false for a plugin the user turned off.
	Enabled bool                    `json:"enabled"`
	Loaded  bool                    `json:"loaded"`
	Tools   []hostbridge.ToolInfo   `json:"tools,omitempty"`
	Prompts []hostbridge.PromptInfo `json:"prompts,omitempty"`
	// Problem is why the plugin's folder cannot be used.
	Problem string `json:"problem,omitempty"`
	// MissingProgram names the host program (such as uv, uvx, npx, node or
	// python3) that was not found on PATH when starting the plugin.
	MissingProgram string `json:"missing_program,omitempty"`
	// Settings are what the user enters for the plugin; NeedsSettings says
	// a required one has no value, so the plugin is not started.
	Settings      []hostSettingView `json:"settings,omitempty"`
	NeedsSettings bool              `json:"needs_settings,omitempty"`
	// Proxy is set for a plugin that forwards a service already running on
	// this computer.
	Proxy *hostProxyView `json:"proxy,omitempty"`
	// ExtraHosts counts the hosts beyond its declaration the user approved
	// for the plugin's credentials.
	ExtraHosts int `json:"extra_hosts,omitempty"`
	// Failed says the plugin failed to load for a reason of its own; a new
	// version replaces it without asking twice.
	Failed bool `json:"failed,omitempty"`
	// DevMode is set for a plugin the user installed from a draft to run
	// inside the environment.
	DevMode *hostPluginDevView `json:"dev_mode,omitempty"`
}

// hostPluginDevView is a plugin's development mode.
type hostPluginDevView struct {
	On          bool   `json:"on"`
	LastReload  string `json:"last_reload,omitempty"`
	LastVersion string `json:"last_version,omitempty"`
}

// hostContributesView is what a plugin adds, as far as the page shows it.
type hostContributesView struct {
	Views       []hostViewView      `json:"views"`
	URIHandlers []hostSchemeView    `json:"uri_handlers"`
	MCPServers  []hostServerView    `json:"mcp_servers"`
	DesktopApps []hostAppView       `json:"desktop_apps"`
	CLIApps     []hostbridge.CLIApp `json:"cli_apps,omitempty"`
}

// hostAppView is a desktop application the plugin installs in the
// environment.
type hostAppView struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Icon    bool     `json:"icon"`
	Source  string   `json:"source"`
	Schemes []string `json:"schemes"`
}

type hostViewView struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Icon         bool     `json:"icon"`
	OpenURLs     []string `json:"open_urls"`
	Presentation string   `json:"presentation,omitempty"`
	Width        int      `json:"width,omitempty"`
	Height       int      `json:"height,omitempty"`
	// URL is where the page is loaded from. Empty when the plugin cannot be
	// used as it is.
	URL string `json:"url,omitempty"`
}

type hostSchemeView struct {
	Scheme string `json:"scheme"`
}

type hostServerView struct {
	ID string `json:"id"`
	// Declared says the server declares its tools; DeclaredTools names them.
	Declared      bool     `json:"declared"`
	DeclaredTools []string `json:"declared_tools,omitempty"`
	// Proxy names the service on this computer a forwarding plugin
	// connects to, for review.
	Proxy *hostServerProxyView `json:"proxy,omitempty"`
}

type hostServerProxyView struct {
	Host      string `json:"host"`
	Path      string `json:"path"`
	Port      int    `json:"port,omitempty"`
	PortFile  string `json:"port_file,omitempty"`
	PortField string `json:"port_field,omitempty"`
}

func hostContributes(c *hostbridge.Contributes) *hostContributesView {
	if c == nil {
		return nil
	}
	view := &hostContributesView{CLIApps: c.CLIApps, Views: []hostViewView{}, URIHandlers: []hostSchemeView{}, MCPServers: []hostServerView{}, DesktopApps: []hostAppView{}}
	for _, page := range c.Views {
		urls := page.OpenURLs
		if urls == nil {
			urls = []string{}
		}
		view.Views = append(view.Views, hostViewView{
			ID:           page.ID,
			Title:        page.Title,
			Icon:         page.Icon != "",
			OpenURLs:     urls,
			Presentation: page.Presentation,
			Width:        page.Width,
			Height:       page.Height,
		})
	}
	for _, handler := range c.URIHandlers {
		view.URIHandlers = append(view.URIHandlers, hostSchemeView{Scheme: handler.Scheme})
	}
	for _, server := range c.MCPServers {
		row := hostServerView{ID: server.ID, Declared: server.Tools != nil}
		if server.Tools != nil {
			for _, tool := range *server.Tools {
				row.DeclaredTools = append(row.DeclaredTools, tool.Name)
			}
		}
		if target := server.Proxy; target != nil {
			row.Proxy = &hostServerProxyView{Host: target.Host, Path: target.Path, Port: target.Port}
			if row.Proxy.Path == "" {
				row.Proxy.Path = "/"
			}
			if target.PortFile != nil {
				row.Proxy.PortFile, row.Proxy.PortField = target.PortFile.Path, target.PortFile.Field
			}
		}
		view.MCPServers = append(view.MCPServers, row)
	}
	for _, app := range c.DesktopApps {
		schemes := app.Schemes
		if schemes == nil {
			schemes = []string{}
		}
		view.DesktopApps = append(view.DesktopApps, hostAppView{ID: app.ID, Title: app.Title, Icon: app.Icon != "", Source: app.Source.Type, Schemes: schemes})
	}
	return view
}

// hostPluginUnavailable says, for the user, why a plugin is not started.
func hostPluginUnavailable(reason string) string {
	switch reason {
	case hostbridge.NeedsNewerApplication:
		return "需要更新 Cage 才能使用这个插件"
	case hostbridge.GuestNotSupported:
		return "这类插件暂不支持，需要更新 Cage"
	case hostbridge.TooManyServers:
		return "暂只支持一个 MCP 服务"
	}
	return ""
}

type hostToolsView struct {
	// Available is false where the tools cannot run at all.
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	Headless  bool   `json:"headless,omitempty"`
	Platform  string `json:"platform,omitempty"`
	// Directory is where the user puts plugin folders.
	Directory    string                 `json:"directory"`
	Folders      []string               `json:"folders"`
	Plugins      []hostPluginView       `json:"plugins"`
	ClientBridge []hostClientBridgeView `json:"client_bridge,omitempty"`
	Problems     []string               `json:"problems,omitempty"`
	// Catalog is always empty; kept for windows that still read it.
	Catalog []hostCatalogView `json:"catalog"`
	// DismissedDefaults lists bundled default plugins the user uninstalled and
	// can restore with one click.
	DismissedDefaults []hostDefaultPluginView `json:"dismissed_defaults,omitempty"`
	// Approval is how unanswered questions are handled.
	Approval hostApprovalView `json:"approval"`
	// Channel is the state of the way from the environment to these tools.
	Channel *hostChannelView `json:"channel,omitempty"`
	// Capabilities is the table commands and plugins are judged by.
	Capabilities hostCapabilityView `json:"capabilities"`
	// Egress is the protection keeping commands off the network.
	Egress hostEgressView `json:"egress"`
	// Search is the search role: which provider answers it, and whether it
	// is available.
	Search hostSearchView `json:"search"`
}

type hostApprovalView struct {
	Timeout        string `json:"timeout"`
	WaitSeconds    int    `json:"wait_seconds"`
	MinWaitSeconds int    `json:"min_wait_seconds"`
	MaxWaitSeconds int    `json:"max_wait_seconds"`
}

type hostCatalogView struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions"`
	Supported   bool     `json:"supported"`
	Installed   bool     `json:"installed"`
}

func (s *Server) hostPluginDir() string { return filepath.Join(s.profile, "plugins") }

func (s *Server) hostToolsView() hostToolsView {
	s.mu.Lock()
	enabled, tools, off := s.preferences.HostTools, s.hostTools, hostPluginsOff(s.preferences)
	approvalMode, approvalWait := hostApprovalPolicy(s.preferences)
	var pluginProblems, missingPrograms map[string]string
	var pluginFailed map[string]bool
	var problems []string
	var proxies []*hostbridge.Proxy
	if tools != nil {
		proxies = tools.proxies
		// Replaced, not changed, when a plugin restarts for a new project.
		pluginProblems, missingPrograms, problems = tools.pluginProblems, tools.missingPrograms, tools.problems
		pluginFailed = tools.pluginFailed
	}
	s.mu.Unlock()
	capabilityTable := s.hostCapabilityStore().read()
	view := hostToolsView{
		Approval: hostApprovalView{Timeout: approvalMode, WaitSeconds: int(approvalWait / time.Second),
			MinWaitSeconds: int(minHostApprovalWait / time.Second), MaxWaitSeconds: int(maxHostApprovalWait / time.Second)},
		Channel:      s.hostChannelView(tools),
		Capabilities: capabilityTable.view(),
		Egress:       s.hostEgressView(),
		Available:    !s.clientOnly,
		Enabled:      enabled,
		Running:      tools != nil && tools.serving,
		Headless:     s.hostIsHeadless(),
		Platform:     runtime.GOOS,
		Directory:    s.hostPluginDir(),
		Folders:      s.hostToolDirs(),
		ClientBridge: s.clientBridge.views(),
	}
	if view.Folders == nil {
		view.Folders = []string{}
	}
	loaded := map[string][]hostbridge.ToolInfo{}
	loadedPrompts := map[string][]hostbridge.PromptInfo{}
	s.pluginSettingsMu.Lock()
	settings := s.readPluginSettings()
	s.pluginSettingsMu.Unlock()
	if tools != nil {
		view.Problems = problems
		for _, plugin := range tools.plugins {
			// One waiting for a project folder is kept, not running.
			if plugin.Running() {
				loaded[plugin.Manifest.Name] = plugin.ToolList()
				loadedPrompts[plugin.Manifest.Name] = plugin.PromptList()
			}
		}
	}
	// Commands are judged by the capability table; the grants for one
	// project that earlier versions kept no longer apply and are not shown.
	view.Plugins = []hostPluginView{{Name: hostCommandsPlugin, BuiltIn: true, Supported: true, Enabled: !slices.Contains(off, hostCommandsPlugin),
		AlwaysProjects: []string{},
		Loaded:         tools != nil && tools.serving && !slices.Contains(off, hostCommandsPlugin), Permissions: []string{"commands"},
		Tools:   []hostbridge.ToolInfo{{Name: "run_command"}, {Name: "command_job"}},
		Prompts: (hostbridge.Command{}).PromptList()}}
	view.Plugins = append(view.Plugins, s.hostSearchPluginView(tools, off))
	view.Search = s.hostSearchView(tools)
	entries, _ := os.ReadDir(view.Directory)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	pluginOriginsMu.Lock()
	origins := s.readPluginOrigins()
	pluginOriginsMu.Unlock()
	var installedNames []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(view.Directory, entry.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			view.Plugins = append(view.Plugins, hostPluginView{Name: entry.Name(), Permissions: []string{}, Problem: err.Error(), Failed: true})
			continue
		}
		unavailable := manifest.Unavailable(version.Version, true)
		_, isDefault := hostbridge.DefaultPluginByName(manifest.Name)
		plugin := hostPluginView{Name: manifest.Name, DisplayName: manifest.DisplayName, Version: manifest.Version, Description: manifest.Description,
			I18n:        hostbridge.LoadI18n(filepath.Join(view.Directory, entry.Name())),
			Categories:  hostbridge.ShownCategories(manifest.Categories),
			Permissions: manifest.Permissions, Kind: manifest.Kind, Contributes: hostContributes(manifest.Contributes),
			Default: isDefault, DefaultUpdate: s.defaultPluginUpdateVersion(manifest.Name, manifest.Version),
			Supported: manifest.Supported() && unavailable == "", Icon: manifest.Icon != "", Enabled: !slices.Contains(off, entry.Name())}
		if manifest.Name == entry.Name() {
			installedNames = append(installedNames, manifest.Name)
			plugin.Settings = pluginSettingsView(manifest, settings[manifest.Name])
			plugin.NeedsSettings = len(pluginMissingSettings(manifest, settings[manifest.Name])) > 0
			if manifest.PlatformOf() != nil {
				plugin.ExtraHosts = s.extraHostCount(manifest.Name)
			}
		}
		// A page of a plugin on this computer has nothing to call while the
		// tools are turned off; one inside the environment still does.
		if plugin.Supported && plugin.Enabled && manifest.Name == entry.Name() && plugin.Contributes != nil &&
			(enabled || manifest.Kind == hostbridge.KindGuest) {
			for index := range plugin.Contributes.Views {
				plugin.Contributes.Views[index].URL = s.hostViewURL(manifest.Name, plugin.Contributes.Views[index].ID)
			}
		}
		// A plugin inside the environment that declares nothing is never
		// asked about.
		plugin.Always = manifest.Kind == hostbridge.KindGuest && len(manifest.Permissions) == 0 ||
			s.hostGrantStore().allowed(hostGrantPlugin+manifest.Name, manifest.Permissions)
		if manifest.Name != entry.Name() {
			plugin.Problem = "文件夹名称须与插件名称 " + manifest.Name + " 一致"
			plugin.Name = entry.Name()
		} else if unavailable != "" {
			plugin.Problem = hostPluginUnavailable(unavailable)
		} else if list, ok := loaded[manifest.Name]; ok {
			plugin.Loaded, plugin.Tools, plugin.Prompts = true, list, loadedPrompts[manifest.Name]
		} else if msg := pluginProblems[manifest.Name]; msg != "" {
			plugin.Problem = msg
			plugin.MissingProgram = missingPrograms[manifest.Name]
			plugin.Failed = pluginFailed[manifest.Name]
		}
		if origin, found := origins[manifest.Name]; devModeAvailable(origin, found) && manifest.Kind == hostbridge.KindGuest {
			plugin.DevMode = &hostPluginDevView{On: origin.Dev, LastReload: origin.LastReload, LastVersion: origin.LastVersion}
		}
		if manifest.IsProxy() && manifest.Name == entry.Name() && unavailable == "" {
			hostProxyPluginView(&plugin, manifest, proxies, capabilityTable)
			plugin.Always = plugin.Always || s.hostGrantStore().allowed(hostGrantPlugin+manifest.Name, nil)
		}
		view.Plugins = append(view.Plugins, plugin)
	}
	// The market is the one place plugins are offered: a copy shipped with
	// the application would fall behind it and be installed in its place.
	view.Catalog = []hostCatalogView{}
	view.DismissedDefaults = s.dismissedDefaultPluginViews(installedNames)
	return view
}

// removeHostPlugin sets the plugin's folder aside under plugins-removed, so
// nothing the user put there is lost.
func (s *Server) removeHostPlugin(name string) error {
	aside, err := s.setAsideHostPlugin(name)
	if err == nil {
		if manifest, loadErr := hostbridge.LoadManifest(aside); loadErr == nil && manifest.Name == name {
			s.queueCLIUninstall(&manifest)
		}
		// The tools a forwarded plugin last saw go with it.
		_ = os.Remove(s.hostProxyCache(name))
	}
	return err
}

// setAsideHostPlugin moves the plugin's folder away and says where to.
func (s *Server) setAsideHostPlugin(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", errors.New("插件名称无效")
	}
	source := filepath.Join(s.hostPluginDir(), name)
	if info, err := os.Lstat(source); err != nil || !info.IsDir() {
		return "", errors.New("没有找到这个插件")
	}
	aside := filepath.Join(s.profile, "plugins-removed")
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(aside, name+"-"+time.Now().Format("20060102-150405"))
	// Two versions replaced within a second each keep their own folder.
	for n := 2; ; n++ {
		if _, err := os.Lstat(target); os.IsNotExist(err) {
			break
		}
		target = filepath.Join(aside, fmt.Sprintf("%s-%s-%d", name, time.Now().Format("20060102-150405"), n))
	}
	return target, os.Rename(source, target)
}

// setHostPluginOn records whether the plugin is started with the others. It
// takes effect when the tools are next started.
func (s *Server) setHostPluginOn(name string, on bool) error {
	if name != hostCommandsPlugin && name != hostSearchPlugin {
		if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			return errors.New("插件名称无效")
		}
		if info, err := os.Lstat(filepath.Join(s.hostPluginDir(), name)); err != nil || !info.IsDir() {
			return errors.New("没有找到这个插件")
		}
	}
	return s.recordHostPluginOn(name, on)
}

// hostToolProject finds dir among the project folders the commands may run
// in, given as listed in folders or with links resolved, and returns it as
// the commands name it: with links resolved.
func (s *Server) hostToolProject(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	for _, allowed := range s.hostToolDirs() {
		if real, err := filepath.EvalSymlinks(allowed); err == nil && (allowed == dir || real == dir) {
			return real, true
		}
	}
	return "", false
}

// setHostPluginAlways records that the plugin's tools need no asking, or
// takes that back. A grant taken back holds for calls already allowed in
// this start too, so the tools are started again.
func (s *Server) setHostPluginAlways(name, project string, always bool) error {
	grants := s.hostGrantStore()
	if name == hostSearchPlugin {
		return errors.New("内置搜索按能力表里的「读项目文件」授权，请在设置的能力表里修改")
	}
	if name == hostCommandsPlugin {
		if always {
			// Commands are allowed by what they do, in the capability table,
			// for every project; no longer for one project at a time.
			return errors.New("命令按能力授权，请在能力表里把需要的能力设为始终允许")
		}
		var err error
		if project == "" {
			err = grants.revokeProjects()
		} else {
			err = grants.revoke(hostGrantProject + project)
		}
		if err != nil {
			return err
		}
		s.closeHostTools()
		return nil
	}
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return errors.New("插件名称无效")
	}
	if !always {
		if err := grants.revokePlugin(name); err != nil {
			return err
		}
		s.closeHostTools()
		return nil
	}
	manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name))
	if err != nil || manifest.Name != name {
		return errors.New("没有找到这个插件")
	}
	if manifest.IsProxy() {
		return errNotForwardedGrant
	}
	return grants.grant(hostGrantPlugin+name, manifest.Permissions)
}

func (s *Server) recordHostPluginOn(name string, on bool) error {
	s.mu.Lock()
	next := s.preferences
	s.mu.Unlock()
	off := hostPluginsOff(next)
	if on && !slices.Contains(off, name) {
		return nil
	}
	off = slices.DeleteFunc(off, func(other string) bool { return other == name })
	if !on {
		off = append(off, name)
		sort.Strings(off)
	}
	next.HostPluginsOff = strings.Join(off, ",")
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
		return err
	}
	s.mu.Lock()
	s.preferences.HostPluginsOff = next.HostPluginsOff
	s.mu.Unlock()
	return nil
}

func (s *Server) getHostTools(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, s.hostToolsView())
}

// setHostTools turns the tools on or off, installs or removes a plugin, or
// loads the plugin folders again.
// Only this computer's own window may: the tools act on this computer.
func (s *Server) setHostTools(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled        *bool  `json:"enabled"`
		Reload         bool   `json:"reload"`
		Install        string `json:"install"`
		RestoreDefault string `json:"restore_default"`
		Remove         string `json:"remove"`
		// Install names a plugin on the community list; Replace sets an
		// installed version aside first. Source is accepted and ignored.
		Source  string `json:"source"`
		Replace bool   `json:"replace"`
		// Plugin and On turn one plugin on or off; the built-in one is
		// named "commands".
		Plugin string `json:"plugin"`
		On     *bool  `json:"on"`
		// Always, with Plugin, allows that plugin's tools without asking, or
		// takes that back. For "commands" it can only be taken back: for
		// every project, or for the one in Project.
		Always  *bool  `json:"always"`
		Project string `json:"project"`
		// Settings, with Plugin, are values to keep for the plugin, by
		// setting id; null clears one. ConfirmGuestSecrets is the user's
		// agreement that a plugin inside the environment gets its secrets.
		Settings            map[string]*string `json:"settings"`
		ConfirmGuestSecrets bool               `json:"confirm_guest_secrets"`
		// ApprovalTimeout and ApprovalWaitSeconds set what an unanswered
		// approval comes to and how long the user has; see hostApprovalPolicy.
		ApprovalTimeout     *string `json:"approval_timeout"`
		ApprovalWaitSeconds *int    `json:"approval_wait_seconds"`
		// Capability changes the capability table.
		Capability *hostCapabilityChange `json:"capability"`
		// Egress "install" installs the egress protection again for the
		// current whitelist, asking for administrator rights.
		Egress string `json:"egress"`
		// SearchProvider names the plugin that answers project searches;
		// "search" or empty is the built-in one.
		SearchProvider *string `json:"search_provider"`
		// DevMode, with Plugin, turns development mode on or off for a
		// plugin installed from a draft to run inside the environment.
		DevMode *bool `json:"dev_mode"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !s.hasPluginControlView(r) {
		http.Error(w, "请在受信任的 Cage 窗口更改主机工具", http.StatusForbidden)
		return
	}
	if s.clientOnly {
		http.Error(w, "此环境不支持主机工具", http.StatusConflict)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "环境正在执行其他操作，请稍后再试", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	s.mu.Lock()
	previous, ready, closing := s.preferences, s.ready, s.closing
	s.mu.Unlock()
	if closing {
		http.Error(w, "服务正在关闭", http.StatusServiceUnavailable)
		return
	}
	if body.ApprovalTimeout != nil || body.ApprovalWaitSeconds != nil {
		if err := validateHostApprovalSettings(body.ApprovalTimeout, body.ApprovalWaitSeconds); err != nil {
			requestError(w, err)
			return
		}
		next := previous
		if body.ApprovalTimeout != nil {
			next.HostApprovalTimeout = *body.ApprovalTimeout
		}
		if body.ApprovalWaitSeconds != nil {
			next.HostApprovalWaitSeconds = *body.ApprovalWaitSeconds
		}
		if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
			requestError(w, err)
			return
		}
		// Read at each question, so nothing needs to start again.
		s.mu.Lock()
		s.preferences.HostApprovalTimeout, s.preferences.HostApprovalWaitSeconds = next.HostApprovalTimeout, next.HostApprovalWaitSeconds
		previous = s.preferences
		s.mu.Unlock()
	}
	if body.SearchProvider != nil {
		if err := s.setHostSearchProvider(*body.SearchProvider); err != nil {
			requestError(w, err)
			return
		}
		s.closeHostTools()
	}
	if body.Capability != nil {
		if err := s.hostCapabilityStore().apply(*body.Capability); err != nil {
			requestError(w, err)
			return
		}
		// The filters enforce the whitelist, so changing it installs them
		// again; until the user agrees, commands are refused.
		if (body.Capability.Ports != nil || body.Capability.LANHosts != nil) && s.hostEgressGuard().Backend != nil {
			s.installHostEgress()
		}
	}
	switch body.Egress {
	case "":
	case "install":
		s.installHostEgress()
	default:
		http.Error(w, "unknown egress action", http.StatusBadRequest)
		return
	}
	if body.Enabled != nil && *body.Enabled != previous.HostTools {
		next := previous
		next.HostTools = *body.Enabled
		if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
			requestError(w, err)
			return
		}
		s.mu.Lock()
		s.preferences.HostTools = next.HostTools
		s.mu.Unlock()
	}
	if body.Plugin != "" && body.Always != nil {
		if err := s.setHostPluginAlways(body.Plugin, body.Project, *body.Always); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.On != nil {
		if err := s.setHostPluginOn(body.Plugin, *body.On); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.Settings != nil {
		if err := s.savePluginSettings(body.Plugin, body.Settings, body.ConfirmGuestSecrets); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.DevMode != nil {
		if err := s.setPluginDevMode(body.Plugin, *body.DevMode); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Install != "" {
		installed, err := s.installFromMarket(r.Context(), body.Install, body.Replace)
		if err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, errors.New("插件安装失败："+err.Error()))
			return
		}
		// A version that fails to load for a reason of its own puts the
		// previous one back.
		if err := s.reloadAndVerify(body.Install, installed.aside, installed.undo); err != nil {
			requestError(w, errors.New("插件安装失败："+err.Error()))
			return
		}
		s.recordPluginOrigin(body.Install, pluginOriginMarket, installed.kind)
	}
	if body.RestoreDefault != "" {
		if err := s.restoreDefaultPlugin(body.RestoreDefault, body.Replace); err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, errors.New("默认插件安装失败："+err.Error()))
			return
		}
	}
	if body.Remove != "" {
		// Stop the plugin's program before its folder moves.
		s.closeHostTools()
		if err := s.removeHostPlugin(body.Remove); err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, err)
			return
		}
		// A plugin installed again later starts turned on, and asks again.
		_ = s.recordHostPluginOn(body.Remove, true)
		_ = s.hostGrantStore().revokePlugin(body.Remove)
		s.forgetPluginSettings(body.Remove)
		s.forgetPluginCredentials(body.Remove)
		s.forgetPluginOrigin(body.Remove)
		s.markDefaultPluginDismissed(body.Remove, true)
	}
	// New settings reach a program only when it starts again.
	if body.Reload || body.Install != "" || body.RestoreDefault != "" || body.Plugin != "" && (body.On != nil || body.Settings != nil) {
		s.closeHostTools()
	}
	if ready || !s.hostToolsView().Enabled {
		s.ensureHostTools()
	}
	jsonReply(w, s.hostToolsView())
}

// hostMarketCache keeps the community list between requests.
type hostMarketCache struct {
	mu      sync.Mutex
	entries []hostbridge.MarketEntry
	fetched time.Time
	err     error
}

const hostMarketMaxAge = 5 * time.Minute

// hostMarketClient reaches the list the way the user's own browser would.
func hostMarketClient() *http.Client {
	return &http.Client{Transport: hostproxy.NewTransport(), Timeout: 2 * time.Minute}
}

// hostMarketEntries reads the community list, at most once per max age
// unless refresh is set. A failed read keeps the last good list.
func (s *Server) hostMarketEntries(ctx context.Context, refresh bool) ([]hostbridge.MarketEntry, time.Time, error) {
	cache := &s.hostMarket
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !refresh && !cache.fetched.IsZero() && time.Since(cache.fetched) < hostMarketMaxAge {
		return cache.entries, cache.fetched, cache.err
	}
	fetch, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	entries, err := hostbridge.CommunityMarket.Fetch(fetch, hostMarketClient())
	cache.err = err
	if err == nil {
		cache.entries, cache.fetched = entries, time.Now()
	} else if cache.fetched.IsZero() {
		// Do not ask again on every poll while the list cannot be reached.
		return nil, time.Time{}, err
	}
	return cache.entries, cache.fetched, cache.err
}

type hostMarketEntryView struct {
	Name        string                              `json:"name"`
	DisplayName string                              `json:"display_name,omitempty"`
	Version     string                              `json:"version"`
	Description string                              `json:"description,omitempty"`
	Author      *hostbridge.MarketAuthor            `json:"author,omitempty"`
	I18n        map[string]hostbridge.LocalizedText `json:"i18n,omitempty"`
	Permissions []string                            `json:"permissions"`
	Categories  []string                            `json:"categories,omitempty"`
	Kind        string                              `json:"kind,omitempty"`
	Contributes *hostContributesView                `json:"contributes,omitempty"`
	// Problem is why the plugin cannot be used with this application.
	Problem   string `json:"problem,omitempty"`
	Supported bool   `json:"supported"`
	Bytes     int64  `json:"bytes"`
	// InstalledVersion is empty when the plugin is not installed.
	InstalledVersion string `json:"installed_version"`
	Update           bool   `json:"update"`
	// Icon says the list has a picture for the plugin.
	Icon bool `json:"icon,omitempty"`
	// Runtime names the runtime program the plugin uses, if the list says.
	Runtime string `json:"runtime,omitempty"`
	// Platforms lists the host operating systems the plugin supports.
	Platforms []string `json:"platforms,omitempty"`
	// Source is the open-source project the plugin is built on.
	Source *hostbridge.Source `json:"source,omitempty"`
}

const (
	hostPluginIconPath = "/api/host-tools/icon"
	hostPluginIconCSP  = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
)

// hostPluginIcon serves a plugin's picture: of the installed plugin, or with
// market=1 the one the community list names. Pictures come from plugin
// authors, so they are served as pictures only, with nothing able to run.
func (s *Server) hostPluginIcon(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var kind string
	var err error
	if r.URL.Query().Get("market") == "1" {
		entries, _, _ := s.hostMarketEntries(r.Context(), false)
		index := slices.IndexFunc(entries, func(entry hostbridge.MarketEntry) bool { return entry.Name == name })
		if index < 0 {
			http.NotFound(w, r)
			return
		}
		fetch, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		data, kind, err = hostbridge.CommunityMarket.FetchIcon(fetch, hostMarketClient(), entries[index])
	} else {
		data, kind, err = hostbridge.ReadIcon(filepath.Join(s.hostPluginDir(), name))
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", hostPluginIconCSP)
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(data)
}

func (s *Server) getHostMarket(w http.ResponseWriter, r *http.Request) {
	entries, fetched, err := s.hostMarketEntries(r.Context(), r.URL.Query().Get("refresh") == "1")
	view := struct {
		Source  string `json:"source"`
		Fetched string `json:"fetched"`
		Error   string `json:"error,omitempty"`
		// Categories are the market's sections, in the order to show them.
		Categories []string              `json:"categories"`
		Entries    []hostMarketEntryView `json:"entries"`
	}{Source: "https://github.com/HSGhost-stack/cage-plugins", Categories: hostbridge.KnownCategories, Entries: []hostMarketEntryView{}}
	if !fetched.IsZero() {
		view.Fetched = fetched.UTC().Format(time.RFC3339)
	}
	if err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("market error=%v", err))
		view.Error = "暂时无法读取插件市场，请检查主机网络或代理后重试"
	}
	for _, entry := range entries {
		unavailable := hostbridge.Manifest{Kind: entry.Kind, Engines: entry.Engines, Contributes: entry.Contributes}.Unavailable(version.Version, true)
		platforms := entry.AllPlatforms
		if len(platforms) == 0 {
			platforms = []string{"darwin", "windows", "linux"}
		}
		item := hostMarketEntryView{Name: entry.Name, DisplayName: entry.DisplayName, Version: entry.Version, Description: entry.Description, Author: entry.Author, I18n: entry.I18n,
			Permissions: entry.Permissions, Categories: hostbridge.ShownCategories(entry.Categories), Kind: entry.Kind, Contributes: hostContributes(entry.Contributes), Problem: hostPluginUnavailable(unavailable),
			Supported: entry.Supported() && unavailable == "", Bytes: entry.Bytes, Icon: entry.Icon != "",
			Runtime: entry.Runtime, Platforms: platforms, Source: entry.Source}
		if manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), entry.Name)); err == nil {
			item.InstalledVersion = manifest.Version
			item.Update = manifest.Version != entry.Version
		} else if _, statErr := os.Lstat(filepath.Join(s.hostPluginDir(), entry.Name)); statErr == nil {
			// A folder of that name that is not a usable plugin.
			item.InstalledVersion, item.Update = "?", true
		}
		view.Entries = append(view.Entries, item)
	}
	if err == nil && len(entries) > 0 {
		s.refreshGuestMarketCatalogAsync()
	}
	jsonReply(w, view)
}

// installFromMarket installs the named plugin from the community list. With
// replace, a version already installed is set aside first and put back if the
// new one cannot be installed.
func (s *Server) installFromMarket(ctx context.Context, name string, replace bool) (draftInstall, error) {
	var result draftInstall
	entries, _, err := s.hostMarketEntries(ctx, false)
	if err != nil && len(entries) == 0 {
		return result, err
	}
	index := slices.IndexFunc(entries, func(entry hostbridge.MarketEntry) bool { return entry.Name == name })
	if index < 0 {
		return result, errors.New("插件市场里没有这个插件")
	}
	if !entries[index].Supported() {
		return result, errors.New("这个插件不支持此系统")
	}
	if !entries[index].EngineSatisfied(version.Version) {
		return result, errors.New("需要更新 Cage 才能安装这个插件")
	}
	before := s.installedManifest(name)
	aside := ""
	if _, statErr := os.Lstat(filepath.Join(s.hostPluginDir(), name)); statErr == nil {
		// One that failed to load is replaced without asking twice.
		if failed, _ := s.installedPluginFailed(name); !replace && !failed {
			return result, errors.New("这个插件已经安装")
		}
		// Stop the plugin's program before its folder moves.
		s.closeHostTools()
		if aside, err = s.setAsideHostPlugin(name); err != nil {
			return result, err
		}
	}
	err = hostbridge.CommunityMarket.Install(ctx, hostMarketClient(), entries[index], s.hostPluginDir())
	var manifest hostbridge.Manifest
	if err == nil {
		var loadErr error
		manifest, loadErr = hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name))
		// A forwarded service is checked once now, as a draft is.
		if loadErr == nil {
			if checkErr := s.checkProxyInstall(ctx, manifest); checkErr != nil {
				_ = os.RemoveAll(filepath.Join(s.hostPluginDir(), name))
				err = errors.New("转接的服务没有通过检查：" + checkErr.Error())
			}
		}
	}
	if err != nil {
		if aside != "" {
			if restore := os.Rename(aside, filepath.Join(s.hostPluginDir(), name)); restore != nil {
				return result, errors.Join(err, restore)
			}
		}
		return result, err
	}
	// The same rule as for a draft decides what the previous version's
	// grants and settings carry over to, before the new one first runs.
	_, _, undo := s.prepareUpgrade(name, before, manifest)
	return draftInstall{kind: manifest.Kind, aside: aside, undo: undo, reload: true}, nil
}
