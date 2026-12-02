package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// hostToolsProbeScript checks the way to the tools from inside the
// environment and records the outcome there for the relay to read.
//
//go:embed host_tools_probe.py
var hostToolsProbeScript string

const (
	// hostChannelInterval is how often the way to the tools is checked.
	hostChannelInterval = 20 * time.Second
	// hostChannelDownInterval is how often while it is broken.
	hostChannelDownInterval = 5 * time.Second
	// hostChannelAlertAfter is how long it may stay broken before the user
	// is told.
	hostChannelAlertAfter = time.Minute
	hostChannelProbeLimit = 15 * time.Second
	// hostChannelRecoveryGap is the least time between two repairs.
	hostChannelRecoveryGap = 15 * time.Second
)

// hostChannelSegmentName says, for the user and the caller, what a segment
// is. Nothing about this computer is in it.
func hostChannelSegmentName(segment int) string {
	switch segment {
	case hostbridge.SegmentRelay:
		return "环境内的中继"
	case hostbridge.SegmentForward:
		return "端口转发"
	case hostbridge.SegmentBridge:
		return "电脑上的工具服务"
	case hostbridge.SegmentProcess:
		return "电脑上启动程序"
	}
	return "未知"
}

// hostChannelMonitor is the latest known state of the way to the tools. It
// outlives a restart of the tools, so how long it has been broken is kept.
type hostChannelMonitor struct {
	mu      sync.Mutex
	known   bool
	segment int
	since   time.Time
	checked time.Time
	alerted bool
}

// hostChannelChange is what one check changed.
type hostChannelChange struct {
	wentDown, cameBack, alert bool
	// downFor is how long it was or has been broken.
	downFor time.Duration
	// previous is the segment that was broken before this check.
	previous int
}

// record notes the outcome of a check; segment 0 is healthy.
func (m *hostChannelMonitor) record(segment int, now time.Time) hostChannelChange {
	m.mu.Lock()
	defer m.mu.Unlock()
	change := hostChannelChange{previous: m.segment}
	wasDown := m.known && m.segment != 0
	switch {
	case segment == 0 && wasDown:
		change.cameBack, change.downFor = true, now.Sub(m.since)
		m.since, m.alerted = time.Time{}, false
	case segment != 0 && !wasDown:
		change.wentDown = true
		m.since, m.alerted = now, false
	case segment != 0:
		change.downFor = now.Sub(m.since)
		if !m.alerted && change.downFor >= hostChannelAlertAfter {
			change.alert, m.alerted = true, true
		}
	}
	m.known, m.segment, m.checked = true, segment, now
	return change
}

func (m *hostChannelMonitor) down() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.known && m.segment != 0
}

// hostChannelView is the state shown on the plugins page.
type hostChannelView struct {
	OK      bool   `json:"ok"`
	Segment int    `json:"segment,omitempty"`
	Since   string `json:"since,omitempty"`
	Checked string `json:"checked,omitempty"`
}

func (s *Server) hostChannelView(tools *hostTools) *hostChannelView {
	if tools == nil || !tools.serving {
		return nil
	}
	m := &s.hostChannel
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.known {
		return nil
	}
	view := &hostChannelView{OK: m.segment == 0, Segment: m.segment, Checked: m.checked.UTC().Format(time.RFC3339)}
	if !m.since.IsZero() {
		view.Since = m.since.UTC().Format(time.RFC3339)
	}
	return view
}

// watchHostChannel checks the way to the tools until they close, mending
// what it finds broken. It ends before the tools close their bridge.
func (s *Server) watchHostChannel(tools *hostTools) {
	defer close(tools.watching)
	for {
		wait := hostChannelInterval
		if s.hostChannel.down() {
			wait = hostChannelDownInterval
		}
		select {
		case <-tools.ctx.Done():
			return
		case <-time.After(wait):
		}
		segment, known := s.checkHostChannel(tools)
		if !known || tools.ctx.Err() != nil {
			continue
		}
		s.noteHostChannel(tools, segment, time.Now())
	}
}

// noteHostChannel records a check's outcome, writes each break and recovery
// to the diagnostics on this computer, mends what is broken and, past a
// minute, tells the user.
func (s *Server) noteHostChannel(tools *hostTools, segment int, now time.Time) {
	change := s.hostChannel.record(segment, now)
	switch {
	case change.cameBack:
		diagnostics.Log("info", "host-tools", fmt.Sprintf("channel recovered segment=%d after=%s", change.previous, change.downFor.Round(time.Second)))
	case change.wentDown:
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("channel down segment=%d", segment))
	}
	if segment == 0 {
		return
	}
	if change.alert {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("channel still down segment=%d after=%s; user alerted", segment, change.downFor.Round(time.Second)))
		s.alertHostChannel(segment, now)
	}
	// A forward or bridge just made again needs a moment to answer; mending
	// it again meanwhile would only start over.
	if !tools.recovered.IsZero() && now.Sub(tools.recovered) < hostChannelRecoveryGap {
		return
	}
	tools.recovered = now
	if err := s.recoverHostChannel(tools, segment); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("channel recovery segment=%d error=%v", segment, err))
	}
}

