package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// Plugins that forward an MCP service already running on this computer
// (hostbridge.Proxy): a manifest only, no program. Cage connects to the
// service once for each shared project and serves its tools at
// hostbridge.ProxyPath/<plugin>/<project key> on the bridge, through the
// same forward as the other tools. In the environment each shared project's
// client is given the plugin under its own name, at Claude Code's local
// scope (projects[<project folder>].mcpServers in .claude.json), which
// overrides a server of the same name in the project's own .mcp.json
// without touching the project's files. A client therefore reaches the
// service of the project it was started in.
//
// Calls are judged as local development services (cmdclass.LocalDevService),
// always allowed unless the user changes that, and their results are
// scrubbed. The port is not added to what commands may reach: Cage itself
// connects, not a command.

// hostProxyCacheDir keeps each forwarded plugin's checked tool lists.
func (s *Server) hostProxyCacheDir() string { return filepath.Join(s.profile, "host-proxy") }

func (s *Server) hostProxyCache(name string) string {
	return filepath.Join(s.hostProxyCacheDir(), name+".json")
}

// loadHostProxies starts the forwarded plugins that are installed, turned
// on and supported. One whose service is not up yet still starts, and is
// checked once the service answers.
func (s *Server) loadHostProxies(ctx context.Context, off []string, approvals *hostApprovals, jobs *hostbridge.Jobs, scrub *hostbridge.Scrubber) ([]*hostbridge.Proxy, []error) {
	entries, err := os.ReadDir(s.hostPluginDir())
	if err != nil {
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var proxies []*hostbridge.Proxy
	var failures []error
	dirs := s.hostToolDirs()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), entry.Name()))
		if err != nil || !manifest.IsProxy() || manifest.Name != entry.Name() {
			// LoadPlugins reports what is wrong with these.
			continue
		}
		if slices.Contains(off, manifest.Name) || !manifest.Supported() || manifest.Unavailable(version.Version, true) != "" {
			continue
		}
		if manifest.Name == hostToolsServerName {
			failures = append(failures, fmt.Errorf("plugin %s: the name is reserved for the built-in tools", manifest.Name))
			continue
		}
		proxy := &hostbridge.Proxy{Manifest: manifest, Approve: approvals.approveTool, Jobs: jobs, Scrub: scrub,
			Cache: s.hostProxyCache(manifest.Name),
			Log:   func(message string) { diagnostics.Log("info", "host-tools", message) }}
		proxy.SetProjects(dirs)
		proxy.Start(ctx)
		approvals.forwarded[manifest.Name] = true
		proxies = append(proxies, proxy)
	}
	return proxies, failures
}

// hostProxyRoutes serves each forwarded plugin's tools for one project.
func hostProxyRoutes(proxies []*hostbridge.Proxy) func(plugin, project string) hostbridge.Plugin {
	return func(plugin, project string) hostbridge.Plugin {
		for _, proxy := range proxies {
			if proxy.Manifest.Name == plugin {
				if route := proxy.Route(project); route != nil {
					return route
				}
			}
		}
		return nil
	}
}

// hostProxyEntry is one project's client to be given one forwarded plugin,
// as the environment's configuration script reads it.
type hostProxyEntry struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	// Project is the project's folder as the environment names it.
	Project string `json:"project"`
	URL     string `json:"url"`
}

// hostProxyEntries brings each forwarded plugin's connections in line with
// the shared projects and lists the clients to be given it. The list is
// never nil, so the script removes what is no longer wanted.
func (s *Server) hostProxyEntries(tools *hostTools) []hostProxyEntry {
	entries := []hostProxyEntry{}
	if tools == nil || !tools.serving {
		return entries
	}
	dirs := s.hostToolDirs()
	base := fmt.Sprintf("http://127.0.0.1:%d", hostToolsPort)
	for _, proxy := range tools.proxies {
		proxy.SetProjects(dirs)
		for _, project := range proxy.Registrations() {
			entries = append(entries, hostProxyEntry{Name: proxy.Manifest.Name, Key: project.Key, Project: guestPath(project.Dir),
				URL: hostbridge.ProxyURL(base, proxy.Manifest.Name, project.Key)})
		}
	}
	return entries
}

