package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// hostToolsPort is where the environment reaches the tools, on its own
// loopback. It and the token stay the same across restarts so the entry in
// Claude's configuration is written once and then left alone: Claude rewrites
// that file itself, and a second writer would race with it.
const hostToolsPort = 18962

//go:embed host_tools_config.py
var hostToolsConfigScript string

// hostToolsRelayScript lets the desktop app, which can only start a server as
// a local program, reach the same tools.
//
//go:embed host_tools_relay.py
var hostToolsRelayScript string

// hostSearchRouteScript is the hook that keeps a client's own recursive
// search on the search tools, installed by the client adapters.
//
//go:embed host_search_route.py
var hostSearchRouteScript string

// hostTools is the running tool server and the SSH process that forwards the
// environment's port to it.
type hostTools struct {
	bridge  *hostbridge.Bridge
	control *workspaceControlBridge
	plugins []*hostbridge.External
	// proxies forward services already running on this computer.
	proxies []*hostbridge.Proxy
	jobs    *hostbridge.Jobs
	// problems are the reasons plugins were left out, for the user to read.
	problems        []string
	pluginProblems  map[string]string
	missingPrograms map[string]string
	// pluginFailed names the plugins that failed to load for a reason of
	// their own, not one that waits for the user (settings, a project, a
	// program, unlocking). A new version replaces such a plugin without
	// asking twice.
	pluginFailed map[string]bool
	cancel       context.CancelFunc
	// ctx ends when these tools are closed.
	ctx  context.Context
	done chan struct{}
	// configured is when the environment's clients were last given the entry.
	configured time.Time
	// serving is false when the tools for Claude are turned off: plugins
	// inside the environment still run, for their own pages, but there is
	// no server, no forward and nothing on this computer is started.
	serving bool
	// awaitingUnlock says a plugin was stopped, or not started, because Cage
	// is locked and the plugin receives secrets; unlocking starts them again.
	awaitingUnlock bool
	// forward is the SSH process forwarding the environment's port to the
	// bridge; it is made again when found broken.
	forward hostForward
	// served and bridgeOptions start the bridge again with the same tools.
	served        []hostbridge.Plugin
	bridgeOptions hostbridge.Options
	// watching, if set, closes once the channel check has stopped.
	watching chan struct{}
	// recovered is when the channel check last mended something; only
	// that check uses it.
	recovered time.Time
}

// hostCommandsPlugin is the name of the built-in plugin that runs commands.
const hostCommandsPlugin = "commands"

// hostToolsServerName is the name the tools are registered under in each
// client's configuration, so they reach the model as mcp__computer__....
const hostToolsServerName = "computer"

// hostSearchManagedDir is where Claude Code in the environment reads
// managed-settings drop-ins; the Claude Code adapter puts its routing hook
// there when the environment's tools are configured.
const hostSearchManagedDir = "/etc/claude-code/managed-settings.d"

// hostBuiltinTools are the tool names the built-in plugins and the search
// role keep for themselves.
func hostBuiltinTools() []string {
	return append([]string{"run_command", "command_job"}, hostbridge.SearchToolNames...)
}

func hostPluginsOff(p Preferences) []string {
	if p.HostPluginsOff == "" {
		return nil
	}
	return strings.Split(p.HostPluginsOff, ",")
}

// hostToolsConfigInterval is how often a running environment is checked for
// Claude profiles created since the entry was written.
const hostToolsConfigInterval = time.Minute

func (h *hostTools) close() {
	h.cancel()
	<-h.done
	if h.watching != nil {
		// It may be starting a new bridge; let it finish first.
		<-h.watching
	}
	if h.bridge != nil {
		_ = h.bridge.Close()
	}
	if h.control != nil {
		h.control.Close()
	}
	for _, plugin := range h.plugins {
		plugin.Close()
	}
	for _, proxy := range h.proxies {
		proxy.Close()
	}
	if h.jobs != nil {
		h.jobs.Close()
	}
}

