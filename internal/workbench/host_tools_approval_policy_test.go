package workbench

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHostApprovalPolicyDefaultsAndRange(t *testing.T) {
	mode, wait := hostApprovalPolicy(Preferences{})
	if mode != hostApprovalReturnPending || wait != 2*time.Minute {
		t.Fatalf("defaults %q %v", mode, wait)
	}
	mode, wait = hostApprovalPolicy(Preferences{HostApprovalTimeout: "allow", HostApprovalWaitSeconds: 45})
	if mode != hostApprovalAllowOnTimeout || wait != 45*time.Second {
		t.Fatalf("saved %q %v", mode, wait)
	}
	for _, seconds := range []int{29, 1801, -1} {
		if _, wait := hostApprovalPolicy(Preferences{HostApprovalWaitSeconds: seconds}); wait != defaultHostApprovalWait {
			t.Fatalf("%d s read as %v", seconds, wait)
		}
	}
	if _, wait := hostApprovalPolicy(Preferences{HostApprovalTimeout: "sometimes", HostApprovalWaitSeconds: 1800}); wait != 30*time.Minute {
		t.Fatalf("30 min read as %v", wait)
	}
	good, bad := "deny", "maybe"
	for _, seconds := range []int{30, 120, 1800} {
		if err := validateHostApprovalSettings(&good, &seconds); err != nil {
			t.Fatalf("%d s refused: %v", seconds, err)
		}
	}
	for _, seconds := range []int{0, 29, 1801} {
		if err := validateHostApprovalSettings(nil, &seconds); err == nil {
			t.Fatalf("%d s accepted", seconds)
		}
	}
	if err := validateHostApprovalSettings(&bad, nil); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}

func TestHostApprovalSettingsChangeOnlyInTheWindow(t *testing.T) {
	next := Preferences{HostApprovalTimeout: "allow", HostApprovalWaitSeconds: 1800}
	keepHostApprovalPreferences(&next, Preferences{HostApprovalTimeout: "deny", HostApprovalWaitSeconds: 60})
	if next.HostApprovalTimeout != "deny" || next.HostApprovalWaitSeconds != 60 {
		t.Fatalf("kept %+v", next)
	}
}

// approvalsWaiting shows a dialog that appears after delay and is never
// answered, with the given mode and wait.
func approvalsWaiting(mode string, wait, delay time.Duration, shownAt *atomic.Int64) *hostApprovals {
	approvals := newHostApprovals()
	approvals.policy = func() (string, time.Duration) { return mode, wait }
	approvals.askShown = func(ctx context.Context, _ desktop.Question, shown func()) (desktop.Scope, bool) {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return desktop.Deny, true
		}
		if shownAt != nil {
			shownAt.Store(time.Now().UnixNano())
		}
		shown()
		<-ctx.Done()
		return desktop.Deny, true
	}
	return approvals
}

var waitingRequest = hostbridge.CommandRequest{Command: "ls", Dir: "/p/a", Project: "/p/a"}

func TestHostApprovalWaitStartsWhenTheDialogAppears(t *testing.T) {
	var shownAt atomic.Int64
	approvals := approvalsWaiting(hostApprovalDenyOnTimeout, 200*time.Millisecond, 300*time.Millisecond, &shownAt)
	start := time.Now()
	err := approvals.approve(context.Background(), waitingRequest)
	if !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("err %v", err)
	}
	if elapsed := time.Since(start); elapsed < 480*time.Millisecond {
		t.Fatalf("timed out %v after the question, before its dialog's own wait", elapsed)
	}
	if after := time.Since(time.Unix(0, shownAt.Load())); after < 180*time.Millisecond {
		t.Fatalf("timed out %v after the dialog appeared", after)
	}
}

func TestHostApprovalQueuedDialogGetsItsOwnWait(t *testing.T) {
	approvals := approvalsWaiting(hostApprovalDenyOnTimeout, 250*time.Millisecond, 0, nil)
	start := time.Now()
	var wait sync.WaitGroup
	ends := make([]time.Duration, 2)
	for i := range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a", Project: "/p/a"})
			if !errors.Is(err, errHostApprovalTimedOut) {
				t.Errorf("err %v", err)
			}
			ends[i] = time.Since(start)
		}()
	}
	wait.Wait()
	last := max(ends[0], ends[1])
	if last < 480*time.Millisecond {
		t.Fatalf("the second dialog's wait was counted while it queued: ended at %v", last)
	}
}

