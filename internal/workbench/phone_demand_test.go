package workbench

import (
	"testing"
	"time"
)

func TestPhoneDemandFollowsRequests(t *testing.T) {
	s := &Server{}
	defer phoneDemands.Delete(s)
	if s.phoneRecentlyActive() {
		t.Fatal("a phone that never connected counts as active")
	}
	s.phones.mu.Lock()
	s.notePhoneActivityLocked()
	active := s.phoneActiveLocked()
	s.phones.mu.Unlock()
	if !active {
		t.Fatal("a phone's request did not count")
	}
	d := s.phoneDemand()
	d.last = time.Now().Add(-phoneIdle - time.Second)
	if s.phoneRecentlyActive() {
		t.Fatal("an idle phone still counts as active")
	}
	d.timer.Stop()
}

func TestForkPhoneRoutes(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/mobile/ui/manifest": true, "/api/mobile/agents": true, "/api/mobile/conversations": true,
		"/api/mobile/conversations/codex/x": true, "/api/mobile/agentsx": false, "/api/mobile-pair": false,
	} {
		if forkPhoneRoute(path) != want {
			t.Errorf("%s: want %v", path, want)
		}
	}
}
