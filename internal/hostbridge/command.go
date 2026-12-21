package hostbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultCommandTimeout = 2 * time.Minute
	maxCommandTimeout     = 30 * time.Minute
	commandOutputLimit    = 64 << 10
	jobRingBufferLimit    = 256 << 10

	defaultBackgroundTimeout = 30 * time.Minute
	maxBackgroundTimeout     = 6 * time.Hour
)

// Command runs shell commands on this computer.
//
// Dirs reports the directories a command may start in; the first is the
// default. This limits where a command starts, not what it can reach: a
// command runs with the user's own permissions.
//
// MapDir, if set, turns the directory a caller names into this computer's
// spelling of it, for callers that see the same directory under another path.
//
// Approve, if set, is asked before each command and refuses it by returning
// an error, whose text the caller sees.
//
// Jobs, if set, lets a command run in the background: the call returns at
// once and the caller reads the outcome later. Without it every call waits.
// With it, a call whose approval takes longer than HandOffAfter returns a
// job id too, and the job runs the command once the user allows it.
//
// Scrub, if set, hides this computer's details in what the caller gets
// back and turns placeholders the caller wrote back into paths first.
//
// ApproveRun, if set, is asked in place of Approve and also says how the
// approved command runs: with network access for this one run, or not.
// Prepare, if set, adjusts each command's process before it starts, given
// that answer: the egress protection starts commands without network
// access under a marked token, and reports marked so that a connection
// refused during the run is explained to the caller.
type Command struct {
	Dirs       func() []string
	MapDir     func(string) string
	Approve    func(context.Context, CommandRequest) error
	ApproveRun func(context.Context, CommandRequest) (RunGrant, error)
	Prepare    func(*exec.Cmd, RunGrant) (marked bool, err error)
	Jobs       *Jobs
	Scrub      *Scrubber
}

// RunGrant is how an approved command may run.
type RunGrant struct {
	// Network lets this one run, and the programs it starts, reach the
	// network; the user approved it for this run only.
	Network bool
}

// CommandRequest is one command awaiting approval. Dir is the directory it
// would run in and Project the allowed directory that contains it, both with
// symlinks resolved. Shell is the shell that will run it, the default one
// already chosen; it is empty only on macOS and Linux, where the user's own
// shell runs it. Command is what the caller wrote, without the encoding
// setup PowerShell commands are started with.
type CommandRequest struct {
	Command string
	Shell   string
	Dir     string
	Project string
	// Network says the caller asks for network access for this run.
	Network bool
}

type commandInput struct {
	Command        string `json:"command" jsonschema:"the shell command to run"`
	Shell          string `json:"shell,omitempty" jsonschema:"optional shell name; omit or use default for the system shell (on Windows pwsh when installed, otherwise powershell), or choose bash, sh, zsh on Unix or powershell, pwsh, bash, cmd on Windows"`
	Dir            string `json:"dir,omitempty" jsonschema:"absolute directory to run in; defaults to the first project directory"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"stop the command after this many seconds; default 120, at most 1800; a background command defaults to 1800, at most 21600"`
	Background     bool   `json:"background,omitempty" jsonschema:"return at once with a job id instead of waiting; use for builds, test suites and anything that may take more than a minute, then read the result with command_job"`
	Network        bool   `json:"network,omitempty" jsonschema:"set true when the command must reach the internet or hosts other than the allowed local ports; the user is asked to approve network access for this one run, and without it such connections are blocked"`
}

type commandOutput struct {
	Job          string `json:"job,omitempty"`
	Running      bool   `json:"running,omitempty"`
	ExitCode     int    `json:"exit_code"`
	Output       string `json:"output"`
	Truncated    bool   `json:"truncated,omitempty"`
	TimedOut     bool   `json:"timed_out,omitempty"`
	NextOffset   int    `json:"next_offset,omitempty"`
	SkippedBytes int    `json:"skipped_bytes,omitempty"`
	// AwaitingApproval says the job waits for the user's answer, and
	// Message what the caller should do meanwhile.
	AwaitingApproval bool   `json:"awaiting_approval,omitempty"`
	Message          string `json:"message,omitempty"`
	Warning          string `json:"warning,omitempty"`
}

func (c Command) tool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "run_command",
		Description: "Run a shell command on the user's computer and return its combined output and exit code." + shellNote,
	}
}

// Tools reports the model tool names registered by Command.
func (c Command) Tools() []string {
	if c.Jobs != nil {
		return []string{"run_command", "command_job"}
	}
	return []string{"run_command"}
}

// Prompts reports the prompt names registered by Command.
func (c Command) Prompts() []string {
	return []string{"commands"}
}