func TestHostApprovalAllowOnTimeoutOnlyForAllowedCapabilities(t *testing.T) {
	approvals := approvalsWaiting(hostApprovalAllowOnTimeout, 50*time.Millisecond, 0, nil)
	// No classification yet: nothing may run unanswered.
	if err := approvals.approve(context.Background(), waitingRequest); !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("unclassified request: %v", err)
	}
	approvals.classify = func(hostApprovalRequest) hostDecision {
		return hostDecision{verdict: verdictAsk, allowOnTimeout: true}
	}
	if err := approvals.approve(context.Background(), waitingRequest); err != nil {
		t.Fatalf("an allowed capability was refused on timeout: %v", err)
	}
	// Deny on timeout ignores the capability's permission.
	approvals.policy = func() (string, time.Duration) { return hostApprovalDenyOnTimeout, 50 * time.Millisecond }
	if err := approvals.approve(context.Background(), waitingRequest); !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("deny on timeout: %v", err)
	}
	// Return-pending refuses too.
	approvals.policy = func() (string, time.Duration) { return hostApprovalReturnPending, 50 * time.Millisecond }
	if err := approvals.approve(context.Background(), waitingRequest); !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("return pending: %v", err)
	}
	// A request that must be confirmed every time never runs unanswered.
	approvals.policy = func() (string, time.Duration) { return hostApprovalAllowOnTimeout, 50 * time.Millisecond }
	approvals.neverAlways["use-cage/workspace_manage_extension"] = true
	err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "use-cage", Tool: "workspace_manage_extension", Arguments: "{}"})
	if !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("a per-call confirmation ran unanswered: %v", err)
	}
}

func TestHostApprovalDenyVerdictNeverAsks(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.policy = func() (string, time.Duration) { return hostApprovalAllowOnTimeout, time.Minute }
	approvals.classify = func(hostApprovalRequest) hostDecision {
		return hostDecision{verdict: verdictDeny, reason: "reading this computer's network details is not allowed", allowOnTimeout: true}
	}
	err := approvals.approve(context.Background(), waitingRequest)
	if err == nil || !strings.Contains(err.Error(), "network details") || asked.Load() != 0 {
		t.Fatalf("err %v asked %d", err, asked.Load())
	}
	// An always-allow grant does not lift a refusal.
	approvals.allowed[hostGrantProject+"/p/a"] = true
	if err := approvals.approve(context.Background(), waitingRequest); err == nil {
		t.Fatal("a granted project ran a denied request")
	}
	approvals.classify = func(hostApprovalRequest) hostDecision { return hostDecision{verdict: verdictAllow} }
	approvals.allowed = map[string]bool{}
	if err := approvals.approve(context.Background(), waitingRequest); err != nil || asked.Load() != 0 {
		t.Fatalf("allow verdict: %v asked %d", err, asked.Load())
	}
}

func TestHostApprovalReturnPendingHandsBackAJobAtOnce(t *testing.T) {
	answer := make(chan desktop.Scope, 1)
	approvals := newHostApprovals()
	approvals.policy = func() (string, time.Duration) { return hostApprovalReturnPending, time.Minute }
	approvals.askShown = func(ctx context.Context, _ desktop.Question, shown func()) (desktop.Scope, bool) {
		shown()
		select {
		case scope := <-answer:
			return scope, true
		case <-ctx.Done():
			return desktop.Deny, true
		}
	}
	dir := t.TempDir()
	jobs := hostbridge.NewJobs()
	defer jobs.Close()
	token, _ := hostbridge.NewToken()
	bridge, err := hostbridge.Start(token, hostbridge.Command{Dirs: func() []string { return []string{dir} }, Approve: approvals.approve, Jobs: jobs})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + bridge.Addr(), HTTPClient: &http.Client{Transport: bearerTransport{token}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	start := time.Now()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"command": "echo approved-later"}})
	if err != nil || result.IsError {
		t.Fatalf("call %v %+v", err, result)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the caller was held %v", time.Since(start))
	}
	structured := result.StructuredContent.(map[string]any)
	if structured["awaiting_approval"] != true || structured["job"] != "job-1" {
		t.Fatalf("result %+v", structured)
	}
	answer <- desktop.Once
	fetched, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "command_job", Arguments: map[string]any{"job": "job-1", "wait_seconds": 20}})
	if err != nil || fetched.IsError || !strings.Contains(fetched.StructuredContent.(map[string]any)["output"].(string), "approved-later") {
		t.Fatalf("fetched %v %+v", err, fetched)
	}
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func TestApprovalClockFallsBackWhenNeverShown(t *testing.T) {
	expired := make(chan struct{})
	clock := newApprovalClock(10*time.Millisecond, func() { close(expired) })
	clock.grace.Reset(20 * time.Millisecond)
	select {
	case <-expired:
	case <-time.After(5 * time.Second):
		t.Fatal("a dialog that never said it appeared was never timed out")
	}
	if !clock.stop() {
		t.Fatal("not reported as expired")
	}
}
