package workbench

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// An account of a plugin app has an egress node as a Claude account has:
// the same account network, net-<account id>, bound to the node by the same
// relay, with no fallback to the environment's egress. Its window and its
// terminals run inside that network, and so do the readings of who is
// signed in and what is left: the plugin's adapter is asked in a copy of it
// started there. The default window, the user's own, always follows the
// environment's egress.

// setAppAccountNode changes an account's egress node. As for a Claude
// account, the window must be closed and nothing may still run in the old
// network, so no process changes egress while it runs.
func (s *Server) setAppAccountNode(ctx context.Context, p pluginApp, id, node string) error {
	if !s.op.TryLock() {
		return errBrowserBusy
	}
	defer s.op.Unlock()
	if !s.accountDesktopsSupported() {
		return errors.New("当前环境不支持账号出口")
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	a := list.find(id)
	if a == nil {
		return errors.New("账号不存在，请刷新后重试")
	}
	if a.isDefault() {
		return errors.New("应用默认窗口跟随环境出口，不能单独设置")
	}
	if node == a.ProxyNodeID {
		return nil
	}
	if node != "" {
		if err := s.validateAccountNode(node); err != nil {
			return err
		}
	}
	if s.vmRunning() {
		units, err := s.busyDesktopUnits(ctx)
		if err != nil {
			return errors.New("无法确认账号窗口状态，暂未更改出口")
		}
		if units["desktop-"+agentBrowserInstance(p.plugin, p.app.App, id)+".service"] {
			return errors.New("请先关闭该账号的浏览器，再切换出口")
		}
		if p.desktop != nil && units["desktop-"+appAccountInstanceOf(p, *a)+".service"] {
			return errors.New("请先关闭该账号的窗口，再切换出口")
		}
		if a.ProxyNodeID != "" {
			if err := s.checkAccountNetworkIdle(ctx, a.ID, "无法确认账号进程状态，暂未更改出口", "该账号仍有后台进程，请结束后再切换出口"); err != nil {
				return err
			}
		}
	}
	if err := s.changeAppAccounts(p.app.App, func(list *appAccountList) error {
		a := list.find(id)
		if a == nil {
			return errors.New("账号不存在，请刷新后重试")
		}
		a.ProxyNodeID = node
		return nil
	}); err != nil {
		return err
	}
	if a.ProxyNodeID != "" {
		s.stopAccountNetworkLink(id)
	}
	return nil
}

// appAccountNetworkEnv is what linux-app-desktop.sh needs to start an
// account's window in its network: the account (net-<id>), and the time
// zone of the node's region, as a Claude account's Desktop gets.
func (s *Server) appAccountNetworkEnv(t desktopAppTarget, action string) string {
	if action != "start" || t.account == nil || t.account.node == "" {
		return ""
	}
	words := []string{"env", "CAGE_APP_NETWORK=" + t.account.id}
	if tz, _ := s.accountRegionOverrides(t.account.node); tz != "" {
		words = append(words, "CAGE_ACCOUNT_TZ="+tz)
	}
	return shellescape.QuoteCommand(words) + " "
}

// routeAppAccountScript runs an account's terminal program inside its
// network, as a Claude account's terminal runs: the network comes up first,
// and a program whose network cannot is not started.
func (s *Server) routeAppAccountScript(ctx context.Context, a appAccountRecord, script string) (string, error) {
	if a.ProxyNodeID == "" || a.isDefault() {
		return script, nil
	}
	if !s.accountDesktopsSupported() {
		return "", errUnsupportedAccountNetwork
	}
	return s.routeSelected(ctx, claudeAccount{ID: a.ID, ProxyNodeID: a.ProxyNodeID}, script)
}

// appAccountNode is the egress node of an account ("" is the default
// instance, which has none).
func (s *Server) appAccountNode(app, account string) string {
	if account == "" {
		return ""
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(app)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return ""
	}
	if a := list.find(account); a != nil && !a.isDefault() {
		return a.ProxyNodeID
	}
	return ""
}

// accountAdapter is the adapter a role call for account goes to: the
// plugin's own program, or, for an account with an egress node, a copy of
// it started in the account's network for this reading, so what the
// plugin sends leaves from that node. done stops the copy. A copy that
// cannot start fails the reading: it never falls back to the plugin's own
// program, whose traffic leaves from the environment's egress.
func (s *Server) accountAdapter(ctx context.Context, p pluginApp, account string) (*hostbridge.External, func(), error) {
	if p.adapter == nil {
		return nil, nil, errors.New("账号插件尚未运行")
	}
	node := s.appAccountNode(p.app.App, account)
	if node == "" {
		return p.adapter, func() {}, nil
	}
	spawn := func(ctx context.Context) (*exec.Cmd, error) { return s.routedPluginCommand(ctx, p, account, node) }
	if s.appAccounts.routedSpawn != nil {
		spawn = func(ctx context.Context) (*exec.Cmd, error) { return s.appAccounts.routedSpawn(ctx, p, account, node) }
	}
	routed := p.adapter.Routed(spawn)
	if err := routed.Start(ctx); err != nil {
		return nil, nil, fmt.Errorf("无法在账号出口读取额度：%w", err)
	}
	// The copy must be the program the plugin's calls were approved for.
	if !routed.SameTools(p.adapter) {
		routed.Close()
		return nil, nil, errors.New("账号插件的工具已变化，请重新启动插件后重试")
	}
	return routed, routed.Close, nil
}

// guestPluginRouteScript runs a guest plugin's program once more, from its
// folder and as its run script would, but leaves the plugin's own program
// and its pid note alone: the copy runs beside it, in an account's network.
// $2 names the settings file written for this copy, if any.
const guestPluginRouteScript = `dir="$HOME/$1"
settings=$2
shift 2
cd "$dir" || exit 1
program=$1
shift
case "$program" in /*) ;; *) [ -f "./$program" ] && program="./$program" ;; esac
set -- "$program" "$@"
if [ -n "$settings" ] && [ -f "$HOME/$settings.env" ]; then . "$HOME/$settings.env"; rm -f "$HOME/$settings.env"; fi
exec env -i HOME="$HOME" USER="$(id -un)" LOGNAME="$(id -un)" SHELL="${SHELL:-/bin/sh}" PATH="$PATH" LANG="${LANG:-C.UTF-8}" ${LC_ALL:+LC_ALL="$LC_ALL"} ${TZ:+TZ="$TZ"} "$@"`

// routedPluginCommand starts the copy of a guest plugin's program inside
// net-<account>, bound to node, as an account's terminal is started there.
// Only a guest plugin's program can: a host plugin runs on this computer.
func (s *Server) routedPluginCommand(ctx context.Context, p pluginApp, account, node string) (*exec.Cmd, error) {
	manifest := p.manifest
	if manifest.Kind != hostbridge.KindGuest || !s.accountDesktopsSupported() {
		return nil, errUnsupportedAccountNetwork
	}
	command, err := hostbridge.ExpandCommand(manifest.ServerCommand(), s.guestActiveProjectDir())
	if err != nil {
		return nil, err
	}
	if len(command) == 0 {
		return nil, errors.New("the plugin has no MCP server")
	}
	folder := guestPluginRoot + "/" + guestPluginFolder(manifest.Name)
	env, err := s.pluginSettingsEnv(ctx, manifest)
	if err != nil {
		return nil, err
	}
	settings := ""
	if len(env) > 0 {
		settings = folder + ".route-" + randomToken()[:16]
		write := s.sshCommand(ctx, "-T", s.sshTarget(), "--", "sh -c "+shellQuote(guestPluginSettingsScript)+" sh "+shellQuote(settings))
		// Values travel on standard input, never on a command line.
		write.Stdin = strings.NewReader(guestPluginSettingsFile(env))
		if output, err := write.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("writing the plugin's settings: %w: %s", err, strings.TrimSpace(string(output)))
		}
	}
	line := "sh -c " + shellQuote(guestPluginRouteScript) + " sh " + shellQuote(folder) + " " + shellQuote(settings)
	for _, argument := range command {
		line += " " + shellQuote(argument)
	}
	routed, err := s.routeSelected(ctx, claudeAccount{ID: account, ProxyNodeID: node}, line)
	if err != nil {
		return nil, err
	}
	// Not tied to ctx, which ends with the call that starts the program:
	// the caller's Close ends it.
	return s.sshCommand(s.lifetimeContext(), "-T", s.sshTarget(), "--", routed), nil
}
