package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

const hostApprovalCommandMax = 4000

// hostApprovals decides about each command Claude runs on this computer and
// each call to a plugin's tool. With a capability table, a request is
// judged by what it needs: refused outright, run, or asked about. "Always"
// turns the capabilities a command needed on for good, for every project,
// or is kept for one plugin until the user takes it back.
type hostApprovals struct {
	checkProject func(string) error
	// ask, if set, shows the dialog; its wait is counted from the call.
	ask func(ctx context.Context, title, msg string) (desktop.Scope, bool)
	// askShown shows the dialog where ask is not set, calling shown once it
	// is on screen, which is when its wait starts.
	askShown  func(ctx context.Context, q desktop.Question, shown func()) (desktop.Scope, bool)
	remoteAsk func(ctx context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool)
	// policy gives the timeout mode and the wait; nil means the defaults.
	policy func() (mode string, wait time.Duration)
	// classify, if set, judges a request before anyone is asked, in place
	// of the capability table.
	classify func(hostApprovalRequest) hostDecision
	// capabilities, if set, is the table requests are judged by; analyze
	// finds what a command needs.
	capabilities *hostCapabilities
	analyze      func(context.Context, hostbridge.CommandRequest) cmdclass.Result
	// requireRun, if set, refuses every command while the protection that
	// keeps commands off the network is not in place.
	requireRun func() error
	// grants is nil where nothing is remembered beyond this start.
	grants *hostGrants
	// permissions are those each loaded plugin declares.
	permissions map[string][]string
	// unasked are the plugins whose tools need no approval.
	unasked map[string]bool
	// forwarded are the plugins that forward a service on this computer;
	// their calls are judged as local development services.
	forwarded map[string]bool
	// neverAlways lists "plugin/tool" keys that must always be confirmed per
	// call even when the plugin itself has an "always allow" grant.
	neverAlways map[string]bool
	// guest are the plugins that run inside the environment; their network
	// access leaves through the environment's network.
	guest map[string]bool
	// dialog keeps one question on screen at a time.
	dialog  sync.Mutex
	mu      sync.Mutex
	allowed map[string]bool
}

func newHostApprovals() *hostApprovals {
	return &hostApprovals{askShown: desktop.AskQuestion, allowed: map[string]bool{}, unasked: map[string]bool{}, forwarded: map[string]bool{}, neverAlways: map[string]bool{}, guest: map[string]bool{}}
}

func (a *hostApprovals) approve(ctx context.Context, request hostbridge.CommandRequest) error {
	_, err := a.approveRun(ctx, request)
	return err
}

// approveRun decides about a command and says how it may run: with network
// access for this one run when the user approved a request for it.
func (a *hostApprovals) approveRun(ctx context.Context, request hostbridge.CommandRequest) (hostbridge.RunGrant, error) {
	prompt := remoteApprovalPrompt{
		Kind:    "command",
		Project: request.Project,
		Dir:     request.Dir,
		Shell:   request.Shell,
		Command: request.Command,
	}
	if a.requireRun != nil {
		if err := a.requireRun(); err != nil {
			return hostbridge.RunGrant{}, err
		}
	}
	if a.checkProject != nil {
		if err := a.checkProject(request.Project); err != nil {
			return hostbridge.RunGrant{}, err
		}
	}
	var grant hostbridge.RunGrant
	var err error
	if a.capabilities != nil && a.analyze != nil {
		grant, err = a.approveByCapability(ctx, request, prompt)
	} else {
		err = a.decide(ctx, hostGrantProject+request.Project, []string{"commands"}, request.Command+request.Dir+request.Shell, len(request.Command),
			"允许 Claude 在这台电脑上运行命令？", hostApprovalMessage(request), prompt)
	}
	if err == nil && a.checkProject != nil {
		err = a.checkProject(request.Project)
	}
	if err != nil {
		return hostbridge.RunGrant{}, err
	}
	return grant, nil
}