// PromptList describes the prompts registered by Command.
func (c Command) PromptList() []PromptInfo {
	return []PromptInfo{{Name: "commands", Description: "Run a shell command on this computer."}}
}

// Register adds the run_command tool and its slash prompt.
func (c Command) Register(server *mcp.Server) {
	mcp.AddTool(server, c.tool(), func(ctx context.Context, _ *mcp.CallToolRequest, in commandInput) (*mcp.CallToolResult, commandOutput, error) {
		in.Command, in.Dir = c.Scrub.Restore(in.Command), c.Scrub.Restore(in.Dir)
		out, err := c.run(ctx, in)
		out.Output, out.Message = c.Scrub.Scrub(out.Output), c.Scrub.Scrub(out.Message)
		return nil, out, c.Scrub.ScrubError(err)
	})
	if c.Jobs != nil {
		c.Jobs.register(server)
	}
	if prompt, handler := buildPluginPrompt("commands", "Run Command", "Run a shell command on this computer.", c.Tools()); prompt != nil {
		server.AddPrompt(prompt, handler)
	}
}

func (c Command) run(ctx context.Context, in commandInput) (commandOutput, error) {
	if strings.TrimSpace(in.Command) == "" {
		return commandOutput{}, errors.New("command is empty")
	}
	shell, err := normalizeShell(in.Shell)
	if err != nil {
		return commandOutput{}, err
	}
	if shell == "" {
		// Chosen once, so the approval, the classification and the run
		// all see the shell that runs the command.
		shell = defaultShell()
	}
	dir, project, err := c.resolveDir(in.Dir)
	if err != nil {
		return commandOutput{}, err
	}
	timeout := defaultCommandTimeout
	if in.TimeoutSeconds > 0 {
		timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, maxCommandTimeout)
	}
	if in.Background {
		if c.Jobs == nil {
			return commandOutput{}, errors.New("background commands are not available")
		}
		timeout = defaultBackgroundTimeout
		if in.TimeoutSeconds > 0 {
			timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, maxBackgroundTimeout)
		}
	}
	// grant is written before the approval ends and read only after.
	var grant RunGrant
	if c.Approve != nil || c.ApproveRun != nil {
		request := CommandRequest{Command: in.Command, Shell: shell, Dir: dir, Project: project, Network: in.Network}
		approval := startApproval(ctx, func(ctx context.Context) error {
			if c.ApproveRun != nil {
				g, err := c.ApproveRun(ctx, request)
				grant = g
				return err
			}
			return c.Approve(ctx, request)
		})
		var limit time.Duration
		if c.Jobs != nil {
			limit = handOffAfter
		}
		answered, err := approval.await(ctx, limit)
		if !answered {
			// The user is still deciding: the job runs the command once
			// allowed, and the caller reads the outcome with command_job.
			return c.Jobs.startApproved(approval, func(ctx context.Context, output *jobBuffer) (commandOutput, *mcp.CallToolResult, error) {
				result, err := execute(ctx, runSpec{in.Command, shell, dir, timeout, grant, c.Prepare}, output)
				return result, nil, err
			})
		}
		if err != nil {
			return commandOutput{}, err
		}
	}
	spec := runSpec{in.Command, shell, dir, timeout, grant, c.Prepare}
	if in.Background {
		return c.Jobs.start(spec)
	}
	output := &cappedBuffer{limit: commandOutputLimit}
	return execute(ctx, spec, output)
}

// runSpec is one command to run and how.
type runSpec struct {
	command, shell, dir string
	timeout             time.Duration
	grant               RunGrant
	prepare             func(*exec.Cmd, RunGrant) (bool, error)
}

type commandOutputSink interface {
	Write([]byte) (int, error)
	String() string
	truncated() bool
}

