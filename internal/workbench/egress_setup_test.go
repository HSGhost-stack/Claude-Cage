package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/egress"
)

type setupBackend struct {
	active           *egress.Whitelist
	installs, probes int
	declined, broken bool
}

func (*setupBackend) Supported() bool { return true }
func (b *setupBackend) Verify(w egress.Whitelist) (egress.State, string, bool) {
	if b.active == nil {
		return egress.StateMissing, "", false
	}
	if egress.Signature(w) != egress.Signature(*b.active) {
		return egress.StateMismatch, "", false
	}
	return egress.StateOK, "", false
}
func (b *setupBackend) Canary() error {
	b.probes++
	if b.broken {
		return errors.New("probe failed")
	}
	return nil
}
func (b *setupBackend) Install(w egress.Whitelist) error {
	b.installs++
	if b.declined {
		return errors.New("declined")
	}
	b.active = &w
	return nil
}
func (*setupBackend) Remove() error { panic("setup must not remove protection") }

func TestSetupEgressPreservesProfileOnReinstall(t *testing.T) {
	dir := t.TempDir()
	settings := (&Server{profile: dir}).hostCapabilityStore()
	want := egress.Whitelist{Ports: []int{8181, 5173}, Hosts: []string{"10.0.0.2:3690", "192.168.1.3"}}
	if err := settings.apply(hostCapabilityChange{Ports: &want.Ports, LANHosts: &want.Hosts}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(settings.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, initial := range []*egress.Whitelist{nil, {}, &want} {
		b := &setupBackend{active: initial}
		for range 2 {
			if err := setupProfileEgress(dir, b); err != nil {
				t.Fatal(err)
			}
			if b.active == nil || egress.Signature(*b.active) != egress.Signature(want) {
				t.Fatal("installed wrong whitelist")
			}
		}
		if b.installs != map[bool]int{true: 0, false: 1}[initial == &want] || b.probes != 2 {
			t.Fatalf("unexpected reinstall: %+v", b)
		}
	}
	after, err := os.ReadFile(settings.path)
	if err != nil || string(before) != string(after) {
		t.Fatal("installer changed settings")
	}
}

func TestSetupEgressNoProfileAndFailure(t *testing.T) {
	dir := t.TempDir()
	b := &setupBackend{}
	if err := setupProfileEgress(dir, b); err != nil || b.installs != 1 || b.probes != 1 {
		t.Fatalf("fresh install: %+v %v", b, err)
	}
	other := egress.Whitelist{Ports: []int{5678}}
	b = &setupBackend{active: &other}
	for _, data := range []string{"", "{", "null", `{"version":2}`} {
		if data != "" {
			if err := os.WriteFile(filepath.Join(dir, "host-capabilities.json"), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := setupProfileEgress(dir, b); err == nil || b.installs != 0 || b.active != &other {
			t.Fatal("clobbered existing policy")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "host-capabilities.json"), []byte(`{"version":1,"ports":[8888]}`), 0600); err != nil {
		t.Fatal(err)
	}
	b.declined = true
	if err := setupProfileEgress(dir, b); err == nil || b.active != &other || b.installs != 1 {
		t.Fatal("declined elevation")
	}
	b.declined, b.broken = false, true
	if err := setupProfileEgress(dir, b); err == nil || b.probes != 1 {
		t.Fatal("accepted failed post-install check")
	}
}
