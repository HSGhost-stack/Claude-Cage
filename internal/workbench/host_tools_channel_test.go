package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func TestHostChannelMonitorRecordsBreaksAndAlertsOnce(t *testing.T) {
	var m hostChannelMonitor
	start := time.Now()
	if change := m.record(0, start); change.wentDown || change.cameBack {
		t.Fatalf("healthy start %+v", change)
	}
	if change := m.record(hostbridge.SegmentForward, start); !change.wentDown {
		t.Fatalf("break %+v", change)
	}
	if change := m.record(hostbridge.SegmentForward, start.Add(30*time.Second)); change.alert || change.wentDown {
		t.Fatalf("30 s %+v", change)
	}
	if change := m.record(hostbridge.SegmentBridge, start.Add(61*time.Second)); !change.alert || change.downFor < time.Minute {
		t.Fatalf("past a minute, even on another segment %+v", change)
	}
	if change := m.record(hostbridge.SegmentBridge, start.Add(90*time.Second)); change.alert {
		t.Fatal("alerted twice")
	}
	change := m.record(0, start.Add(100*time.Second))
	if !change.cameBack || change.previous != hostbridge.SegmentBridge || change.downFor != 100*time.Second {
		t.Fatalf("recovery %+v", change)
	}
	if m.down() {
		t.Fatal("still down")
	}
}

