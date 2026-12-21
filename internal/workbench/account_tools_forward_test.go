package workbench

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The command that brings an account network up starts the forward to the
// tools beside the relay, ends it with the relay, and has the relay listen
// on the tools' port inside the namespace.
func TestAccountNetworkCommandForwardsTheTools(t *testing.T) {
	id := strings.Repeat("a", 24)
	line := accountNetworkCommand(id, "net-"+id, "/tmp/socket-x", " --stdin-auth", id)
	port := strconv.Itoa(hostToolsPort)
	for _, want := range []string{
		"/run/account-routes/" + id + "/tools.sock " + port + " & forward=$!",
		"trap 'kill \"$forward\" 2>/dev/null || :' EXIT",
		"/run/account-routes/" + id + "/browser.sock --stdin-auth --tools-port=" + port,
		"sudo ip netns exec net-" + id + " ",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %q in %s", want, line)
		}
	}
	// The forward runs in the environment's own network: it starts before
	// the relay enters the namespace, not inside it.
	if enter := strings.Index(line, "; sudo ip netns exec net-"+id+" "); enter < 0 || strings.Index(line, "& forward=$!") > enter {
		t.Fatal("the forward starts inside the namespace")
	}
	// On standard input, not as an argument: Windows would escape the
	// argument by its own rules, which Git's bash reads differently. The
	// command itself reaches the environment through ssh, unaffected.
	if _, err := exec.LookPath("bash"); err == nil {
		check := exec.Command("bash", "-n")
		check.Stdin = strings.NewReader(line)
		if out, err := check.CombinedOutput(); err != nil {
			t.Fatalf("not a valid command: %v %s", err, out)
		}
	}
}

// The forward carries a connection to its socket to the tools' port, and
// ends once the shell that started it is gone.
func TestAccountToolsForwardCarriesConnections(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the forward runs in the Linux guest")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	tools, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()
	go func() {
		for {
			c, err := tools.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	port := strconv.Itoa(tools.Addr().(*net.TCPAddr).Port)
	dir, err := os.MkdirTemp("", "fwd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "tools.sock")
	script := filepath.Join(dir, "forward.py")
	if err := os.WriteFile(script, []byte(accountToolsForward), 0o600); err != nil {
		t.Fatal(err)
	}
	// A shell starts it in the background, as the account network's command
	// does, and stays until told to end.
	shell := exec.Command("sh", "-c", `python3 -I "$1" "$2" "$3" & read _`, "sh", script, socket, port)
	stdin, _ := shell.StdinPipe()
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	var conn net.Conn
	for i := 0; i < 100; i++ {
		if conn, err = net.Dial("unix", socket); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("socket mode: %v %v", info.Mode(), err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo: %q %v", buf, err)
	}
	conn.Close()
	stdin.Close()
	_ = shell.Wait()
	// Orphaned, it notices within its five-second check and goes.
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the forward outlived its shell")
}