// execute runs the command until it exits, the timeout passes or ctx ends,
// collecting its output in output, which may be read meanwhile.
func execute(ctx context.Context, spec runSpec, output commandOutputSink) (commandOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, spec.timeout)
	defer cancel()

	cmd, err := shellCommand(spec.command, spec.shell)
	if err != nil {
		return commandOutput{}, err
	}
	cmd.Dir = spec.dir
	marked := false
	if spec.prepare != nil {
		if marked, err = spec.prepare(cmd, spec.grant); err != nil {
			return commandOutput{}, err
		}
	}
	// Output reaches the sink, and so the caller, as UTF-8.
	decoder := newOutputDecoder(output, outputCodec())
	cmd.Stdout, cmd.Stderr = decoder, decoder
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return commandOutput{}, err
	}
	checkGroup := observeCommandGroup(cmd.Process)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		// The command may have started children that hold the output open,
		// so end the whole tree rather than only the shell. Retry briefly
		// while waiting so a descendant that was mid-fork when the first
		// signal arrived does not survive and hold the output pipe open.
		killTree(cmd)
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		retries := 0
	waitLoop:
		for {
			select {
			case waitErr = <-done:
				break waitLoop
			case <-ticker.C:
				if retries < 5 {
					retries++
					killTree(cmd)
				}
			}
		}
	}

	decoder.Flush()
	result := commandOutput{Output: output.String(), Truncated: output.truncated()}
	if marked {
		result.Message = blockedNotice(result.Output)
	}
	// Freeze the command outcome before checking for surviving processes.
	// Checking also releases the Windows accounting handle, even on timeout.
	ctxErr := ctx.Err()
	remaining := checkGroup != nil && checkGroup()
	if ctxErr != nil {
		result.TimedOut = errors.Is(ctxErr, context.DeadlineExceeded)
		result.ExitCode = -1
		return result, nil
	}
	var exit *exec.ExitError
	switch {
	case waitErr == nil || errors.Is(waitErr, exec.ErrWaitDelay):
	case errors.As(waitErr, &exit):
		result.ExitCode = exit.ExitCode()
	default:
		return result, waitErr
	}
	// The shell has exited. Any surviving group members are outside the
	// completed command's control, including when polled via command_job.
	if remaining {
		result.Warning = "The command exited, but processes it started were still running on this computer. They are not managed by command_job."
	}
	return result, nil
}

// resolveDir returns the directory to run in and the allowed directory that
// contains it, refusing one outside Dirs.
func (c Command) resolveDir(requested string) (dir, project string, err error) {
	dirs := c.Dirs()
	if len(dirs) == 0 {
		return "", "", errors.New("no project directory is available")
	}
	if requested == "" {
		requested = dirs[0]
	} else if c.MapDir != nil {
		requested = c.MapDir(requested)
	}
	if !filepath.IsAbs(requested) {
		return "", "", fmt.Errorf("dir must be an absolute path: %s", requested)
	}
	// Symlinks are resolved on both sides so a link inside a project
	// directory cannot stand in for somewhere outside it.
	real, err := filepath.EvalSymlinks(requested)
	if err != nil {
		return "", "", err
	}
	for _, allowed := range dirs {
		root, err := filepath.EvalSymlinks(allowed)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(root, real); err == nil && filepath.IsLocal(rel) {
			return real, root, nil
		}
	}
	return "", "", fmt.Errorf("dir is outside the project directories: %s", requested)
}

// cappedBuffer keeps the start and the end of the output, since the end
// usually holds the error and the start says what ran.
type cappedBuffer struct {
	limit   int
	mu      sync.Mutex
	head    bytes.Buffer
	tail    []byte
	dropped bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(p)
	headLimit, tailLimit := b.limit/4, b.limit-b.limit/4
	if room := headLimit - b.head.Len(); room > 0 {
		n := min(room, len(p))
		b.head.Write(p[:n])
		p = p[n:]
	}
	b.tail = append(b.tail, p...)
	if over := len(b.tail) - tailLimit; over > 0 {
		b.tail = append(b.tail[:0], b.tail[over:]...)
		b.dropped = true
	}
	return written, nil
}

func (b *cappedBuffer) truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.dropped {
		return b.head.String() + string(b.tail)
	}
	return b.head.String() + "\n[... output truncated ...]\n" + string(b.tail)
}

// blockedSignatures are how programs report a connection Windows refused
// (WSAEACCES, 10013): what the egress filters do to a marked command.
var blockedSignatures = []string{
	"10013",
	"forbidden by its access permissions",
	"以一种访问权限不允许的方式",
	"wsaeacces",
}

// blockedNotice tells the caller that a run without network access tried to
// reach the network and was refused, so it is not taken for a network
// fault. The target is named when the line shows one; the caller's copy is
// scrubbed like any output.
func blockedNotice(output string) string {
	lower := strings.ToLower(output)
	for _, line := range strings.Split(lower, "\n") {
		hit := false
		for _, signature := range blockedSignatures {
			hit = hit || strings.Contains(line, signature)
		}
		if !hit && !(strings.Contains(line, "failed to connect") && strings.Contains(line, "permission denied")) {
			continue
		}
		target := ""
		if m := blockedTarget.FindString(line); m != "" {
			target = "（目标 " + m + "）"
		}
		return "这条命令尝试联网被拦截了" + target + "；这不是网络故障。需要联网，请带上 network 参数重新执行，用户批准后这一次运行才能联网。"
	}
	return ""
}

var blockedTarget = regexp.MustCompile(`(?:\[[0-9a-f:]+\]|[0-9]{1,3}(?:\.[0-9]{1,3}){3}|[a-z0-9][a-z0-9.-]*\.[a-z]{2,})(?::[0-9]{1,5})`)