func TestHostChannelAlertGoesToTheWindowWithoutHostDetails(t *testing.T) {
	s := &Server{}
	events, unsubscribe := s.notifications.subscribe()
	defer unsubscribe()
	s.alertHostChannel(hostbridge.SegmentForward, time.Now())
	select {
	case ev := <-events:
		data, _ := json.Marshal(ev)
		if ev.Kind != "host_channel_down" || ev.Segment != hostbridge.SegmentForward || strings.Contains(string(data), "127.0.0.1") {
			t.Fatalf("event %s", data)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
}

func TestProbeLocalBridgeNamesTheSegment(t *testing.T) {
	token, _ := hostbridge.NewToken()
	if got := probeLocalBridge(context.Background(), nil, token); got != hostbridge.SegmentBridge {
		t.Fatalf("no bridge: %d", got)
	}
	failing := true
	bridge, err := hostbridge.StartWith(token, hostbridge.Options{Probe: func(context.Context) error {
		if failing {
			return errors.New("no")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := probeLocalBridge(context.Background(), bridge, token); got != hostbridge.SegmentProcess {
		t.Fatalf("programs cannot start: %d", got)
	}
	failing = false
	if got := probeLocalBridge(context.Background(), bridge, token); got != 0 {
		t.Fatalf("healthy: %d", got)
	}
	if got := probeLocalBridge(context.Background(), bridge, "wrong-token-wrong-token-wrong-token"); got != hostbridge.SegmentBridge {
		t.Fatalf("refused token: %d", got)
	}
	_ = bridge.Close()
	if got := probeLocalBridge(context.Background(), bridge, token); got != hostbridge.SegmentBridge {
		t.Fatalf("closed bridge: %d", got)
	}
}

func TestHostChannelRestartsTheBridgeKeepingItsTools(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	token, err := s.hostToolsToken()
	if err != nil {
		t.Fatal(err)
	}
	jobs := hostbridge.NewJobs()
	defer jobs.Close()
	old, err := hostbridge.Start(token, jobs)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tools := &hostTools{ctx: ctx, cancel: cancel, bridge: old, served: []hostbridge.Plugin{jobs}, serving: true}
	if err := s.recoverHostChannel(tools, hostbridge.SegmentBridge); err != nil {
		t.Fatal(err)
	}
	defer tools.bridge.Close()
	if tools.bridge == old {
		t.Fatal("the bridge was not started again")
	}
	if probeLocalBridge(ctx, old, token) != hostbridge.SegmentBridge {
		t.Fatal("the old bridge still answers")
	}
	if probeLocalBridge(ctx, tools.bridge, token) != 0 {
		t.Fatal("the new bridge does not answer")
	}
	if !tools.bridge.BaseToolNames()["command_job"] {
		t.Fatal("the new bridge lost its tools")
	}
	// Recovery of a program that cannot start leaves everything as it is.
	current := tools.bridge
	if err := s.recoverHostChannel(tools, hostbridge.SegmentProcess); err != nil || tools.bridge != current {
		t.Fatalf("process segment: %v", err)
	}
}

func TestHostChannelCheckFallsBackToTheBridgeAlone(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	token, _ := s.hostToolsToken()
	bridge, err := hostbridge.StartWith(token, hostbridge.Options{Probe: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tools := &hostTools{ctx: ctx, cancel: cancel, bridge: bridge}
	var sent map[string]any
	s.hostChannelProbe = func(_ context.Context, request []byte) (int, error) {
		_ = json.Unmarshal(request, &sent)
		return hostbridge.SegmentForward, nil
	}
	if segment, known := s.checkHostChannel(tools); !known || segment != hostbridge.SegmentForward {
		t.Fatalf("segment %d known %v", segment, known)
	}
	if sent["token"] != token || sent["local"] != float64(0) || sent["port"] != float64(hostToolsPort) {
		t.Fatalf("request %v", sent)
	}
	// An environment that cannot be reached says nothing about the tools.
	s.hostChannelProbe = func(context.Context, []byte) (int, error) { return 0, errors.New("unreachable") }
	if _, known := s.checkHostChannel(tools); known {
		t.Fatal("an unreachable environment was taken as a verdict")
	}
	_ = bridge.Close()
	if segment, known := s.checkHostChannel(tools); !known || segment != hostbridge.SegmentBridge {
		t.Fatalf("a dead bridge is known from here: %d %v", segment, known)
	}
}

func TestHostToolsProbeInputKeepsTheTokenOffTheCommandLine(t *testing.T) {
	input := hostToolsProbeInput([]byte(`{"token":"secret"}`))
	first, _, _ := strings.Cut(input, "\n")
	if !strings.HasPrefix(first, "REQUEST = ") || !strings.Contains(first, "secret") || !strings.Contains(input, "def main(") {
		t.Fatalf("input %q", first)
	}
}

// runProbeScript runs the guest probe with python3 in a home of its own.
func runProbeScript(t *testing.T, home string, request map[string]any) map[string]any {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	data, _ := json.Marshal(request)
	cmd := exec.Command(python, "-")
	// Python finds the home folder through USERPROFILE on Windows.
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	cmd.Stdin = strings.NewReader(hostToolsProbeInput(data))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe: %v %s", err, out)
	}
	var verdict map[string]any
	if err := json.Unmarshal(out, &verdict); err != nil {
		t.Fatalf("verdict %s", out)
	}
	return verdict
}

func readProbeStatus(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".local/share/mcp-relay/computer.status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]any
	_ = json.Unmarshal(data, &status)
	return status
}

func listenTestLoopback(t *testing.T) (net.Listener, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener, listener.Addr().(*net.TCPAddr).Port
}

func TestHostToolsProbeScriptFindsEachSegment(t *testing.T) {
	token, _ := hostbridge.NewToken()
	healthy, healthyPort := listenTestLoopback(t)
	failing := false
	go func() {
		_ = http.Serve(healthy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != hostbridge.HealthPath || r.Header.Get("Authorization") != "Bearer "+token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if failing {
				_ = json.NewEncoder(w).Encode(hostbridge.Health{Segment: hostbridge.SegmentProcess})
				return
			}
			_ = json.NewEncoder(w).Encode(hostbridge.Health{OK: true})
		}))
	}()
	home := t.TempDir()
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": healthyPort, "local": 0}); v["ok"] != true {
		t.Fatalf("healthy %v", v)
	}
	if status := readProbeStatus(t, home); status["ok"] != true || status["recovering"] != false {
		t.Fatalf("status %v", status)
	}

	failing = true
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": healthyPort, "local": 0}); v["segment"] != float64(hostbridge.SegmentProcess) {
		t.Fatalf("process %v", v)
	}
	first := readProbeStatus(t, home)["since"]
	time.Sleep(1100 * time.Millisecond)
	runProbeScript(t, home, map[string]any{"token": token, "port": healthyPort, "local": 0})
	if status := readProbeStatus(t, home); status["since"] != first || status["recovering"] != true {
		t.Fatalf("a continuing break moved its start: %v, was %v", status, first)
	}
	failing = false

	// Nothing listening: the forward is missing.
	closed, closedPort := listenTestLoopback(t)
	_ = closed.Close()
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": closedPort, "local": 0}); v["segment"] != float64(hostbridge.SegmentForward) {
		t.Fatalf("no forward %v", v)
	}

	// Accepted and closed at once: nothing answers behind the forward. The
	// bridge answers here, so the forward points nowhere.
	dropping, droppingPort := listenTestLoopback(t)
	go func() {
		for {
			conn, err := dropping.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": droppingPort, "local": 0}); v["segment"] != float64(hostbridge.SegmentForward) {
		t.Fatalf("dropped with a healthy bridge %v", v)
	}
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": droppingPort, "local": hostbridge.SegmentBridge}); v["segment"] != float64(hostbridge.SegmentBridge) {
		t.Fatalf("dropped with a dead bridge %v", v)
	}

	// A relay endpoint holding another token is broken in the environment.
	endpoint := filepath.Join(home, ".config/mcp-relay/computer.json")
	_ = os.MkdirAll(filepath.Dir(endpoint), 0o700)
	stale, _ := json.Marshal(map[string]any{"url": "http://127.0.0.1:18962/", "headers": map[string]string{"Authorization": "Bearer old"}})
	_ = os.WriteFile(endpoint, stale, 0o600)
	if v := runProbeScript(t, home, map[string]any{"token": token, "port": healthyPort, "local": 0}); v["segment"] != float64(hostbridge.SegmentRelay) {
		t.Fatalf("stale relay %v", v)
	}
	data, _ := os.ReadFile(filepath.Join(home, ".local/share/mcp-relay/computer.status.json"))
	if strings.Contains(string(data), token) || strings.Contains(string(data), "127.0.0.1") {
		t.Fatalf("the status holds host details: %s", data)
	}
}

// relayWith starts the relay on endpoint settings, returning a function that
// sends one request and waits for the reply to it.
func relayWith(t *testing.T, settings map[string]any) func(message string, id float64, within time.Duration) (map[string]any, time.Duration) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	dir := t.TempDir()
	relay := filepath.Join(dir, "relay.py")
	endpoint := filepath.Join(dir, "endpoint.json")
	data, _ := json.Marshal(settings)
	_ = os.WriteFile(relay, []byte(hostToolsRelayScript), 0o600)
	_ = os.WriteFile(endpoint, data, 0o600)
	cmd := exec.Command(python, relay, endpoint)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := make(chan []byte, 16)
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				close(lines)
				return
			}
			lines <- line
		}
	}()
	return func(message string, id float64, within time.Duration) (map[string]any, time.Duration) {
		t.Helper()
		start := time.Now()
		if _, err := stdin.Write([]byte(message + "\n")); err != nil {
			t.Fatal(err)
		}
		deadline := time.After(within)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatal("the relay ended")
				}
				var reply map[string]any
				if json.Unmarshal(line, &reply) == nil && reply["id"] == id {
					return reply, time.Since(start)
				}
			case <-deadline:
				t.Fatalf("no reply to %s within %v", message, within)
			}
		}
	}
}