// ensureHostTools brings what runs in line with the preference. With it on,
// the tools are served to Claude; with it off, only the plugins inside the
// environment run, for their own pages. Called under the lifecycle lock
// whenever the environment is known to be reachable, so a forward that
// dropped is replaced on the next check.
func (s *Server) ensureHostTools() {
	if s.clientOnly {
		return
	}
	s.mu.Lock()
	enabled, closing, ready, current := s.preferences.HostTools, s.closing, s.ready, s.hostTools
	s.mu.Unlock()
	if closing {
		s.closeHostTools()
		return
	}
	if !enabled {
		s.removeHostToolsConfig()
	}
	if current != nil {
		dropped := false
		select {
		case <-current.done:
			dropped = current.serving
		default:
		}
		if current.serving == enabled && !dropped {
			if enabled {
				s.refreshHostToolsConfig(current)
			}
			return
		}
		s.closeHostTools()
	}
	// Plugins inside the environment need it reachable; with the tools for
	// Claude on, starting has always been attempted regardless.
	if !enabled && !ready {
		return
	}
	if err := s.startHostTools(enabled); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("start error=%v", err))
	}
}

func (s *Server) startHostTools(serving bool) error {
	s.cleanRemovedCLIApps()
	// Installing, disabling or updating a plugin can change its browser
	// authorization endpoints while the environment stays up.
	s.mu.Lock()
	ready, preferences := s.ready, s.preferences
	s.mu.Unlock()
	if ready {
		syncCtx, finish := context.WithTimeout(s.lifetimeContext(), 8*time.Second)
		_, err := s.guest(syncCtx, s.linuxAgentLoginPreferences(preferences.AgentPreferences))
		finish()
		if err != nil {
			diagnostics.Log("warn", "host-tools", "无法更新 Agent 登录浏览器设置")
		}
	}
	token, err := s.hostToolsToken()
	if err != nil {
		return err
	}
	approvals := newHostApprovals()
	approvals.checkProject = s.checkCLIHostProject
	approvals.remoteAsk = s.remoteApprovals.ask
	// Read at each question, so a change applies at once.
	approvals.policy = func() (string, time.Duration) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return hostApprovalPolicy(s.preferences)
	}
	approvals.capabilities, approvals.analyze = s.hostCapabilityStore(), s.analyzeHostCommand
	approvals.requireRun = func() error { return s.hostEgressGuard().Require(egress.PurposeCommand) }
	approvals.neverAlways[workspaceControlPlugin+"/"+workspaceControlManageTool] = true
	// Preferences include the command every new terminal runs.
	approvals.neverAlways[workspaceControlPlugin+"/"+workspaceControlPreferencesTool] = true
	jobs := hostbridge.NewJobs()
	scrub := s.hostScrubber()
	jobs.Scrub = scrub
	ctx, cancel := context.WithCancel(s.lifetimeContext())
	// Plugins the user installed run beside the built-in command tool. One
	// that fails to load is left out; the rest still work.
	s.mu.Lock()
	off := hostPluginsOff(s.preferences)
	s.mu.Unlock()
	var control *workspaceControlBridge
	if serving && !slices.Contains(off, workspaceControlPlugin) {
		if _, statErr := os.Lstat(filepath.Join(s.profile, "plugins", workspaceControlPlugin)); statErr == nil {
			if started, ctrlErr := s.startWorkspaceControlBridge(); ctrlErr == nil {
				control = started
			} else {
				diagnostics.Log("warn", "host-tools", fmt.Sprintf("workspace-control bridge error=%v", ctrlErr))
			}
		}
	}
	external, failures := hostbridge.LoadPlugins(ctx, filepath.Join(s.profile, "plugins"), hostbridge.LoadOptions{
		Taken: hostBuiltinTools(), TakenPrompts: []string{hostCommandsPlugin}, Off: off, Version: version.Version,
		ProjectDir: s.hostActiveProjectDir(), CheckProject: s.checkCLIHostProject,
		Approve: approvals.approveTool, Guest: s.guestPluginCommand, GuestOnly: !serving, Env: s.workspaceControlPluginEnv(control),
		Jobs: jobs, Scrub: scrub, CallHooks: map[string]hostbridge.CallHook{cagePluginName: s.studioCallHook}, Redact: s.redactPluginOutput})
	// Forwarded services are offered to Claude only; nothing of theirs has
	// a page.
	var proxies []*hostbridge.Proxy
	if serving {
		var proxyFailures []error
		proxies, proxyFailures = s.loadHostProxies(ctx, off, approvals, jobs, scrub)
		failures = append(failures, proxyFailures...)
	}
	var problems []string
	pluginProblems := map[string]string{}
	missingPrograms := map[string]string{}
	pluginFailed := map[string]bool{}
	awaitingUnlock := false
	for _, failure := range failures {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("plugin error=%v", failure))
		var missing *hostbridge.MissingProgramError
		var noProject *hostbridge.MissingProjectDirError
		var noSettings *hostbridge.MissingSettingsError
		switch {
		case errors.As(failure, &noSettings):
			msg := pluginSettingsMissingMessage(noSettings.Settings)
			pluginProblems[noSettings.Plugin] = msg
			problems = append(problems, noSettings.Plugin+"："+msg)
		case errors.As(failure, &missing):
			missingPrograms[missing.Plugin] = missing.Program
			msg := missingProgramMessage(missing.Program)
			pluginProblems[missing.Plugin] = msg
			problems = append(problems, missing.Plugin+"："+msg)
		case errors.As(failure, &noProject):
			msg := hostPluginNeedsProject
			pluginProblems[noProject.Plugin] = msg
			problems = append(problems, noProject.Plugin+"："+msg)
		default:
			locked := errors.Is(failure, errPluginSecretsLocked)
			awaitingUnlock = awaitingUnlock || locked
			if name, msg, ok := pluginLoadFailure(failure); ok {
				pluginProblems[name] = msg
				problems = append(problems, name+"："+msg)
				pluginFailed[name] = !locked
				break
			}
			text := failure.Error()
			problems = append(problems, text)
			if rest, ok := strings.CutPrefix(text, "plugin "); ok {
				if name, detail, found := strings.Cut(rest, ": "); found {
					pluginProblems[name] = detail
					pluginFailed[name] = !locked
				}
			}
		}
	}
	var plugins []hostbridge.Plugin
	if !slices.Contains(off, hostCommandsPlugin) {
		plugins = append(plugins, hostbridge.Command{Dirs: s.hostToolDirs, MapDir: paths.FromGitBash, ApproveRun: approvals.approveRun, Prepare: s.prepareHostCommand, Jobs: jobs, Scrub: scrub})
	} else {
		// Plugin calls still wait for the user, and are read back as jobs.
		plugins = append(plugins, jobs)
	}
	for _, plugin := range external {
		plugins = append(plugins, plugin)
	}
	// One provider answers the search tools; the tools are offered only
	// while it can.
	provider, searchState := s.chooseSearchProvider(serving, off, external)
	if provider != nil {
		plugins = append(plugins, hostbridge.SearchTools{Handler: newHostSearchRole(s, provider, approvals), Scrub: scrub})
	}
	s.mu.Lock()
	s.hostSearch = searchState
	s.mu.Unlock()
	// What each plugin declares decides whether a grant still covers it.
	approvals.grants, approvals.permissions = s.hostGrantStore(), map[string][]string{}
	for _, plugin := range external {
		approvals.permissions[plugin.Manifest.Name] = plugin.Manifest.Permissions
		approvals.guest[plugin.Manifest.Name] = plugin.Manifest.Kind == hostbridge.KindGuest
		// A plugin that stays inside the environment, declaring nothing
		// that reaches out of it, acts only where Claude already does.
		if plugin.Manifest.Kind == hostbridge.KindGuest && len(plugin.Manifest.Permissions) == 0 {
			approvals.unasked[plugin.Manifest.Name] = true
		}
	}
	if serving {
		s.watchEgress(ctx)
	}
	tools := &hostTools{cancel: cancel, ctx: ctx, done: make(chan struct{}), control: control, plugins: external, proxies: proxies, jobs: jobs,
		problems: problems, pluginProblems: pluginProblems, missingPrograms: missingPrograms, pluginFailed: pluginFailed, serving: serving, awaitingUnlock: awaitingUnlock}
	s.stopSecretPluginsOnLock(tools)
	if !serving {
		// Nothing is served and nothing forwarded; done only marks the end.
		close(tools.done)
		s.mu.Lock()
		s.hostTools = tools
		s.mu.Unlock()
		diagnostics.Log("info", "host-tools", fmt.Sprintf("started pages only plugins=%d left_out=%d", len(external), len(problems)))
		return nil
	}
	tools.served = plugins
	tools.bridgeOptions.Routes = hostProxyRoutes(proxies)
	bridge, err := hostbridge.StartWith(token, tools.bridgeOptions, plugins...)
	if err != nil {
		close(tools.done)
		tools.close()
		return err
	}
	tools.bridge = bridge
	s.reattachClientPluginBridge(bridge)
	started := make(chan error, 1)
	go s.superviseHostForward(tools, started)
	if err = <-started; err != nil {
		tools.close()
		return err
	}
	diagnostics.Log("info", "host-tools", fmt.Sprintf("started plugins=%d left_out=%d", len(external), len(problems)))
	tools.watching = make(chan struct{})
	go s.watchHostChannel(tools)
	configure, finish := context.WithTimeout(ctx, 15*time.Second)
	defer finish()
	if err = s.writeHostToolsConfigFor(configure, token, "add", tools); err != nil {
		tools.close()
		return err
	}
	tools.configured = time.Now()
	s.mu.Lock()
	s.hostTools = tools
	s.hostToolsRemoved = false
	s.mu.Unlock()
	return nil
}

