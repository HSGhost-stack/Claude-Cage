package hostbridge

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// The answer to the approval decides how the command starts: Prepare sees
// whether this run may reach the network, in the foreground and as a job.
func TestApprovedRunGrantReachesTheProcess(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var seen []RunGrant
	var requests []CommandRequest
	c := Command{
		Dirs: func() []string { return []string{dir} },
		ApproveRun: func(_ context.Context, r CommandRequest) (RunGrant, error) {
			mu.Lock()
			requests = append(requests, r)
			mu.Unlock()
			return RunGrant{Network: r.Network}, nil
		},
		Prepare: func(_ *exec.Cmd, g RunGrant) (bool, error) {
			mu.Lock()
			seen = append(seen, g)
			mu.Unlock()
			return !g.Network, nil
		},
		Jobs: NewJobs(),
	}
	defer c.Jobs.Close()
	if _, err := c.run(context.Background(), commandInput{Command: "exit 0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.run(context.Background(), commandInput{Command: "exit 0", Network: true}); err != nil {
		t.Fatal(err)
	}
	out, err := c.run(context.Background(), commandInput{Command: "exit 0", Network: true, Background: true})
	if err != nil || out.Job == "" {
		t.Fatalf("job: %+v %v", out, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n == 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[0].Network || !seen[1].Network || !seen[2].Network {
		t.Fatalf("grants %+v", seen)
	}
	if !requests[1].Network || requests[0].Network {
		t.Fatalf("requests %+v", requests)
	}
}

func TestBlockedNoticeOnlyForRefusedConnections(t *testing.T) {
	for _, out := range []string{
		"dial tcp 1.1.1.1:443: connectex: An attempt was made to access a socket in a way forbidden by its access permissions.",
		"PermissionError: [WinError 10013] 以一种访问权限不允许的方式做了一个访问套接字的尝试。",
		"curl: (7) Failed to connect to example.com port 443 after 3 ms: Permission denied",
	} {
		notice := blockedNotice("ok\n" + out)
		if !strings.Contains(notice, "network 参数") {
			t.Errorf("no notice for %q", out)
		}
	}
	if !strings.Contains(blockedNotice("dial tcp 1.1.1.1:443: connectex: ... forbidden by its access permissions"), "1.1.1.1:443") {
		t.Error("target not named")
	}
	for _, out := range []string{"", "M  Assets/a.cs", "fatal: unable to access: Could not resolve host"} {
		if blockedNotice(out) != "" {
			t.Errorf("notice for %q", out)
		}
	}
}
