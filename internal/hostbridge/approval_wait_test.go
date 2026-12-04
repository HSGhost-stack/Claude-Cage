package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func shortHandOff(t *testing.T, d time.Duration) {
	t.Helper()
	previous := handOffAfter
	handOffAfter = d
	t.Cleanup(func() { handOffAfter = previous })
}

func TestApprovalAnsweredInTimeIsNotHandedOff(t *testing.T) {
	approval := startApproval(context.Background(), func(context.Context) error { return nil })
	answered, err := approval.await(context.Background(), time.Second)
	if !answered || err != nil {
		t.Fatalf("answered %v err %v", answered, err)
	}
}

func TestHoldCallerHandsOffAtOnce(t *testing.T) {
	release := make(chan struct{})
	approval := startApproval(context.Background(), func(ctx context.Context) error {
		HoldCaller(ctx, 0)
		<-release
		return nil
	})
	defer close(release)
	start := time.Now()
	answered, _ := approval.await(context.Background(), time.Minute)
	if answered || time.Since(start) > 5*time.Second {
		t.Fatalf("answered %v after %v", answered, time.Since(start))
	}
	// Outside a call that can be handed off it does nothing.
	HoldCaller(context.Background(), 0)
}

func TestCallerLeavingEndsTheApproval(t *testing.T) {
	ended := make(chan struct{})
	approval := startApproval(context.Background(), func(ctx context.Context) error {
		<-ctx.Done()
		close(ended)
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if answered, err := approval.await(ctx, time.Minute); !answered || err == nil {
		t.Fatalf("answered %v err %v", answered, err)
	}
	<-ended
}

func TestCommandAwaitingApprovalBecomesAJob(t *testing.T) {
	shortHandOff(t, 50*time.Millisecond)
	dir := t.TempDir()
	answer := make(chan error)
	jobs := NewJobs()
	defer jobs.Close()
	command := Command{
		Dirs:    func() []string { return []string{dir} },
		Approve: func(ctx context.Context, _ CommandRequest) error { return <-answer },
		Jobs:    jobs,
	}
	ctx := context.Background()
	pending, err := command.run(ctx, commandInput{Command: "echo approved"})
	if err != nil || !pending.AwaitingApproval || !pending.Running || pending.Job == "" || !strings.Contains(pending.Message, pending.Job) {
		t.Fatalf("pending %+v err %v", pending, err)
	}
	now, _, err := jobs.read(ctx, jobInput{Job: pending.Job})
	if err != nil || !now.AwaitingApproval || !now.Running {
		t.Fatalf("while asking %+v err %v", now, err)
	}
	answer <- nil
	done, _, err := jobs.read(ctx, jobInput{Job: pending.Job, Wait: 20})
	if err != nil || done.Running || done.AwaitingApproval || !strings.Contains(done.Output, "approved") {
		t.Fatalf("after approval %+v err %v", done, err)
	}

	refused, err := command.run(ctx, commandInput{Command: "echo never"})
	if err != nil || !refused.AwaitingApproval {
		t.Fatalf("second pending %+v err %v", refused, err)
	}
	answer <- errors.New("the user did not approve this request")
	_, _, err = jobs.read(ctx, jobInput{Job: refused.Job, Wait: 20})
	if err == nil || !strings.Contains(err.Error(), "did not approve") {
		t.Fatalf("refusal %v", err)
	}
}

func TestStoppingAJobAwaitingApprovalEndsTheQuestion(t *testing.T) {
	shortHandOff(t, 20*time.Millisecond)
	dir := t.TempDir()
	asked := make(chan struct{})
	jobs := NewJobs()
	defer jobs.Close()
	command := Command{
		Dirs: func() []string { return []string{dir} },
		Approve: func(ctx context.Context, _ CommandRequest) error {
			<-ctx.Done()
			close(asked)
			return errors.New("the user did not approve this request")
		},
		Jobs: jobs,
	}
	pending, err := command.run(context.Background(), commandInput{Command: "echo x"})
	if err != nil || !pending.AwaitingApproval {
		t.Fatalf("pending %+v err %v", pending, err)
	}
	_, _, err = jobs.read(context.Background(), jobInput{Job: pending.Job, Stop: true})
	if !errors.Is(err, errStoppedBeforeApproval) {
		t.Fatalf("stopped %v", err)
	}
	<-asked
}

func TestWithoutJobsTheCallWaitsForTheAnswer(t *testing.T) {
	shortHandOff(t, 10*time.Millisecond)
	dir := t.TempDir()
	command := Command{
		Dirs: func() []string { return []string{dir} },
		Approve: func(context.Context, CommandRequest) error {
			time.Sleep(100 * time.Millisecond)
			return nil
		},
	}
	out, err := command.run(context.Background(), commandInput{Command: "echo waited"})
	if err != nil || out.AwaitingApproval || !strings.Contains(out.Output, "waited") {
		t.Fatalf("out %+v err %v", out, err)
	}
}

func TestCommandScrubsOutputAndRestoresPaths(t *testing.T) {
	dir := t.TempDir()
	scrub := NewScrubber(func() HostIdentity { return HostIdentity{Users: []string{"zelda"}, Homes: []string{dir}} })
	var approved CommandRequest
	token, _ := NewToken()
	bridge, err := Start(token, Command{
		Dirs:    func() []string { return []string{dir} },
		Approve: func(_ context.Context, r CommandRequest) error { approved = r; return nil },
		Scrub:   scrub,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := bridge.connect(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{
		"command": "echo '{{HOST_HOME}}/sub zelda {{HOST_USER}}'",
	}})
	if err != nil || result.IsError {
		t.Fatalf("call %v %+v", err, result)
	}
	if approved.Command != "echo '"+filepath.ToSlash(dir)+"/sub zelda {{HOST_USER}}'" {
		t.Fatalf("approved %q", approved.Command)
	}
	text, _ := json.Marshal(result.StructuredContent)
	if strings.Contains(string(text), dir) || strings.Contains(string(text), filepath.ToSlash(dir)) || strings.Contains(string(text), "zelda") ||
		!strings.Contains(string(text), "{{HOST_HOME}}/sub {{HOST_USER}} {{HOST_USER}}") {
		t.Fatalf("output %s", text)
	}
}

func TestPluginCallAwaitingApprovalBecomesAJob(t *testing.T) {
	shortHandOff(t, 50*time.Millisecond)
	root := t.TempDir()
	writePlugin(t, root, "repeater", "plain")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	answer := make(chan error, 1)
	askedFor := make(chan ToolRequest, 1)
	jobs := NewJobs()
	defer jobs.Close()
	scrub := NewScrubber(func() HostIdentity { return HostIdentity{Users: []string{"zelda"}, Homes: []string{"/home/zelda"}} })
	jobs.Scrub = scrub
	plugins, failures := LoadPlugins(ctx, root, LoadOptions{Jobs: jobs, Scrub: scrub, Approve: func(_ context.Context, request ToolRequest) error {
		askedFor <- request
		return <-answer
	}})
	if len(failures) != 0 || len(plugins) != 1 {
		t.Fatalf("plugins %d, failures %v", len(plugins), failures)
	}
	defer plugins[0].Close()
	token, _ := NewToken()
	bridge, err := Start(token, jobs, plugins[0])
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	session, err := bridge.connect(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "repeat_text", Arguments: map[string]string{"text": "{{HOST_HOME}}/a "}})
	if err != nil {
		t.Fatal(err)
	}
	pendingText, _ := json.Marshal(result.Content)
	if !strings.Contains(string(pendingText), "job-1") {
		t.Fatalf("pending %s", pendingText)
	}
	if asked := <-askedFor; !strings.Contains(asked.Arguments, "/home/zelda/a") {
		t.Fatalf("the user was asked about %q", asked.Arguments)
	}
	answer <- nil
	fetched, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "command_job", Arguments: map[string]any{"job": "job-1", "wait_seconds": 20}})
	if err != nil || fetched.IsError {
		t.Fatalf("fetch %v %+v", err, fetched)
	}
	all, _ := json.Marshal(fetched)
	if strings.Contains(string(all), "zelda") || !strings.Contains(string(all), "{{HOST_HOME}}/a {{HOST_HOME}}/a") {
		t.Fatalf("fetched %s", all)
	}
}

func TestHealthReportsTheProcessSegment(t *testing.T) {
	token, _ := NewToken()
	failing := true
	bridge, err := StartWith(token, Options{Probe: func(context.Context) error {
		if failing {
			return errors.New("cannot start")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	if health := bridge.Health(context.Background()); health.OK || health.Segment != SegmentProcess {
		t.Fatalf("health %+v", health)
	}
	failing = false
	if health := bridge.Health(context.Background()); !health.OK {
		t.Fatalf("health %+v", health)
	}
}

func TestProbeProcessStartsAProgram(t *testing.T) {
	if err := probeProcess(context.Background()); err != nil {
		t.Fatal(err)
	}
}