// superviseHostForward keeps the SSH forward to the bridge running for the
// tools' lifetime: one ended to be replaced is made again, to the bridge
// current then. started gets the first start's outcome. done closes once a
// forward ends otherwise, so the next check starts the tools again.
func (s *Server) superviseHostForward(tools *hostTools, started chan<- error) {
	defer close(tools.done)
	first := true
	for {
		s.mu.Lock()
		bridge := tools.bridge
		s.mu.Unlock()
		forward := fmt.Sprintf("127.0.0.1:%d:%s", hostToolsPort, bridge.Addr())
		s.releaseHostToolsPort(tools.ctx)
		cmd := s.sshCommandWithForwarding(tools.ctx, "-o", "ExitOnForwardFailure=yes", "-N", "-T", "-R", forward, s.sshTarget())
		// Ask SSH to end the connection itself. Killed outright, it leaves the
		// environment holding the port for minutes, and no new forward can bind.
		cmd.Cancel = func() error {
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
		cmd.WaitDelay = 3 * time.Second
		err := cmd.Start()
		if first {
			started <- err
			first = false
		}
		if err != nil {
			diagnostics.Log("warn", "host-tools", fmt.Sprintf("forward start error=%v", err))
			return
		}
		tools.forward.set(cmd)
		err = cmd.Wait()
		replaced := tools.forward.ended()
		// Recorded so a forward that ended by itself can be told from one
		// this application stopped or replaced.
		diagnostics.Log("info", "host-tools", fmt.Sprintf("forward ended stopped=%t replaced=%t error=%v", tools.ctx.Err() != nil, replaced, err))
		if tools.ctx.Err() != nil || !replaced {
			return
		}
	}
}

// hostScrubber is the one used by every start of the tools, so addresses
// keep their placeholder numbers.
func (s *Server) hostScrubber() *hostbridge.Scrubber {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hostScrub == nil {
		s.hostScrub = hostbridge.NewScrubber(nil)
	}
	return s.hostScrub
}

// hostToolsReleaseScript ends the SSH session in the environment that still
// holds the port for a forward whose other end is gone, as after this
// application was stopped abruptly. Anything else on the port is left alone.
// Only root can see which process holds another session's socket.
const hostToolsReleaseScript = `pid=$(sudo -n ss -H -ltnp 'sport = :%d' 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -n 1)
case "$(cat "/proc/$pid/comm" 2>/dev/null)" in sshd*) kill "$pid" ;; esac
exit 0`

func (s *Server) releaseHostToolsPort(ctx context.Context) {
	release, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := s.sshCommand(release, "-T", s.sshTarget(), "--", "exec /bin/sh")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(hostToolsReleaseScript, hostToolsPort))
	if err := cmd.Run(); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("release error=%v", err))
	}
}