// approveByCapability judges a command by what each part of it needs. A
// command asking for network access, by its parameter or by what it
// obviously does, runs with it once the user approves, for this one run, or
// at once when the user set network requests to always allow.
func (a *hostApprovals) approveByCapability(ctx context.Context, request hostbridge.CommandRequest, prompt remoteApprovalPrompt) (hostbridge.RunGrant, error) {
	if err := showable(request.Command+request.Dir+request.Shell, len(request.Command)); err != nil {
		return hostbridge.RunGrant{}, err
	}
	result := a.analyze(ctx, request)
	if request.Network {
		result.Parts = append(result.Parts, cmdclass.Part{Text: "命令申请联网", Capability: cmdclass.Egress, Note: "Claude 为这条命令申请了联网"})
	}
	table := a.capabilities.read()
	decision := capabilityDecision(result.Parts, table)
	title := "允许 Claude 在这台电脑上运行命令？"
	if decision.network {
		title = "申请联网：允许这条命令访问网络？"
	}
	message := hostCommandMessage(request, result.Parts, table, decision)
	err := a.decideRequest(ctx, hostApprovalRequest{key: "", permissions: []string{"commands"}, prompt: prompt, parts: result.Parts, command: true},
		request.Command+request.Dir+request.Shell, len(request.Command), title, message)
	if err != nil {
		return hostbridge.RunGrant{}, err
	}
	// The command got here either through the user's yes in the dialog or
	// because the table always allows every part it needs, network included.
	return hostbridge.RunGrant{Network: decision.runNetwork}, nil
}

// approveTool asks about one call to a plugin's tool. "Always" covers that
// plugin for as long as it declares no further permission.
func (a *hostApprovals) approveTool(ctx context.Context, request hostbridge.ToolRequest) error {
	if a.unasked[request.Plugin] {
		return nil
	}
	forceAsk := a.neverAlways[request.Plugin+"/"+request.Tool]
	title, source := "允许 Claude 使用这台电脑上的插件？", ""
	if request.FromView {
		title, source = "允许插件页面使用它的工具？", "\n来源　插件自己的页面"
	}
	prompt := remoteApprovalPrompt{
		Kind:      "tool",
		Plugin:    request.Plugin,
		Tool:      request.Tool,
		Arguments: request.Arguments,
		FromView:  request.FromView,
	}
	if a.forwarded[request.Plugin] {
		return a.approveForwarded(ctx, request, prompt, title, source)
	}
	permissions := a.permissions[request.Plugin]
	footer := "\n\n插件以你的用户权限运行。「始终允许」会记住对这个插件的授权，以后不再询问，所有项目通用；可以在插件页撤销。"
	if forceAsk {
		footer = "\n\n这是敏感操作，不提供「始终允许」，每次都要由你确认。"
	}
	var parts []cmdclass.Part
	needs := ""
	network := false
	for _, c := range cmdclass.PluginCapabilities(permissions) {
		parts = append(parts, cmdclass.Part{Text: request.Plugin + "/" + request.Tool, Capability: c})
		needs += "\n需要　" + cmdclass.Label(c)
		network = network || c == cmdclass.PluginNetwork
	}
	if network {
		// A plugin that reaches the network is asked about as a request for
		// network access; "always" is kept for that plugin like any other.
		title = "申请联网：允许插件「" + request.Plugin + "」访问网络？"
		note := networkNote
		if a.guest[request.Plugin] {
			note = guestNetworkNote
		}
		footer = "\n\n" + note + "\n「始终允许」会记住对这个插件的授权（包括联网），以后不再询问，所有项目通用；可以在插件页撤销。"
		if forceAsk {
			footer = "\n\n" + note + "\n这是敏感操作，不提供「始终允许」，每次都要由你确认。"
		}
	}
	return a.decideRequest(ctx, hostApprovalRequest{key: hostGrantPlugin + request.Plugin, permissions: permissions, forceAsk: forceAsk, prompt: prompt, parts: parts},
		request.Arguments, len(request.Arguments), title,
		"插件「"+request.Plugin+"」\n工具　"+request.Tool+source+needs+"\n\n"+request.Arguments+footer)
}