// alertHostChannel tells the user the tools have been unreachable for a
// while. The window flashes its taskbar button where it can, and shows a
// notification otherwise.
func (s *Server) alertHostChannel(segment int, now time.Time) {
	s.notifications.publish(notificationEvent{
		ID:      fmt.Sprintf("host-channel-%d", now.Unix()),
		Kind:    "host_channel_down",
		Segment: segment,
	})
}

// recoverHostChannel mends the segment found broken: the clients' entry is
// written again, the forward made again, or the bridge started again with
// the same tools. Running jobs and pending questions are kept throughout.
// A program that cannot start on this computer is not something to restart.
func (s *Server) recoverHostChannel(tools *hostTools, segment int) error {
	switch segment {
	case hostbridge.SegmentRelay:
		token, err := s.hostToolsToken()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(tools.ctx, 15*time.Second)
		defer cancel()
		return s.writeHostToolsConfig(ctx, token, "add")
	case hostbridge.SegmentForward:
		tools.forward.replace()
		return nil
	case hostbridge.SegmentBridge:
		return s.restartHostBridge(tools)
	}
	return nil
}

// restartHostBridge starts a new bridge serving the same plugins, then makes
// the forward again to reach it.
func (s *Server) restartHostBridge(tools *hostTools) error {
	token, err := s.hostToolsToken()
	if err != nil {
		return err
	}
	bridge, err := hostbridge.StartWith(token, tools.bridgeOptions, tools.served...)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if tools.ctx.Err() != nil {
		s.mu.Unlock()
		_ = bridge.Close()
		return nil
	}
	old := tools.bridge
	tools.bridge = bridge
	s.mu.Unlock()
	s.reattachClientPluginBridge(bridge)
	if old != nil {
		_ = old.Close()
	}
	tools.forward.replace()
	return nil
}

// checkHostChannel checks the bridge from here, then the whole way from
// inside the environment. known is false when the environment could not be
// reached to check, which says nothing about the tools.
func (s *Server) checkHostChannel(tools *hostTools) (segment int, known bool) {
	ctx, cancel := context.WithTimeout(tools.ctx, hostChannelProbeLimit)
	defer cancel()
	token, err := s.hostToolsToken()
	if err != nil {
		return 0, false
	}
	s.mu.Lock()
	bridge := tools.bridge
	s.mu.Unlock()
	local := probeLocalBridge(ctx, bridge, token)
	request, _ := json.Marshal(map[string]any{"token": token, "port": hostToolsPort, "local": local})
	segment, err = s.runHostChannelProbe(ctx, request)
	if err != nil {
		// Without the environment the bridge's own answer is all there is.
		if local != 0 {
			return local, true
		}
		return 0, false
	}
	return segment, true
}

func (s *Server) runHostChannelProbe(ctx context.Context, request []byte) (int, error) {
	if s.hostChannelProbe != nil {
		return s.hostChannelProbe(ctx, request)
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", "exec python3 -")
	cmd.Stdin = strings.NewReader(hostToolsProbeInput(request))
	out, err := cmd.Output()
	if err != nil {
		return 0, err
	}
	var verdict struct {
		OK      bool `json:"ok"`
		Segment int  `json:"segment"`
	}
	if err := json.Unmarshal(out, &verdict); err != nil {
		return 0, err
	}
	if verdict.OK {
		return 0, nil
	}
	if verdict.Segment < hostbridge.SegmentRelay || verdict.Segment > hostbridge.SegmentProcess {
		return 0, errors.New("unexpected probe answer")
	}
	return verdict.Segment, nil
}

// hostToolsProbeInput is the probe preceded by its request, which holds the
// token, so it travels on SSH stdin and never on a command line.
func hostToolsProbeInput(request []byte) string {
	literal, _ := json.Marshal(string(request))
	return "REQUEST = " + string(literal) + "\n" + hostToolsProbeScript
}

// probeLocalBridge asks the bridge on this computer directly: 0 when it
// answers healthy, else the segment that failed.
func probeLocalBridge(ctx context.Context, bridge *hostbridge.Bridge, token string) int {
	if bridge == nil {
		return hostbridge.SegmentBridge
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+bridge.Addr()+hostbridge.HealthPath, nil)
	if err != nil {
		return hostbridge.SegmentBridge
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return hostbridge.SegmentBridge
	}
	defer response.Body.Close()
	var health hostbridge.Health
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&health) != nil {
		return hostbridge.SegmentBridge
	}
	if health.OK {
		return 0
	}
	return hostbridge.SegmentProcess
}

// hostForward is the SSH process forwarding the environment's port to the
// bridge. It can be made again without the tools closing.
type hostForward struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	replaced bool
}

func (f *hostForward) set(cmd *exec.Cmd) {
	f.mu.Lock()
	f.cmd, f.replaced = cmd, false
	f.mu.Unlock()
}

// replace ends the current forward so that a new one is made.
func (f *hostForward) replace() {
	f.mu.Lock()
	cmd := f.cmd
	if cmd != nil {
		f.replaced = true
	}
	f.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			_ = cmd.Process.Kill()
		}
	}
}

// ended reports whether the forward that ended was being replaced.
func (f *hostForward) ended() (replaced bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	replaced, f.cmd, f.replaced = f.replaced, nil, false
	return replaced
}