// stopSecretPluginsOnLock stops, when Cage locks, the plugins whose programs
// received secrets, as a secret is readable only while Cage is unlocked.
// Unlocking again starts them; see restartPluginsAfterUnlock.
func (s *Server) stopSecretPluginsOnLock(tools *hostTools) {
	epoch, unlocked := s.account.access()
	if !unlocked || epoch == nil {
		return
	}
	for _, plugin := range tools.plugins {
		if !s.pluginUsesSecrets(plugin.Manifest) {
			continue
		}
		name := plugin.Manifest.Name
		stop := context.AfterFunc(epoch, func() {
			if tools.ctx.Err() != nil {
				return
			}
			plugin.Withdraw()
			s.recordProjectPluginProblem(tools, name, errPluginSecretsLocked)
			s.mu.Lock()
			tools.awaitingUnlock = true
			s.mu.Unlock()
		})
		context.AfterFunc(tools.ctx, func() { stop() })
	}
}

// restartPluginsAfterUnlock starts again, in the background, the plugins
// that stopped or could not start because Cage was locked.
func (s *Server) restartPluginsAfterUnlock() {
	s.mu.Lock()
	tools := s.hostTools
	waiting := tools != nil && tools.awaitingUnlock
	s.mu.Unlock()
	if !waiting {
		return
	}
	go func() {
		s.op.Lock()
		defer s.op.Unlock()
		s.mu.Lock()
		current, closing := s.hostTools, s.closing
		s.mu.Unlock()
		if current != tools || closing {
			return
		}
		s.closeHostTools()
		s.ensureHostTools()
	}()
}