// unshowableRequest is a request refused before anyone is asked, because the
// dialog could not show it in full.
type unshowableRequest string

func (e unshowableRequest) Error() string { return string(e) }

// decide asks unless key was already allowed. shown is the text the user
// must be able to read in full to judge the request.
func (a *hostApprovals) decide(ctx context.Context, key string, permissions []string, shown string, length int, title, message string, prompt remoteApprovalPrompt) error {
	return a.decideRequest(ctx, hostApprovalRequest{key: key, permissions: permissions, prompt: prompt}, shown, length, title, message)
}

// showable refuses a request the dialog could not show faithfully: one the
// user cannot judge, since control and invisible format characters can
// hide part of it.
func showable(shown string, length int) error {
	if strings.ContainsFunc(shown, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
	}) {
		return unshowableRequest("the request contains control or invisible characters and was not run")
	}
	if length > hostApprovalCommandMax {
		return unshowableRequest("the request is too long to show for approval and was not run; put long content in a file")
	}
	return nil
}

func (a *hostApprovals) decideRequest(ctx context.Context, request hostApprovalRequest, shown string, length int, title, message string) error {
	if err := showable(shown, length); err != nil {
		return err
	}
	forceAsk := request.forceAsk
	prompt := request.prompt
	decision := a.judge(request)
	switch decision.verdict {
	case verdictAllow:
		return nil
	case verdictDeny:
		return hostDenied(decision.reason)
	}
	mode, wait := a.currentPolicy()
	if mode == hostApprovalReturnPending {
		// The caller gets a job id now and reads the answer later.
		hostbridge.HoldCaller(ctx, 0)
	}
	a.dialog.Lock()
	defer a.dialog.Unlock()
	// Another call may have been answered for good while this one waited.
	if decision = a.judge(request); decision.verdict == verdictAllow {
		return nil
	} else if decision.verdict == verdictDeny {
		return hostDenied(decision.reason)
	}
	noAlways := forceAsk || decision.noAlways
	scope, answered, timedOut := a.askUser(ctx, wait, desktop.Question{Title: title, Message: message, NoAlways: noAlways}, prompt)
	switch {
	case timedOut && mode == hostApprovalAllowOnTimeout && decision.allowOnTimeout && !noAlways:
		diagnostics.Log("info", "host-tools", "approval timed out; allowed by the timeout setting")
		return nil
	case timedOut:
		return errHostApprovalTimedOut
	case ctx.Err() != nil && scope != desktop.Once && scope != desktop.Always:
		diagnostics.Log("info", "host-tools", "approval dialog closed: the caller ended first")
		return errHostApprovalCallerGone
	case !answered:
		return errors.New("no approval dialog could be shown on the user's computer, so nothing was run")
	case scope == desktop.Always:
		if noAlways {
			// Taken as once: nothing is remembered.
			break
		}
		if request.command {
			if a.capabilities != nil {
				_ = a.capabilities.allowAlways(decision.asked)
			}
			break
		}
		// Kept for this start even if it cannot be written down.
		a.mu.Lock()
		a.allowed[request.key] = true
		a.mu.Unlock()
		if a.grants != nil {
			_ = a.grants.grant(request.key, request.permissions)
		}
	case scope != desktop.Once:
		diagnostics.Log("info", "host-tools", "approval refused by the user")
		return errHostApprovalRefused
	}
	return nil
}

// judge applies the rules: the classify hook, else the capability table,
// else the default, where what the user always allowed runs and the rest is
// asked about and never runs unanswered. A plugin the user always allowed
// runs whatever its capabilities say, unless the table refuses one of them.
func (a *hostApprovals) judge(request hostApprovalRequest) hostDecision {
	var decision hostDecision
	switch {
	case a.classify != nil:
		decision = a.classify(request)
	case a.capabilities != nil && (request.command || strings.HasPrefix(request.key, hostGrantPlugin)):
		decision = capabilityDecision(request.parts, a.capabilities.read())
	default:
		decision = hostDecision{verdict: verdictAsk}
	}
	if decision.verdict == verdictAsk && !request.forceAsk && !request.command && !decision.noAlways && a.alwaysAllowed(request.key, request.permissions) {
		return hostDecision{verdict: verdictAllow}
	}
	return decision
}

