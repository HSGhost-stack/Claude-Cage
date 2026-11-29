package egress

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeBackend struct {
	state      State
	unreadable bool
	canaryErr  error
	canaries   int
	installed  []Whitelist
	installErr error
}

func (f *fakeBackend) Supported() bool { return true }
func (f *fakeBackend) Verify(Whitelist) (State, string, bool) {
	return f.state, "", f.unreadable
}
func (f *fakeBackend) Canary() error { f.canaries++; return f.canaryErr }
func (f *fakeBackend) Install(w Whitelist) error {
	if f.installErr != nil {
		return f.installErr
	}
	f.installed = append(f.installed, w)
	f.state = StateOK
	return nil
}
func (f *fakeBackend) Remove() error { f.state = StateMissing; return nil }

func newGuard(b Backend, clock *time.Time) *Guard {
	return &Guard{Backend: b, Whitelist: func() Whitelist { return Whitelist{Ports: []int{18080}} }, Now: func() time.Time { return *clock }}
}

func TestGuardRefusesCommandsWithoutProtection(t *testing.T) {
	now := time.Now()
	for _, state := range []State{StateMissing, StateMismatch, StateBroken} {
		g := newGuard(&fakeBackend{state: state}, &now)
		err := g.Require(PurposeCommand)
		if !errors.Is(err, ErrProtectionMissing) || !strings.Contains(err.Error(), "重新安装保护") {
			t.Fatalf("%s: %v", state, err)
		}
		// The built-in search runs anyway.
		if err := g.Require(PurposeBuiltinSearch); err != nil {
			t.Fatalf("%s: search refused: %v", state, err)
		}
	}
}

func TestGuardTestsWithAMarkedProgramEveryTenMinutes(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{state: StateOK}
	g := newGuard(b, &now)
	if s := g.Refresh(); s.State != StateOK || b.canaries != 1 {
		t.Fatalf("refresh %+v canaries %d", s, b.canaries)
	}
	if err := g.Require(PurposeCommand); err != nil || b.canaries != 1 {
		t.Fatalf("a command right after the test: %v canaries %d", err, b.canaries)
	}
	now = now.Add(canaryEvery)
	b.canaryErr = errors.New("got through")
	if err := g.Require(PurposeCommand); err == nil || b.canaries != 2 {
		t.Fatalf("ten minutes on, a failing test must refuse: %v canaries %d", err, b.canaries)
	}
	// It stays refused until a test passes again.
	b.canaryErr = nil
	if err := g.Require(PurposeCommand); err == nil {
		t.Fatal("refused state lifted without a passing test")
	}
	if s := g.Refresh(); s.State != StateOK {
		t.Fatalf("after a passing test: %+v", s)
	}
}

func TestGuardFallsBackToTheTestWhenRulesCannotBeRead(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{state: StateBroken, unreadable: true}
	g := newGuard(b, &now)
	if s := g.Refresh(); s.State != StateOK {
		t.Fatalf("unreadable but blocking: %+v", s)
	}
	b.canaryErr = errors.New("got through")
	if s := g.Refresh(); s.State != StateBroken {
		t.Fatalf("unreadable and not blocking: %+v", s)
	}
}

func TestGuardInstallsTheCurrentWhitelist(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{state: StateMissing}
	g := newGuard(b, &now)
	s, err := g.Install()
	if err != nil || s.State != StateOK || len(b.installed) != 1 || b.installed[0].Ports[0] != 18080 {
		t.Fatalf("install: %+v %v %+v", s, err, b.installed)
	}
	b.installErr = errors.New("declined")
	b.state = StateMismatch
	if s, err := g.Install(); err == nil || s.State != StateMismatch {
		t.Fatalf("a declined install leaves the state: %+v %v", s, err)
	}
}

func TestGuardWithoutProtectionElsewhere(t *testing.T) {
	g := &Guard{Whitelist: func() Whitelist { return Whitelist{} }}
	if err := g.Require(PurposeCommand); err != nil {
		t.Fatalf("unsupported platform: %v", err)
	}
	if g.Status().State != StateUnsupported {
		t.Fatal(g.Status())
	}
}

func TestSignatureNamesTheWhitelist(t *testing.T) {
	a := Signature(Whitelist{Ports: []int{18080, 5173}, Hosts: []string{"10.20.30.40"}})
	b := Signature(Whitelist{Ports: []int{5173, 18080}, Hosts: []string{"10.20.30.40"}})
	if a != b || !strings.Contains(a, "ports=5173,18080") || Signature(Whitelist{}) == a {
		t.Fatalf("%q %q", a, b)
	}
}