// hostToolsServing reports whether host tools are currently served to Claude.
func (s *Server) hostToolsServing() bool {
	s.mu.Lock()
	serving := s.hostTools != nil && s.hostTools.serving
	s.mu.Unlock()
	return serving
}

// syncHostToolsConfigNow immediately writes the MCP entry to all existing
// Claude Code and Desktop profiles when host tools are active, so a newly
// started Desktop sees the tools on its first launch without waiting for the
// periodic refresh or requiring a restart.
func (s *Server) syncHostToolsConfigNow(parent context.Context) {
	if s.clientOnly || !s.hostToolsServing() {
		return
	}
	token, err := s.hostToolsToken()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if err = s.writeHostToolsConfig(ctx, token, "add"); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("sync error=%v", err))
	}
}

// refreshHostToolsConfig gives the entry to profiles created while the
// environment runs. Unchanged files are not rewritten.
func (s *Server) refreshHostToolsConfig(tools *hostTools) {
	if time.Since(tools.configured) < hostToolsConfigInterval {
		return
	}
	tools.configured = time.Now()
	token, err := s.hostToolsToken()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 15*time.Second)
	defer cancel()
	if err = s.writeHostToolsConfig(ctx, token, "add"); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("refresh error=%v", err))
	}
}

// removeHostToolsConfig takes the entry back out of the environment once
// after the preference is turned off, so clients do not keep a server that
// no longer answers.
func (s *Server) removeHostToolsConfig() {
	s.mu.Lock()
	removed, ready := s.hostToolsRemoved, s.ready
	s.mu.Unlock()
	if removed || !ready {
		return
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 15*time.Second)
	defer cancel()
	if err := s.writeHostToolsConfig(ctx, "", "remove"); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("remove error=%v", err))
		return
	}
	s.mu.Lock()
	s.hostToolsRemoved = true
	s.mu.Unlock()
}

func (s *Server) closeHostTools() {
	s.mu.Lock()
	tools := s.hostTools
	s.hostTools = nil
	s.mu.Unlock()
	if tools != nil {
		tools.close()
	}
	// The programs are gone; so are their platform tokens.
	s.pluginPlatform.revokeAll()
	s.closePSParsers()
}

// hostToolDirs are the folders the user opened as projects, the current one
// first: the same folders the environment already reads and writes.
func (s *Server) hostToolDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var dirs []string
	for path := range s.projectShares {
		if path != s.preferences.Workspace {
			dirs = append(dirs, path)
		}
	}
	sort.Strings(dirs)
	if _, shared := s.projectShares[s.preferences.Workspace]; shared {
		dirs = append([]string{s.preferences.Workspace}, dirs...)
	}
	return dirs
}