func (a *hostApprovals) currentPolicy() (string, time.Duration) {
	if a.policy == nil {
		return defaultHostApprovalTimeout, defaultHostApprovalWait
	}
	return a.policy()
}

// askUser shows the question, on a remote client's screen if one is
// attached, else here, giving the user wait from when it appears. timedOut
// says the wait passed with no answer.
func (a *hostApprovals) askUser(ctx context.Context, wait time.Duration, q desktop.Question, prompt remoteApprovalPrompt) (scope desktop.Scope, answered, timedOut bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	clock := newApprovalClock(wait, cancel)
	if a.remoteAsk != nil {
		// The remote client shows it as soon as it arrives, and keeps to the
		// deadline it is sent; the clock, a moment earlier, decides.
		clock.start()
		remote, finish := context.WithTimeout(ctx, wait+time.Second)
		scope, answered = a.remoteAsk(remote, prompt)
		finish()
		if answered {
			diagnostics.Log("info", "host-tools", "approval answered on the remote client")
		}
		if !answered && ctx.Err() == nil {
			clock.restart()
		}
	}
	if !answered && ctx.Err() == nil {
		switch {
		case a.ask != nil:
			clock.start()
			scope, answered = a.ask(ctx, q.Title, q.Message)
		case a.askShown != nil:
			scope, answered = a.askShown(ctx, q, clock.start)
		}
	}
	if clock.stop() {
		return desktop.Deny, true, true
	}
	return scope, answered, false
}

func (a *hostApprovals) alwaysAllowed(key string, permissions []string) bool {
	a.mu.Lock()
	allowed := a.allowed[key]
	a.mu.Unlock()
	return allowed || a.grants != nil && a.grants.allowed(key, permissions)
}

func hostApprovalMessage(request hostbridge.CommandRequest) string {
	shellLine := ""
	if request.Shell != "" {
		shellLine = "\nShell　" + request.Shell
	}
	return "项目「" + filepath.Base(request.Project) + "」\n目录　" + request.Dir + shellLine + "\n\n" + request.Command +
		"\n\n命令以你的用户权限运行。「始终允许」会记住对该项目的授权；可以在插件页撤销。"
}

// hostCommandMessage is the dialog for a command judged by capability: the
// command, what each part needs (asked parts marked), and what "always
// allow" would turn on, or, for a request for network access, where it
// goes and what that means.
func hostCommandMessage(request hostbridge.CommandRequest, parts []cmdclass.Part, table hostCapabilityFile, decision hostDecision) string {
	shellLine := ""
	if request.Shell != "" {
		shellLine = "\nShell　" + request.Shell
	}
	footer := "\n\n命令以你的用户权限运行，只能连接你在设置里添加的本机端口和局域网主机。"
	switch {
	case decision.network:
		footer = "\n\n联网目标：\n" + networkTargets(parts) + "\n\n" + networkNote +
			"\n「允许一次」只对这一条命令的这一次运行生效（包括它启动的程序），命令结束后恢复拦截。" +
			"「始终允许」会把" + capabilityLabels(decision.asked) + "改为始终允许：以后申请联网的命令不再询问、直接联网，所有项目通用；可以在设置的能力表里改回询问。"
	case len(decision.asked) > 0:
		footer += "「始终允许」会把" + capabilityLabels(decision.asked) + "改为始终允许，所有项目通用；可以在设置的能力表里撤销。"
	}
	return "项目「" + filepath.Base(request.Project) + "」\n目录　" + request.Dir + shellLine + "\n\n" + request.Command +
		"\n\n这条命令会做（？为需要你确认的）：\n" + partsMessage(parts, table) + footer
}