func writeChannelStatus(t *testing.T, path string, ok bool, segment int) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"ok": ok, "segment": segment, "checked": time.Now().Unix()})
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRelayAnswersAtOnceWhileTheWayIsBroken(t *testing.T) {
	status := filepath.Join(t.TempDir(), "computer.status.json")
	writeChannelStatus(t, status, false, hostbridge.SegmentForward)
	// The endpoint would hang: nothing ever answers there.
	silent, port := listenTestLoopback(t)
	go func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
		}
	}()
	exchange := relayWith(t, map[string]any{"url": fmt.Sprintf("http://127.0.0.1:%d/", port), "status": status})
	reply, took := exchange(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 1, 5*time.Second)
	message, _ := json.Marshal(reply["error"])
	if took > 3*time.Second || !strings.Contains(string(message), "第 2 段") || !strings.Contains(string(message), "端口转发") {
		t.Fatalf("reply %s after %v", message, took)
	}
	for _, word := range []string{"127.0.0.1", strconv.Itoa(port)} {
		if strings.Contains(string(message), word) {
			t.Fatalf("the error names %s: %s", word, message)
		}
	}

	// A request already waiting ends once a newer check finds the way broken.
	writeChannelStatus(t, status, true, 0)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		writeChannelStatus(t, status, false, hostbridge.SegmentBridge)
	}()
	reply, took = exchange(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run_command","arguments":{}}}`, 2, 15*time.Second)
	message, _ = json.Marshal(reply["error"])
	if !strings.Contains(string(message), "第 3 段") || took > 10*time.Second {
		t.Fatalf("in flight: %s after %v", message, took)
	}
}

func TestRelayNamesTheMissingForward(t *testing.T) {
	closed, port := listenTestLoopback(t)
	_ = closed.Close()
	exchange := relayWith(t, map[string]any{"url": fmt.Sprintf("http://127.0.0.1:%d/", port)})
	reply, _ := exchange(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`, 9, 10*time.Second)
	message, _ := json.Marshal(reply["error"])
	if !strings.Contains(string(message), "第 2 段") {
		t.Fatalf("reply %s", message)
	}
}

func TestHostChannelBreaksAreLoggedMendedAndAlerted(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	events, unsubscribe := s.notifications.subscribe()
	defer unsubscribe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tools := &hostTools{ctx: ctx, cancel: cancel, serving: true}
	start := time.Now()
	// A program that cannot start: nothing to restart, but still noted.
	s.noteHostChannel(tools, hostbridge.SegmentProcess, start)
	if view := s.hostChannelView(tools); view == nil || view.OK || view.Segment != hostbridge.SegmentProcess || view.Since == "" {
		t.Fatalf("view %+v", view)
	}
	if !tools.recovered.Equal(start) {
		t.Fatal("no repair was tried")
	}
	s.noteHostChannel(tools, hostbridge.SegmentProcess, start.Add(5*time.Second))
	if !tools.recovered.Equal(start) {
		t.Fatal("repaired again within the gap")
	}
	select {
	case ev := <-events:
		t.Fatalf("alerted early: %+v", ev)
	default:
	}
	s.noteHostChannel(tools, hostbridge.SegmentProcess, start.Add(61*time.Second))
	select {
	case ev := <-events:
		if ev.Kind != "host_channel_down" {
			t.Fatalf("event %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("not alerted after a minute")
	}
	s.noteHostChannel(tools, 0, start.Add(70*time.Second))
	if view := s.hostChannelView(tools); !view.OK || view.Since != "" {
		t.Fatalf("after recovery %+v", view)
	}
}