// hostPluginNeedsProject is shown for a plugin using ${PROJECT_DIR} while
// the current project is not a folder shared from this computer.
const hostPluginNeedsProject = "请先打开一个项目文件夹以使用此插件"

// hostActiveProjectDir is the current project's folder on this computer, or
// empty when the current project is not a folder shared from here (none
// open, the environment's own directory, or a remote client's folder). It
// never stands in another shared folder for the current one.
func (s *Server) hostActiveProjectDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clientWorkspace != "" {
		return ""
	}
	if _, shared := s.projectShares[s.preferences.Workspace]; shared {
		return s.preferences.Workspace
	}
	return ""
}

// hostPluginRestartTimeout bounds restarting the plugins that take the
// project folder after the current project changes.
const hostPluginRestartTimeout = 60 * time.Second

// restartProjectPlugins runs again, in the background, only the plugins
// whose command takes ${PROJECT_DIR}, for the project now current. Other
// plugins, their calls in progress and project operations are not held up.
// Restarts for successive switches run one after another, each reading the
// project current when its plugin starts.
func (s *Server) restartProjectPlugins() <-chan struct{} {
	done := make(chan struct{})
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	var affected []*hostbridge.External
	if tools != nil {
		for _, plugin := range tools.plugins {
			if plugin.UsesProjectDir() {
				affected = append(affected, plugin)
			}
		}
	}
	if len(affected) == 0 {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		s.projectPluginRestarts.Lock()
		defer s.projectPluginRestarts.Unlock()
		ctx, cancel := context.WithTimeout(tools.ctx, hostPluginRestartTimeout)
		defer cancel()
		for _, plugin := range affected {
			if tools.ctx.Err() != nil {
				return
			}
			var dir func() string
			if plugin.Manifest.Kind != hostbridge.KindGuest {
				dir = s.hostActiveProjectDir
			}
			err := plugin.Restart(ctx, dir)
			if err == nil {
				err = s.checkRestartedToolNames(tools, plugin)
			}
			if tools.ctx.Err() != nil {
				// Closed meanwhile: leave nothing running.
				plugin.Close()
				return
			}
			s.recordProjectPluginProblem(tools, plugin.Manifest.Name, err)
		}
	}()
	return done
}

// checkRestartedToolNames keeps a plugin that first started now from
// offering a tool or prompt name another plugin already offers.
func (s *Server) checkRestartedToolNames(tools *hostTools, restarted *hostbridge.External) error {
	taken := hostBuiltinTools()
	takenPrompts := []string{hostCommandsPlugin}
	for _, plugin := range tools.plugins {
		if plugin != restarted {
			taken = append(taken, plugin.Tools()...)
			takenPrompts = append(takenPrompts, plugin.Prompts()...)
		}
	}
	for _, tool := range restarted.Tools() {
		if slices.Contains(taken, tool) {
			restarted.Withdraw()
			return fmt.Errorf("plugin %s: tool name %s is already in use", restarted.Manifest.Name, tool)
		}
	}
	for _, prompt := range restarted.Prompts() {
		if slices.Contains(takenPrompts, prompt) {
			restarted.Withdraw()
			return fmt.Errorf("plugin %s: prompt name %s is already in use", restarted.Manifest.Name, prompt)
		}
	}
	return nil
}

// recordProjectPluginProblem updates what the plugins page says about a
// restarted plugin.
func (s *Server) recordProjectPluginProblem(tools *hostTools, name string, err error) {
	if err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("plugin restart error=%v", err))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	problems := maps.Clone(tools.pluginProblems)
	if problems == nil {
		problems = map[string]string{}
	}
	failed := maps.Clone(tools.pluginFailed)
	if failed == nil {
		failed = map[string]bool{}
	}
	delete(failed, name)
	var missing *hostbridge.MissingProgramError
	switch {
	case err == nil:
		delete(problems, name)
	case errors.As(err, new(*hostbridge.MissingProjectDirError)):
		problems[name] = hostPluginNeedsProject
	case errors.As(err, &missing):
		problems[name] = missingProgramMessage(missing.Program)
	default:
		if _, msg, ok := pluginLoadFailure(err); ok {
			problems[name] = msg
		} else {
			problems[name] = err.Error()
		}
		failed[name] = true
	}
	tools.pluginProblems, tools.pluginFailed = problems, failed
	// The page's list of problems, without what it said about this plugin.
	list := slices.DeleteFunc(slices.Clone(tools.problems), func(text string) bool {
		return strings.HasPrefix(text, name+"：") || strings.HasPrefix(text, "plugin "+name+" ") || strings.HasPrefix(text, "plugin "+name+":")
	})
	if message := problems[name]; message != "" {
		list = append(list, name+"："+message)
	}
	tools.problems = list
}

