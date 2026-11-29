package egress

import (
	"strings"
	"testing"
)

func TestPlanPermitsOnlyTheWhitelist(t *testing.T) {
	filters, err := Plan(Whitelist{Ports: []int{18080}, Hosts: []string{"10.20.30.40:3690", "fd00::5"}})
	if err != nil {
		t.Fatal(err)
	}
	var permits, blocks int
	layers := map[Layer]bool{}
	for _, f := range filters {
		if f.Permit {
			permits++
			if f.Weight <= 1 {
				t.Errorf("permit %s does not outrank the blocks", f.Name)
			}
			if !f.Remote.IsValid() {
				t.Errorf("permit %s allows every address", f.Name)
			}
			continue
		}
		blocks++
		layers[f.Layer] = true
		if f.Remote.IsValid() || f.Port != 0 {
			t.Errorf("block %s is limited", f.Name)
		}
	}
	// Two for the port (v4, v6), two hosts, two loopback inbound.
	if permits != 6 || blocks != 4 || len(layers) != 4 {
		t.Fatalf("permits %d blocks %d layers %v", permits, blocks, layers)
	}
	for _, f := range filters {
		if f.Name == "local network host 10.20.30.40:3690" && (f.Port != 3690 || f.Remote.String() != "10.20.30.40/32" || f.Layer != ConnectV4) {
			t.Fatalf("host filter %+v", f)
		}
		if f.Name == "local network host fd00::5" && (f.Port != 0 || f.Layer != ConnectV6) {
			t.Fatalf("v6 host filter %+v", f)
		}
	}
	// The proxy's port is not on the list: nothing permits it.
	for _, f := range filters {
		if f.Permit && f.Port == 19090 {
			t.Fatal("19090 permitted")
		}
	}
}

func TestPlanRefusesHostsOffTheLocalNetwork(t *testing.T) {
	for _, host := range []string{"8.8.8.8", "svn.example.com", "10.20.30.40:0", "127.0.0.1"} {
		if _, err := Plan(Whitelist{Hosts: []string{host}}); err == nil {
			t.Errorf("%s accepted", host)
		}
	}
	if _, err := Plan(Whitelist{Ports: []int{0}}); err == nil {
		t.Error("port 0 accepted")
	}
}

func TestMarkedSDDLDeniesTheMarkerFirst(t *testing.T) {
	if !strings.HasPrefix(MarkedSDDL, "O:SYG:SYD:(D;;CC;;;"+MarkerSID+")") || !strings.Contains(MarkedSDDL, "(A;;CC;;;WD)") {
		t.Fatal(MarkedSDDL)
	}
}
