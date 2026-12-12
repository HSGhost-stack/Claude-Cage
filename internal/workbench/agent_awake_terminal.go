package workbench

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/keepawake"
)

// A live foreground TUI observed by the guest. Native readers identify
// their app even in a plain shell. A generic binding uses the registered
// agent of the terminal that launched the process.
type awakeTerminalBinding struct {
	App        string   `json:"app,omitempty"`
	TerminalID string   `json:"terminalId"`
	TaskID     string   `json:"taskId"`
	ProcessAge float64  `json:"processAgeSeconds"`
	Unknown    bool     `json:"unknown,omitempty"`
	IdleSince  *float64 `json:"idleSinceSeconds,omitempty"`
}

type terminalProgramStatus struct {
	id      string
	partial []byte
	reports map[string]terminalProgramReport
}

type terminalProgramReport struct {
	state      string
	since      time.Time
	lastReport time.Time
}

const programStatusPrefix = "\x1b]7501;"

// Agents emit small OSC 7501 root status records. Keep a partial one across
// reads, never a screen history, tool argument, or OSC message.
func (p *terminalProgramStatus) observe(chunk []byte, now time.Time) {
	if len(p.partial) > 0 {
		chunk = append(p.partial, chunk...)
		p.partial = nil
	}
	for len(chunk) > 0 {
		at := bytes.Index(chunk, []byte(programStatusPrefix))
		if at < 0 {
			for n := min(len(chunk), len(programStatusPrefix)-1); n > 0; n-- {
				if bytes.Equal(chunk[len(chunk)-n:], []byte(programStatusPrefix[:n])) {
					p.partial = bytes.Clone(chunk[len(chunk)-n:])
					break
				}
			}
			return
		}
		chunk = chunk[at:]
		payload := chunk[len(programStatusPrefix):]
		end := bytes.IndexAny(payload, "\x07\x1b")
		if end < 0 || (payload[end] == 0x1b && end+1 == len(payload)) {
			if len(payload) <= 160 {
				p.partial = bytes.Clone(chunk)
			}
			return
		}
		if end <= 160 && (payload[end] == 7 || payload[end+1] == '\\') {
			p.status(string(payload[:end]), now)
		}
		chunk = payload[end:]
	}
}

func (p *terminalProgramStatus) status(fields string, now time.Time) {
	var app, state, kind string
	for pair := range strings.SplitSeq(fields, ":") {
		k, v, _ := strings.Cut(pair, "=")
		switch k {
		case "id":
			return // Child status does not replace the foreground turn.
		case "app":
			app = v
		case "state":
			state = v
		case "kind":
			kind = v
		}
	}
	if state == "clear" {
		if app == "" {
			clear(p.reports)
		} else {
			delete(p.reports, app)
		}
		return
	}
	if !cliAgentID.MatchString(app) {
		return
	}
	switch state {
	case "working":
		state = "running"
	case "blocked":
		state = "idle" // Waiting for input or authentication.
		if kind == "permission" {
			state = "approval"
		} else if kind == "" {
			state = "unknown"
		}
	case "done", "error", "idle":
		state = "idle"
	default:
		return
	}
	// Nested applications can emit their own root records. Their reports
	// must not replace a pending approval or reset its original deadline.
	if p.reports == nil {
		p.reports = make(map[string]terminalProgramReport)
	}
	report, known := p.reports[app]
	if !known && len(p.reports) >= 8 {
		return // PTY output cannot grow this map indefinitely.
	}
	report.lastReport = now
	if state != report.state {
		report.state, report.since = state, now
	}
	p.reports[app] = report
}

// Do not ask the guest to inspect generic foreground processes unless a
// declared application has actually emitted a matching terminal report.
func (m *terminalManager) hasAgentReport() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, session := range m.sessions {
		session.mu.Lock()
		report, ok := session.programStatus.reports[session.agent]
		active := !session.closed && session.programStatus.id != "" && ok && report.state != "idle"
		session.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

func (m *terminalManager) applyAwakeTerminals(snap *keepawake.Snapshot, bindings []awakeTerminalBinding, now time.Time) {
	if len(bindings) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range bindings {
		resolved := false
		for _, session := range m.sessions {
			session.mu.Lock()
			app := b.App
			if app == "" {
				app = session.agent
			}
			status, ok := session.programStatus.reports[app]
			match := !session.closed && b.TerminalID != "" && session.programStatus.id == b.TerminalID
			session.mu.Unlock()
			if !ok || !match ||
				now.Sub(status.lastReport).Seconds() > b.ProcessAge {
				continue
			}
			// Identical reports can straddle a process restart in the same PTY.
			// The current process cannot have been waiting longer than its uptime.
			stateAge := min(now.Sub(status.since).Seconds(), b.ProcessAge)
			// The guest may already have persisted completion before the final
			// terminal update was delivered (or after it was lost).
			if b.IdleSince != nil && *b.IdleSince >= 0 && *b.IdleSince < stateAge {
				resolved = true
				break
			}
			snap.Tasks = slices.DeleteFunc(snap.Tasks, func(t keepawake.Task) bool { return t.ID == b.TaskID })
			switch status.state {
			case "unknown":
				snap.Unknown = true
			case "running", "approval":
				task := keepawake.Task{ID: b.TaskID, State: status.state}
				if task.State == "approval" {
					task.ID = awakeTaskID(b.TaskID, strconv.FormatInt(status.since.UnixNano(), 10))
					task.AgeSeconds = int64(stateAge)
				}
				snap.Tasks = append(snap.Tasks, task)
			}
			resolved = true
			break
		}
		if !resolved && b.Unknown {
			snap.Unknown = true
		}
	}
}