// guestActiveProjectDir is the active project folder as seen inside the
// environment, or empty when no project is open.
func (s *Server) guestActiveProjectDir() string {
	s.mu.Lock()
	clientWorkspace := s.clientWorkspace
	s.mu.Unlock()
	if clientWorkspace != "" {
		return clientWorkspace
	}
	hostDir := s.hostActiveProjectDir()
	if hostDir == "" {
		return ""
	}
	return guestPath(hostDir)
}

// missingProgramMessage explains what runtime is missing on this computer and
// how to install it, across macOS, Windows and Linux.
func missingProgramMessage(program string) string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(program), ".exe"))
	switch base {
	case "uv", "uvx":
		return fmt.Sprintf("未找到 %s。请先在本机安装 uv（https://docs.astral.sh/uv/）并确保终端中可运行，然后点击「重新加载插件」。", program)
	case "npx", "node", "npm":
		return fmt.Sprintf("未找到 %s。请先在本机安装 Node.js（https://nodejs.org/）并确保终端中可运行，然后点击「重新加载插件」。", program)
	case "python3", "python":
		return fmt.Sprintf("未找到 %s。请先在本机安装 Python 3（https://www.python.org/）并确保终端中可运行，然后点击「重新加载插件」。", program)
	default:
		return fmt.Sprintf("未找到 %s。请先在本机安装该程序并确保终端中可运行，然后点击「重新加载插件」。", program)
	}
}

// hostToolsToken is this profile's token, created on first use.
func (s *Server) hostToolsToken() (string, error) {
	path := filepath.Join(s.profile, "host-tools.token")
	if data, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(data)); len(token) >= 32 {
			return token, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	token, err := hostbridge.NewToken()
	if err != nil {
		return "", err
	}
	return token, os.WriteFile(path, []byte(token+"\n"), 0o600)
}

// hostToolsEntry is the server entry written into Claude's configuration.
func hostToolsEntry(token string) map[string]any {
	return map[string]any{
		"type":    "http",
		"url":     fmt.Sprintf("http://127.0.0.1:%d/", hostToolsPort),
		"headers": map[string]string{"Authorization": "Bearer " + token},
	}
}

// writeHostToolsConfig adds the entry to, or removes it from, each Claude
// Code profile and the desktop app in the environment. The token travels on SSH stdin, never argv.
func (s *Server) writeHostToolsConfig(ctx context.Context, token, action string) error {
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	return s.writeHostToolsConfigFor(ctx, token, action, tools)
}

