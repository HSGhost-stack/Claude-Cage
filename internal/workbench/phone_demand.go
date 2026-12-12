package workbench

import (
	"strings"
	"sync"
	"time"
)

// A paired phone costs the computer nothing until it is used. Pairing used
// to keep the computer awake for as long as any phone was paired; now the
// computer is kept awake only while a phone is actually connected (it made
// a request within phoneIdle), and what a phone starts in the environment
// on demand asks phoneRecentlyActive before it keeps running. The relay
// room itself stays open: it is one network connection waiting, and
// without it the phone could not reach the computer at all.

// phoneIdle is how long after its last request a phone counts as gone.
const phoneIdle = 5 * time.Minute

type phoneDemandState struct {
	last  time.Time
	timer *time.Timer
}

// phoneDemands holds each server's state; a field of its own would change
// the upstream Server type.
var phoneDemands sync.Map // *Server -> *phoneDemandState

func (s *Server) phoneDemand() *phoneDemandState {
	state, _ := phoneDemands.LoadOrStore(s, &phoneDemandState{})
	return state.(*phoneDemandState)
}

// forkPhoneRoute names the phone routes this fork adds, which a phone's
// room proof grants as it grants the upstream ones.
func forkPhoneRoute(path string) bool {
	return strings.HasPrefix(path, "/api/mobile/ui/") || path == "/api/mobile/agents" || path == "/api/mobile/agents/hidden" || path == "/api/mobile/apps" ||
		path == "/api/mobile/views" || strings.HasPrefix(path, "/api/mobile/views/") ||
		path == "/api/mobile/conversations" || strings.HasPrefix(path, "/api/mobile/conversations/")
}

// phoneUIRoute is the interface a phone loads before anyone signs in; it
// is the same for every account, so a locked Cage still gives it to a
// paired phone.
func phoneUIRoute(path string) bool { return strings.HasPrefix(path, "/api/mobile/ui/") }

// phoneActiveLocked says whether a phone was used within phoneIdle. The
// caller holds s.phones.mu.
func (s *Server) phoneActiveLocked() bool {
	last := s.phoneDemand().last
	return !last.IsZero() && time.Since(last) < phoneIdle
}

// phoneRecentlyActive is phoneActiveLocked for callers without the lock.
func (s *Server) phoneRecentlyActive() bool {
	s.phones.mu.Lock()
	defer s.phones.mu.Unlock()
	return s.phoneActiveLocked()
}

// notePhoneActivityLocked records a phone's request: the computer is kept
// awake from now until phoneIdle after the last one. The caller holds
// s.phones.mu.
func (s *Server) notePhoneActivityLocked() {
	d := s.phoneDemand()
	d.last = time.Now()
	s.ensurePowerLocked()
	if d.timer != nil {
		d.timer.Reset(phoneIdle)
		return
	}
	d.timer = time.AfterFunc(phoneIdle, s.phoneIdleCheck)
}

// phoneIdleCheck releases the computer once no phone has been used for
// phoneIdle, and waits again when one has.
func (s *Server) phoneIdleCheck() {
	p := &s.phones
	p.mu.Lock()
	d := s.phoneDemand()
	if rest := phoneIdle - time.Since(d.last); rest > 0 && !p.closed {
		d.timer.Reset(rest)
		p.mu.Unlock()
		return
	}
	d.timer = nil
	released := s.stopPowerLocked()
	p.mu.Unlock()
	if released != nil {
		<-released
	}
}