// approveForwarded decides about a call to a forwarded plugin's tool: a
// local development service. Allowed by the table, it runs without the
// dialog, so arguments longer than the dialog shows (as a script for the
// service to run) are not refused; asked, it is shown like any plugin call.
func (a *hostApprovals) approveForwarded(ctx context.Context, request hostbridge.ToolRequest, prompt remoteApprovalPrompt, title, source string) error {
	part := cmdclass.Part{Text: request.Plugin + "/" + request.Tool, Capability: cmdclass.LocalDevService}
	asked := hostApprovalRequest{key: hostGrantPlugin + request.Plugin, permissions: []string{}, prompt: prompt, parts: []cmdclass.Part{part}}
	if a.judge(asked).verdict == verdictAllow {
		return nil
	}
	footer := "\n\n这个插件把本机已经在运行的服务的工具转给 Claude，由 Cage 自己连接，不运行插件的代码。服务本身不受出网保护的拦截；如果它提供能执行任意代码的工具，这些代码以你的权限在那个程序里运行。" +
		"「始终允许」会记住对这个插件的授权；可以在插件页撤销。"
	return a.decideRequest(ctx, asked, request.Arguments, len(request.Arguments), title,
		"插件「"+request.Plugin+"」\n工具　"+request.Tool+source+"\n需要　"+cmdclass.Label(cmdclass.LocalDevService)+"\n\n"+request.Arguments+footer)
}

// hostProxyView is what the plugin page shows about a forwarded plugin.
type hostProxyView struct {
	Host        string `json:"host"`
	Path        string `json:"path"`
	Port        int    `json:"port,omitempty"`
	PortFile    string `json:"port_file,omitempty"`
	PortField   string `json:"port_field,omitempty"`
	WaitSeconds int    `json:"wait_seconds"`
	// State is ready, waiting or refused; stopped while the tools are off
	// or the plugin is turned off.
	State    string                          `json:"state"`
	Skipped  []string                        `json:"skipped,omitempty"`
	Projects []hostbridge.ProxyProjectStatus `json:"projects"`
}

const hostProxyStopped = "stopped"

// hostProxyPluginView fills in a forwarded plugin's row of the plugin page.
func hostProxyPluginView(plugin *hostPluginView, manifest hostbridge.Manifest, proxies []*hostbridge.Proxy, table hostCapabilityFile) {
	target := manifest.ProxyTarget()
	view := &hostProxyView{Host: target.Host, Path: target.Path, Port: target.Port, WaitSeconds: int(target.Wait() / time.Second),
		State: hostProxyStopped, Projects: []hostbridge.ProxyProjectStatus{}}
	if view.Path == "" {
		view.Path = "/"
	}
	if target.PortFile != nil {
		view.PortFile, view.PortField = target.PortFile.Path, target.PortFile.Field
	}
	plugin.Proxy = view
	// Allowed by the capability table, not by a grant of its own.
	plugin.Always = table.mode(cmdclass.LocalDevService) == cmdclass.Allow
	for _, proxy := range proxies {
		if proxy.Manifest.Name != manifest.Name {
			continue
		}
		status := proxy.Status()
		view.State, view.Skipped, view.Projects = status.State, status.Skipped, status.Projects
		plugin.Tools = status.Tools
		plugin.Loaded = status.State == hostbridge.ProxyReady
		if status.State == hostbridge.ProxyRefused {
			plugin.Problem = status.Problem
		}
	}
}

// checkProxyInstall connects once to the service of a forwarded plugin
// being installed and runs the load checks. A service that is not running
// is no reason to refuse: the plugin then waits for it.
func (s *Server) checkProxyInstall(ctx context.Context, manifest hostbridge.Manifest) error {
	if !manifest.IsProxy() {
		return nil
	}
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reached, err := hostbridge.CheckProxy(check, manifest, s.hostToolDirs())
	if err != nil {
		return err
	}
	diagnostics.Log("info", "host-tools", fmt.Sprintf("proxy install check plugin=%s reached=%d", manifest.Name, reached))
	return nil
}

// errNotForwardedGrant is the answer to "always allow" on a forwarded plugin.
var errNotForwardedGrant = errors.New("转接本机 MCP 的插件按能力表里的「本机开发服务」授权，请在设置的能力表里修改")
