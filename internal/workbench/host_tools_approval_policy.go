package workbench

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
)

// What happens when nobody answers an approval dialog in time. One setting
// covers every project.
const (
	// hostApprovalReturnPending hands the caller a job id as soon as the
	// dialog is needed; no answer by the end of the wait is a refusal.
	hostApprovalReturnPending = "pending"
	// hostApprovalAllowOnTimeout lets an unanswered request run, but only one
	// whose verdict allows it (see hostDecision.allowOnTimeout); any other is
	// refused.
	hostApprovalAllowOnTimeout = "allow"
	// hostApprovalDenyOnTimeout refuses an unanswered request.
	hostApprovalDenyOnTimeout = "deny"

	defaultHostApprovalTimeout = hostApprovalReturnPending
)

// The time the user has to answer, counted from when the dialog appears.
const (
	defaultHostApprovalWait = 2 * time.Minute
	minHostApprovalWait     = 30 * time.Second
	maxHostApprovalWait     = 30 * time.Minute
	// hostApprovalShowGrace bounds how long a dialog may take to appear
	// before its wait is counted anyway.
	hostApprovalShowGrace = 30 * time.Second
)

func validHostApprovalTimeout(mode string) bool {
	return mode == hostApprovalReturnPending || mode == hostApprovalAllowOnTimeout || mode == hostApprovalDenyOnTimeout
}

// hostApprovalPolicy reads the timeout mode and the wait from preferences,
// falling back to the defaults for values never set or out of range.
func hostApprovalPolicy(p Preferences) (mode string, wait time.Duration) {
	mode = p.HostApprovalTimeout
	if !validHostApprovalTimeout(mode) {
		mode = defaultHostApprovalTimeout
	}
	wait = time.Duration(p.HostApprovalWaitSeconds) * time.Second
	if wait < minHostApprovalWait || wait > maxHostApprovalWait {
		wait = defaultHostApprovalWait
	}
	return mode, wait
}

// validateHostApprovalSettings checks what the user asks to save.
func validateHostApprovalSettings(mode *string, waitSeconds *int) error {
	if mode != nil && !validHostApprovalTimeout(*mode) {
		return errors.New("超时处理方式只能是返回等待确认、超时默认放行或超时默认拒绝")
	}
	if waitSeconds != nil {
		wait := time.Duration(*waitSeconds) * time.Second
		if wait < minHostApprovalWait || wait > maxHostApprovalWait {
			return fmt.Errorf("等待时间须在 %d 秒到 %d 分钟之间", int(minHostApprovalWait/time.Second), int(maxHostApprovalWait/time.Minute))
		}
	}
	return nil
}

// keepHostApprovalPreferences puts the saved approval settings back into
// preferences arriving from a route other than this computer's window, so
// that only the user, there, can change them.
func keepHostApprovalPreferences(next *Preferences, current Preferences) {
	next.HostApprovalTimeout = current.HostApprovalTimeout
	next.HostApprovalWaitSeconds = current.HostApprovalWaitSeconds
	next.HostSearchProvider = current.HostSearchProvider
}

// hostVerdict is what the rules say about a request before anyone is asked.
type hostVerdict int

const (
	// verdictAllow runs the request without asking.
	verdictAllow hostVerdict = iota
	// verdictAsk shows the dialog, with its wait and timeout.
	verdictAsk
	// verdictDeny refuses the request without asking; it never runs by
	// itself, whatever the timeout setting says.
	verdictDeny
)

// hostDecision is a verdict with what goes with it.
type hostDecision struct {
	verdict hostVerdict
	// reason tells the caller why a request was denied.
	reason string
	// allowOnTimeout marks an asked request that may run unanswered when the
	// user chose to allow on timeout. Only the capabilities the user agreed
	// to (deleting files, files outside projects, screen and input) set it.
	allowOnTimeout bool
	// asked are the capabilities an asked request needs; "always allow"
	// turns them on.
	asked []cmdclass.Capability
	// network says the question is a request for network access; noAlways
	// that the dialog offers no "always allow" and none is remembered.
	network  bool
	noAlways bool
	// runNetwork says the run needs network access: a network part asked
	// about, or one the user set to always allow.
	runNetwork bool
}

// hostApprovalRequest is what the rules judge.
type hostApprovalRequest struct {
	// key is what an "always allow" grant is recorded under.
	key         string
	permissions []string
	// forceAsk is a request that must be confirmed every time.
	forceAsk bool
	prompt   remoteApprovalPrompt
	// parts are what the request needs, by capability; command marks a
	// command (whose "always allow" turns capabilities on) rather than a
	// plugin's tool (whose "always allow" is kept for that plugin).
	parts   []cmdclass.Part
	command bool
}

// errHostApprovalTimedOut is an asked request nobody answered in time.
var errHostApprovalTimedOut = errors.New("等待用户确认超时，按拒绝处理，没有执行任何操作")

// errHostApprovalRefused is an asked request the user turned down, with the
// refusal button or the dialog's close box (the refusal is the left button).
var errHostApprovalRefused = errors.New("用户在电脑上拒绝了这次请求（点了「拒绝」或关掉了确认窗口），没有执行任何操作")

// errHostApprovalCallerGone is an asked request whose caller ended before
// the user answered: the dialog was closed and nothing ran.
var errHostApprovalCallerGone = errors.New("发起这次请求的调用已经结束，确认窗口已关闭，没有执行任何操作")

// hostDenied is a request the rules refuse without asking.
func hostDenied(reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "this request is not allowed"
	}
	return errors.New(reason + "; nothing was run")
}

// approvalClock counts a dialog's wait from when it appears, ending the
// dialog once the wait has passed.
type approvalClock struct {
	wait   time.Duration
	expire func()

	mu      sync.Mutex
	timer   *time.Timer
	grace   *time.Timer
	expired bool
	stopped bool
}

func newApprovalClock(wait time.Duration, expire func()) *approvalClock {
	c := &approvalClock{wait: wait, expire: expire}
	// A dialog that never says it appeared still has its wait counted.
	c.grace = time.AfterFunc(hostApprovalShowGrace, c.start)
	return c
}

// start begins the wait; later calls do nothing.
func (c *approvalClock) start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer != nil || c.stopped {
		return
	}
	c.grace.Stop()
	c.timer = time.AfterFunc(c.wait, func() {
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return
		}
		c.expired = true
		c.mu.Unlock()
		c.expire()
	})
}

// restart forgets a started wait, for a dialog shown again elsewhere.
func (c *approvalClock) restart() {
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
}

// stop ends the clock and reports whether the wait had passed.
func (c *approvalClock) stop() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.grace.Stop()
	if c.timer != nil {
		c.timer.Stop()
	}
	return c.expired
}