// writeHostToolsConfigFor is writeHostToolsConfig for tools, which may not
// be the current ones yet: their forwarded plugins are given to the
// clients of the shared projects, and entries of others are taken out.
func (s *Server) writeHostToolsConfigFor(ctx context.Context, token, action string, tools *hostTools) error {
	entry, err := json.Marshal(hostToolsEntry(token))
	if err != nil {
		return err
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", "exec python3 - "+hostToolsServerName+" "+action)
	proxies := []hostProxyEntry{}
	clients := []hostbridge.SearchClientSpec{}
	if action == "add" {
		proxies = s.hostProxyEntries(tools)
		clients = s.declaredSearchClients()
	}
	cmd.Stdin = strings.NewReader(hostToolsConfigInputClients(entry, s.hostSearchGuestStatus(), hostSearchManagedDir, proxies, clients))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err = cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && stderr.Len() > 0 {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return err
	}
	if action == "add" {
		s.logClientRepairs(stdout.String(), clients)
	}
	return nil
}

// clientRepair is one client file the configuration program gave the
// server entry to, and why: the file was missing or empty, had no entry,
// or held an earlier one of Cage's.
type clientRepair struct {
	File   string `json:"file"`
	Client string `json:"client"`
	Reason string `json:"reason"`
}

// hostToolsVersionFile records the version whose first registration was
// logged, so that the first one after an install or an upgrade says so.
const hostToolsVersionFile = "host-tools-version"

// logClientRepairs writes to the log every client file the program had to
// give the entry to. Every registration checks every client, in the real
// home and each account's, and writes only what is missing or outdated, so
// a line here is a client that had lost the entry or never had it. The
// first registration of a version also says which clients it covered, so
// a client that was never declared can be told from one that was repaired.
func (s *Server) logClientRepairs(output string, clients []hostbridge.SearchClientSpec) {
	var repairs []clientRepair
	for _, line := range strings.Split(output, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "CAGE_CLIENT_REPAIRS "); ok {
			_ = json.Unmarshal([]byte(rest), &repairs)
		}
	}
	for _, r := range repairs {
		diagnostics.Log("info", "host-tools", fmt.Sprintf("client repaired client=%s file=%s reason=%s", r.Client, r.File, r.Reason))
	}
	path := filepath.Join(s.profile, hostToolsVersionFile)
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) == version.Version {
		return
	}
	declared := make([]string, 0, len(clients))
	for _, c := range clients {
		declared = append(declared, c.App)
	}
	diagnostics.Log("info", "host-tools", fmt.Sprintf("first registration of version=%s declared-clients=%s repaired=%d", version.Version, strings.Join(declared, ","), len(repairs)))
	_ = os.WriteFile(path, []byte(version.Version+"\n"), 0o600)
}

// hostToolsConfigInput is the script preceded by the values it reads back
// from its own source, so the entry is never part of a command line: the
// server entry, the relay, the search role's state and the routing hook
// the client adapters install.
//
// managed is the folder of Claude Code's managed-settings drop-ins in the
// environment, where the Claude Code adapter installs its routing hook;
// tests pass a folder of their own, never the system one.
func hostToolsConfigInput(entry []byte, searchStatus map[string]any, managed string) string {
	return hostToolsConfigInputWith(entry, searchStatus, managed, nil)
}

// hostToolsConfigInputWith also gives the clients to be given each
// forwarded plugin, as PROXIES. With proxies nil the script leaves those
// entries as they are; an empty list removes every one written here.
func hostToolsConfigInputWith(entry []byte, searchStatus map[string]any, managed string, proxies []hostProxyEntry) string {
	return hostToolsConfigInputClients(entry, searchStatus, managed, proxies, nil)
}

// hostToolsConfigInputClients also gives the clients account plugins
// declare, as CLIENTS (item 7). With clients nil the script leaves them as
// they are; an empty list takes back everything written for them.
func hostToolsConfigInputClients(entry []byte, searchStatus map[string]any, managed string, proxies []hostProxyEntry, clients []hostbridge.SearchClientSpec) string {
	// A JSON string is also a Python string literal.
	literal, _ := json.Marshal(string(entry))
	relay, _ := json.Marshal(hostToolsRelayScript)
	status, _ := json.Marshal(searchStatus)
	statusLiteral, _ := json.Marshal(string(status))
	route, _ := json.Marshal(hostSearchRouteScript)
	managedLiteral, _ := json.Marshal(managed)
	head := "ENTRY = " + string(literal) + "\nRELAY = " + string(relay) + "\nSEARCH = " + string(statusLiteral) + "\nROUTE = " + string(route) +
		"\nMANAGED = " + string(managedLiteral) + "\n"
	if proxies != nil {
		list, _ := json.Marshal(proxies)
		listLiteral, _ := json.Marshal(string(list))
		head += "PROXIES = " + string(listLiteral) + "\n"
	}
	if clients != nil {
		list, _ := json.Marshal(clients)
		listLiteral, _ := json.Marshal(string(list))
		head += "CLIENTS = " + string(listLiteral) + "\n"
	}
	return head + hostToolsConfigScript
}
