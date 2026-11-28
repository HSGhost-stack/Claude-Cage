package egress

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// State is how the protection stands on this computer.
type State string

const (
	// StateOK: the filters are in place, match the whitelist, and a marked
	// program was seen to be blocked.
	StateOK State = "ok"
	// StateMissing: no filters are installed.
	StateMissing State = "missing"
	// StateMismatch: filters are installed but for another whitelist or an
	// older plan; they must be installed again.
	StateMismatch State = "mismatch"
	// StateBroken: the filters look installed but a marked program got
	// through, or they could not be checked.
	StateBroken State = "broken"
	// StateUnsupported: this platform has no egress protection.
	StateUnsupported State = "unsupported"
)

// Status is the result of a check.
type Status struct {
	State State `json:"state"`
	// Detail says why, in a way that is safe to show anyone: no addresses
	// or names of this computer.
	Detail  string    `json:"detail,omitempty"`
	Checked time.Time `json:"checked"`
}

// Purpose is why a program is about to be started.
type Purpose int

const (
	// PurposeCommand is a command Claude asked to run.
	PurposeCommand Purpose = iota
	// PurposeBuiltinSearch is the search tool built into Cage, which runs
	// its own copy of rg with fixed arguments. It may run while the
	// protection is missing: it reads project files and nothing else.
	PurposeBuiltinSearch
)

// canaryEvery is how often the protection is tested by starting a marked
// program, besides at start and after an installation.
const canaryEvery = 10 * time.Minute

// Signature is how an installed set of filters names the whitelist and plan
// it enforces, so a check can tell a stale installation from a current one.
func Signature(w Whitelist) string {
	ports := append([]int(nil), w.Ports...)
	sort.Ints(ports)
	var p []string
	for _, port := range ports {
		p = append(p, strconv.Itoa(port))
	}
	hosts := append([]string(nil), w.Hosts...)
	sort.Strings(hosts)
	return fmt.Sprintf("cage-egress v%d ports=%s hosts=%s", PlanVersion, strings.Join(p, ","), strings.Join(hosts, ","))
}

// Backend is what the guard checks and changes; the Windows one talks to
// the filtering engine.
type Backend interface {
	// Verify reads the installed filters, without administrator rights.
	// unreadable says the engine refused to show them.
	Verify(w Whitelist) (state State, detail string, unreadable bool)
	// Canary starts a marked program that tries to reach a port that is
	// not on the whitelist and reports whether it was blocked.
	Canary() error
	// Install and Remove change the filters, asking the user for
	// administrator rights.
	Install(w Whitelist) error
	Remove() error
	// Supported is false where there is no protection to check.
	Supported() bool
}

// Guard decides whether programs may be started for Claude: only while the
// protection is in place, except for the built-in search.
type Guard struct {
	Backend   Backend
	Whitelist func() Whitelist
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu         sync.Mutex
	status     Status
	canaryAt   time.Time
	canaryPass bool
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Refresh checks the filters and tests them with a marked program, as at
// start, every ten minutes, and after an installation.
func (g *Guard) Refresh() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refreshLocked(true)
}

// Status is the latest check, refreshed if it is older than ten minutes.
func (g *Guard) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.status.Checked.IsZero() || g.now().Sub(g.canaryAt) >= canaryEvery {
		return g.refreshLocked(true)
	}
	return g.status
}

func (g *Guard) refreshLocked(canary bool) Status {
	now := g.now()
	if g.Backend == nil || !g.Backend.Supported() {
		g.status = Status{State: StateUnsupported, Checked: now}
		return g.status
	}
	state, detail, unreadable := g.Backend.Verify(g.Whitelist())
	if unreadable {
		// The filters cannot be read without administrator rights here;
		// the test with a marked program stands in for reading them.
		state, detail = StateOK, "规则无法直接读取，以实测结果为准"
	}
	if state != StateOK {
		g.status = Status{State: state, Detail: detail, Checked: now}
		return g.status
	}
	if canary || g.canaryAt.IsZero() || now.Sub(g.canaryAt) >= canaryEvery {
		err := g.Backend.Canary()
		g.canaryAt, g.canaryPass = now, err == nil
		if err != nil {
			detail = "测试程序没有被拦住：" + err.Error()
		}
	}
	if !g.canaryPass {
		state = StateBroken
		if detail == "" || unreadable {
			detail = "上次实测时测试程序没有被拦住"
		}
	}
	g.status = Status{State: state, Detail: detail, Checked: now}
	return g.status
}

// ErrProtectionMissing is returned, wrapped, for a program refused because
// the protection is not in place.
var ErrProtectionMissing = errors.New("出网保护不在位")

// Require says whether a program may be started for purpose now. Before a
// command it reads the filters again, cheaply, and tests them with a marked
// program when the last test is ten minutes old.
func (g *Guard) Require(purpose Purpose) error {
	if purpose == PurposeBuiltinSearch {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	status := g.refreshLocked(false)
	switch status.State {
	case StateOK, StateUnsupported:
		return nil
	}
	return fmt.Errorf("%w：这台电脑的出网保护%s，为安全起见拒绝运行所有本机命令，没有执行任何操作。请用户在 Cage 设置的「电脑操作确认」里点「重新安装保护」", ErrProtectionMissing, describeState(status))
}

func describeState(s Status) string {
	text := map[State]string{StateMissing: "没有安装", StateMismatch: "与当前设置不一致", StateBroken: "已失效"}[s.State]
	if text == "" {
		text = "状态未知"
	}
	if s.Detail != "" {
		text += "（" + s.Detail + "）"
	}
	return text
}

// Install installs the filters for the current whitelist and checks them.
func (g *Guard) Install() (Status, error) {
	if g.Backend == nil || !g.Backend.Supported() {
		return g.Refresh(), errors.New("这个系统没有出网保护")
	}
	err := g.Backend.Install(g.Whitelist())
	return g.Refresh(), err
}

// Remove takes the filters away.
func (g *Guard) Remove() (Status, error) {
	if g.Backend == nil || !g.Backend.Supported() {
		return g.Refresh(), errors.New("这个系统没有出网保护")
	}
	err := g.Backend.Remove()
	return g.Refresh(), err
}
