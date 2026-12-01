package managedproxy

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func mockHostNetwork(t *testing.T, ifaces []hostInterface, route func(netip.Addr) (netip.Addr, bool)) {
	t.Helper()
	mockHostNetworkWithDNS(t, ifaces, route, func(string) ([]netip.Addr, error) { return nil, nil })
}

func mockHostNetworkWithDNS(
	t *testing.T,
	ifaces []hostInterface,
	route func(netip.Addr) (netip.Addr, bool),
	lookup func(string) ([]netip.Addr, error),
) {
	t.Helper()
	oldIfaces, oldProbe, oldLookup, oldNow := listHostInterfaces, probeRouteSourceIP, lookupServerIPs, nowFunc
	serverDNS.reset()
	t.Cleanup(func() {
		listHostInterfaces = oldIfaces
		probeRouteSourceIP = oldProbe
		lookupServerIPs = oldLookup
		nowFunc = oldNow
		serverDNS.reset()
	})
	listHostInterfaces = func() ([]hostInterface, error) { return ifaces, nil }
	probeRouteSourceIP = route
	lookupServerIPs = lookup
}

func proxyMapByName(t *testing.T, data []byte) (map[string]any, map[string]map[string]any) {
	t.Helper()
	var cfg map[string]any
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	if list, ok := cfg["proxies"].([]any); ok {
		for _, item := range list {
			node := item.(map[string]any)
			name, _ := node["name"].(string)
			out[name] = node
		}
	}
	return cfg, out
}

func TestBindInterfaceRoutesTailscaleAndPreservesPhysicalLoopAvoidance(t *testing.T) {
	// Windows host with WLAN 5 (physical), Tailscale Wintun, and a host Clash
	// TUN ("Meta") hijacking the default route.
	windowsIfaces := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
		{name: "Tailscale", prefixes: []netip.Prefix{
			netip.MustParsePrefix("100.100.1.5/32"),
			netip.MustParsePrefix("fd7a:115c:a1e0::5/128"),
		}},
		{name: "Meta", prefixes: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/16")}},
	}
	mockHostNetwork(t, windowsIfaces, func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.100.1.5"), true
		}
		if tailscaleIPv6Prefix.Contains(dst) {
			return netip.MustParseAddr("fd7a:115c:a1e0::5"), true
		}
		// Simulate Clash TUN capturing every other destination via 0.0.0.0/0.
		return netip.MustParseAddr("198.18.0.1"), true
	})

	input := []byte(`proxies:
  - {name: ts-socks, type: socks5, server: 100.88.2.4, port: 1080}
  - {name: ts-v6, type: socks5, server: "[fd7a:115c:a1e0::88]", port: 1080}
  - {name: public-ip, type: socks5, server: 203.0.113.10, port: 1080}
  - {name: public-host, type: http, server: us-exit.example.com, port: 443}
  - {name: fake-ip, type: socks5, server: 198.18.0.5, port: 1080}
`)
	bound, err := BindInterface(input, "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	cfg, nodes := proxyMapByName(t, bound)
	if cfg["interface-name"] != "WLAN 5" {
		t.Fatalf("top-level interface-name = %v, want WLAN 5", cfg["interface-name"])
	}
	if nodes["ts-socks"]["interface-name"] != "Tailscale" {
		t.Fatalf("ts-socks interface-name = %v, want Tailscale", nodes["ts-socks"]["interface-name"])
	}
	if nodes["ts-v6"]["interface-name"] != "Tailscale" {
		t.Fatalf("ts-v6 interface-name = %v, want Tailscale", nodes["ts-v6"]["interface-name"])
	}
	for _, stayed := range []string{"public-ip", "public-host", "fake-ip"} {
		if got, has := nodes[stayed]["interface-name"]; has {
			t.Fatalf("%s unexpectedly bound to %v instead of inheriting physical WLAN 5", stayed, got)
		}
	}

	// Without Tailscale (only host Clash TUN capturing 0/0), a 100.64.0.0/10
	// server must NOT be bound to the Clash TUN ("Meta").
	noTailscale := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
		{name: "Meta", prefixes: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/16")}},
	}
	mockHostNetwork(t, noTailscale, func(dst netip.Addr) (netip.Addr, bool) {
		return netip.MustParseAddr("198.18.0.1"), true
	})
	rebound, err := BindInterface(bound, "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	_, nodesAfter := proxyMapByName(t, rebound)
	if nodesAfter["ts-socks"]["interface-name"] != "WLAN 5" {
		t.Fatalf("disconnected Tailscale node bound to %v, want physical fallback WLAN 5", nodesAfter["ts-socks"]["interface-name"])
	}
}

func TestBindInterfaceCrossPlatformMacOSAndLinuxSubnets(t *testing.T) {
	// macOS: Wi-Fi en0 + Tailscale utun4.
	macIfaces := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	mockHostNetwork(t, macIfaces, func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.64.9.10"), true
		}
		return netip.MustParseAddr("192.168.1.20"), true
	})
	macBound, err := BindInterface([]byte("proxies:\n  - {name: ts, type: socks5, server: 100.64.9.20, port: 1080}\n"), "en0")
	if err != nil {
		t.Fatal(err)
	}
	cfg, nodes := proxyMapByName(t, macBound)
	if cfg["interface-name"] != "en0" || nodes["ts"]["interface-name"] != "utun4" {
		t.Fatalf("macOS binding unexpected: top=%v node=%v", cfg["interface-name"], nodes["ts"]["interface-name"])
	}

	// Linux: eth0 physical, tailscale0 (policy table 52), wg0 directly attached
	// 10.8.0.0/24 subnet, and tun0 (172.19.0.1/30) default-route TUN.
	linuxIfaces := []hostInterface{
		{name: "eth0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.30/24")}},
		{name: "tailscale0", prefixes: []netip.Prefix{netip.MustParsePrefix("100.100.2.3/32")}},
		{name: "wg0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}},
		{name: "tun0", prefixes: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30")}},
	}
	mockHostNetwork(t, linuxIfaces, func(dst netip.Addr) (netip.Addr, bool) {
		switch {
		case tailscaleIPv4Prefix.Contains(dst):
			return netip.MustParseAddr("100.100.2.3"), true
		case netip.MustParsePrefix("10.8.0.0/24").Contains(dst):
			return netip.MustParseAddr("10.8.0.2"), true
		default:
			// Simulate tun0 capturing 0.0.0.0/0 including unrelated RFC 1918 10.20.30.40.
			return netip.MustParseAddr("172.19.0.1"), true
		}
	})
	linuxInput := []byte(`proxies:
  - {name: ts, type: socks5, server: 100.100.2.99, port: 1080}
  - {name: wg-peer, type: socks5, server: 10.8.0.1, port: 1080}
  - {name: tun-captured-private, type: socks5, server: 10.20.30.40, port: 1080}
  - {name: same-physical-lan, type: socks5, server: 192.168.1.1, port: 1080}
`)
	linuxBound, err := BindInterface(linuxInput, "eth0")
	if err != nil {
		t.Fatal(err)
	}
	cfg, nodes = proxyMapByName(t, linuxBound)
	if cfg["interface-name"] != "eth0" {
		t.Fatalf("linux top-level = %v, want eth0", cfg["interface-name"])
	}
	if nodes["ts"]["interface-name"] != "tailscale0" {
		t.Fatalf("linux tailscale node = %v, want tailscale0", nodes["ts"]["interface-name"])
	}
	if nodes["wg-peer"]["interface-name"] != "wg0" {
		t.Fatalf("linux wg subnet node = %v, want wg0", nodes["wg-peer"]["interface-name"])
	}
	if got, has := nodes["tun-captured-private"]["interface-name"]; has {
		t.Fatalf("unrelated private IP captured by default TUN was bound to %v", got)
	}
	if got, has := nodes["same-physical-lan"]["interface-name"]; has {
		t.Fatalf("physical LAN node got unnecessary node override %v", got)
	}
}

func TestBindInterfaceDialerProxyChainsAndAccountRouteClones(t *testing.T) {
	ifaces := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
		{name: "Tailscale", prefixes: []netip.Prefix{netip.MustParsePrefix("100.100.1.5/32")}},
	}
	mockHostNetwork(t, ifaces, func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.100.1.5"), true
		}
		return netip.MustParseAddr("192.168.1.50"), true
	})

	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Import("mixed", "", []byte(`proxies:
  - {name: pub-entry, type: socks5, server: 203.0.113.1, port: 1080}
  - {name: ts-node, type: socks5, server: 100.88.2.4, port: 1080}
  - {name: pub-exit, type: http, server: 203.0.113.2, port: 443}
`), "mixed", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	pubEntry := s.Sources[0].Nodes[0].ID
	tsNode := s.Sources[0].Nodes[1].ID
	pubExit := s.Sources[0].Nodes[2].ID

	// Case 1: Explicit chain pub-entry -> ts-node.
	// The main ts-node entry has dialer-proxy: pub-entry (must NOT bind to host
	// Tailscale), while its direct account-route clone "route-"+tsNode has no
	// dialer-proxy (MUST bind to host Tailscale).
	s.Chain = []string{pubEntry, tsNode}
	s.Selected = tsNode
	raw, err := s.Runtime(profile)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := BindInterface(raw, "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	_, nodes := proxyMapByName(t, bound)
	if got, has := nodes[tsNode]["interface-name"]; has {
		t.Fatalf("chained remote Tailscale hop should not bind to host Tailscale: %v", got)
	}
	if nodes["route-"+tsNode]["interface-name"] != "Tailscale" {
		t.Fatalf("direct account-route clone = %v, want Tailscale", nodes["route-"+tsNode]["interface-name"])
	}

	// Case 2: Explicit chain ts-node -> pub-exit.
	// Direct entry ts-node binds to Tailscale; chained pub-exit has no override.
	s.Chain = []string{tsNode, pubExit}
	s.Selected = pubExit
	raw, err = s.Runtime(profile)
	if err != nil {
		t.Fatal(err)
	}
	bound, err = BindInterface(raw, "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	_, nodes = proxyMapByName(t, bound)
	if nodes[tsNode]["interface-name"] != "Tailscale" {
		t.Fatalf("direct Tailscale chain entry = %v, want Tailscale", nodes[tsNode]["interface-name"])
	}
	if got, has := nodes[pubExit]["interface-name"]; has {
		t.Fatalf("chained public exit should not bind node interface-name: %v", got)
	}
}

func TestBindingMatchesDetectsTailscaleRouteChanges(t *testing.T) {
	tsUp := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
		{name: "Tailscale", prefixes: []netip.Prefix{netip.MustParsePrefix("100.100.1.5/32")}},
	}
	tsRoute := func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.100.1.5"), true
		}
		return netip.MustParseAddr("192.168.1.50"), true
	}
	mockHostNetwork(t, tsUp, tsRoute)

	path := filepath.Join(t.TempDir(), "config.yaml")
	bound, err := BindInterface([]byte("proxies:\n  - {name: ts, type: socks5, server: 100.88.2.4, port: 1080}\n"), "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bound, 0600); err != nil {
		t.Fatal(err)
	}
	if !BindingMatches(path, "WLAN 5") {
		t.Fatal("freshly bound Tailscale config did not match")
	}
	if BindingMatches(path, "Ethernet") {
		t.Fatal("physical interface change was not detected")
	}

	// Tailscale moves to a new interface name (e.g. utun4 -> utun5 or Tailscale 2).
	tsMoved := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
		{name: "Tailscale 2", prefixes: []netip.Prefix{netip.MustParsePrefix("100.100.1.5/32")}},
	}
	mockHostNetwork(t, tsMoved, tsRoute)
	if BindingMatches(path, "WLAN 5") {
		t.Fatal("Tailscale interface rename was not detected")
	}

	// Tailscale disconnects completely.
	tsDown := []hostInterface{
		{name: "WLAN 5", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
	}
	mockHostNetwork(t, tsDown, func(dst netip.Addr) (netip.Addr, bool) {
		return netip.MustParseAddr("192.168.1.50"), true
	})
	if BindingMatches(path, "WLAN 5") {
		t.Fatal("Tailscale disconnect was not detected")
	}

	// Rebinding while Tailscale is down matches until Tailscale comes back up.
	reboundDown, err := BindInterface(bound, "WLAN 5")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, reboundDown, 0600); err != nil {
		t.Fatal(err)
	}
	if !BindingMatches(path, "WLAN 5") {
		t.Fatal("rebound config while Tailscale down did not match")
	}
	mockHostNetwork(t, tsUp, tsRoute)
	if BindingMatches(path, "WLAN 5") {
		t.Fatal("Tailscale reconnect was not detected")
	}
}

func TestBindInterfaceRoutesDomainAndReusesCrossCallDNSCache(t *testing.T) {
	macIfaces := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
		{name: "wg0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}},
		{name: "docker0", prefixes: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}},
		{name: "utun9", prefixes: []netip.Prefix{
			netip.MustParsePrefix("198.18.0.1/30"),
			netip.MustParsePrefix("fdfe:dcba:9876::1/126"),
		}},
	}
	route := func(dst netip.Addr) (netip.Addr, bool) {
		switch {
		case tailscaleIPv4Prefix.Contains(dst):
			return netip.MustParseAddr("100.64.9.10"), true
		case tailscaleIPv6Prefix.Contains(dst):
			// Simulate IPv4-only Tailscale host receiving an AAAA record too.
			return netip.Addr{}, false
		case netip.MustParsePrefix("10.8.0.0/24").Contains(dst):
			return netip.MustParseAddr("10.8.0.2"), true
		case netip.MustParsePrefix("172.17.0.0/16").Contains(dst):
			return netip.MustParseAddr("172.17.0.1"), true
		case dst.IsPrivate() && netip.MustParsePrefix("192.168.1.0/24").Contains(dst):
			return netip.MustParseAddr("192.168.1.20"), true
		default:
			return netip.MustParseAddr("198.18.0.1"), true
		}
	}
	dnsRecords := map[string][]netip.Addr{
		"usproxy.internal.example.cn": {netip.MustParseAddr("100.78.102.7")},
		"dualstack.internal.example.cn": {
			netip.MustParseAddr("100.78.102.8"),
			netip.MustParseAddr("fd7a:115c:a1e0::8"),
		},
		"wg-node.internal":     {netip.MustParseAddr("10.8.0.5")},
		"docker-node.internal": {netip.MustParseAddr("172.17.0.2")},
		"public.example.com":   {netip.MustParseAddr("203.0.113.42")},
		"fakeip.example.com":   {netip.MustParseAddr("198.18.0.42")},
		"mixed.example.com":    {netip.MustParseAddr("100.78.102.7"), netip.MustParseAddr("203.0.113.42")},
		"conflict.example.com": {netip.MustParseAddr("100.78.102.7"), netip.MustParseAddr("10.8.0.5")},
		"lan-ts.example.com":   {netip.MustParseAddr("100.78.102.7"), netip.MustParseAddr("192.168.1.5")},
	}
	var mu sync.Mutex
	lookups := map[string]int{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mockHostNetworkWithDNS(t, macIfaces, route, func(host string) ([]netip.Addr, error) {
		mu.Lock()
		lookups[host]++
		addrs := dnsRecords[host]
		mu.Unlock()
		return addrs, nil
	})
	nowFunc = func() time.Time { return now }

	input := []byte(`proxies:
  - {name: ts-domain, type: http, server: USProxy.Internal.Example.CN., port: 8080}
  - {name: ts-domain-dup, type: socks5, server: usproxy.internal.example.cn, port: 1080}
  - {name: ts-dualstack, type: http, server: dualstack.internal.example.cn, port: 8080}
  - {name: wg-domain, type: socks5, server: wg-node.internal, port: 1080}
  - {name: docker-domain, type: socks5, server: docker-node.internal, port: 1080}
  - {name: chained-ts, type: http, server: usproxy.internal.example.cn, port: 8080, dialer-proxy: pub-domain}
  - {name: pub-domain, type: http, server: public.example.com, port: 443}
  - {name: fakeip-domain, type: http, server: fakeip.example.com, port: 443}
  - {name: mixed-domain, type: http, server: mixed.example.com, port: 443}
  - {name: conflict-domain, type: http, server: conflict.example.com, port: 443}
  - {name: lan-ts-domain, type: http, server: lan-ts.example.com, port: 443}
`)
	bound, err := BindInterface(input, "en0")
	if err != nil {
		t.Fatal(err)
	}
	cfg, nodes := proxyMapByName(t, bound)
	if cfg["interface-name"] != "en0" {
		t.Fatalf("top-level interface-name = %v, want en0", cfg["interface-name"])
	}
	for _, wantUTun := range []string{"ts-domain", "ts-domain-dup", "ts-dualstack"} {
		if nodes[wantUTun]["interface-name"] != "utun4" {
			t.Fatalf("%s interface-name = %v, want utun4", wantUTun, nodes[wantUTun]["interface-name"])
		}
	}
	if nodes["wg-domain"]["interface-name"] != "wg0" {
		t.Fatalf("wg-domain interface-name = %v, want wg0", nodes["wg-domain"]["interface-name"])
	}
	for _, stayed := range []string{"docker-domain", "chained-ts", "pub-domain", "fakeip-domain", "mixed-domain", "conflict-domain", "lan-ts-domain"} {
		if got, has := nodes[stayed]["interface-name"]; has {
			t.Fatalf("%s unexpectedly bound to %v instead of inheriting physical en0", stayed, got)
		}
	}

	// Repeated BindingMatches calls within TTL must reuse cached DNS results
	// across calls (0 extra lookups per monitor tick).
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, bound, 0600); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		now = now.Add(5 * time.Second)
		if !BindingMatches(path, "en0") {
			t.Fatal("freshly bound domain config did not match within cache TTL")
		}
	}
	mu.Lock()
	tsCount, pubCount := lookups["usproxy.internal.example.cn"], lookups["public.example.com"]
	mu.Unlock()
	if tsCount != 1 || pubCount != 1 {
		t.Fatalf("expected 1 cached lookup each across BindInterface + 5 BindingMatches calls, got ts=%d pub=%d", tsCount, pubCount)
	}

	// Interface rename (utun4 -> utun7) is still detected immediately while DNS
	// cache is warm, with 0 extra DNS lookups.
	macMoved := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun7", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
		{name: "wg0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}},
	}
	listHostInterfaces = func() ([]hostInterface, error) { return macMoved, nil }
	if BindingMatches(path, "en0") {
		t.Fatal("Tailscale interface rename for domain node was not detected with warm DNS cache")
	}
	mu.Lock()
	tsCountAfterMove := lookups["usproxy.internal.example.cn"]
	mu.Unlock()
	if tsCountAfterMove != 1 {
		t.Fatalf("expected 0 extra DNS lookups during interface-rename detection, got total=%d", tsCountAfterMove)
	}

	// Restore utun4, then advance past TTL and migrate usproxy to a public IP:
	// BindingMatches refreshes and detects the real DNS route change.
	listHostInterfaces = func() ([]hostInterface, error) { return macIfaces, nil }
	mu.Lock()
	dnsRecords["usproxy.internal.example.cn"] = []netip.Addr{netip.MustParseAddr("203.0.113.99")}
	mu.Unlock()
	now = now.Add(serverDNSCacheTTL + time.Second)
	if BindingMatches(path, "en0") {
		t.Fatal("domain migration from Tailscale IP to public IP was not detected after TTL")
	}
}

func TestBindingMatchesPreservesPreviousResolutionOnTransientDNSFailure(t *testing.T) {
	ifaces := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	route := func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.64.9.10"), true
		}
		return netip.MustParseAddr("192.168.1.20"), true
	}
	var mu sync.Mutex
	failDNS := false
	lookupCalls := 0
	resolvedIP := netip.MustParseAddr("100.78.102.7")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	mockHostNetworkWithDNS(t, ifaces, route, func(host string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		lookupCalls++
		if failDNS {
			return nil, context.DeadlineExceeded
		}
		return []netip.Addr{resolvedIP}, nil
	})
	nowFunc = func() time.Time { return now }

	bound, err := BindInterface([]byte("proxies:\n  - {name: ts, type: http, server: usproxy.internal.example.cn, port: 8080}\n"), "en0")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, bound, 0600); err != nil {
		t.Fatal(err)
	}

	// Expire cache and simulate DNS timeout: BindingMatches must preserve the
	// previous 100.78.102.7 resolution instead of falsely restarting the core.
	mu.Lock()
	failDNS = true
	mu.Unlock()
	now = now.Add(serverDNSCacheTTL + time.Second)
	if !BindingMatches(path, "en0") {
		t.Fatal("transient DNS timeout caused BindingMatches to report false instead of preserving previous result")
	}
	// Within failure retry backoff, monitor ticks must not hammer DNS.
	now = now.Add(2 * time.Second)
	if !BindingMatches(path, "en0") {
		t.Fatal("BindingMatches failed during failure backoff window")
	}
	mu.Lock()
	callsDuringOutage := lookupCalls
	mu.Unlock()
	if callsDuringOutage != 2 {
		t.Fatalf("expected exactly 2 DNS calls (initial + 1 expired retry), got %d", callsDuringOutage)
	}

	// Even while DNS is timing out, a real Tailscale interface rename is still
	// detected using the preserved IP resolution.
	moved := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun7", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	listHostInterfaces = func() ([]hostInterface, error) { return moved, nil }
	if BindingMatches(path, "en0") {
		t.Fatal("interface rename was not detected while DNS was timing out")
	}
	listHostInterfaces = func() ([]hostInterface, error) { return ifaces, nil }

	// Cold cache + DNS timeout (e.g. fresh process after restart): preserve
	// existing utun4 binding while utun4 is still active, but reject if utun4
	// disappears.
	serverDNS.reset()
	if !BindingMatches(path, "en0") {
		t.Fatal("cold-cache transient DNS timeout should preserve active utun4 binding")
	}
	listHostInterfaces = func() ([]hostInterface, error) { return moved, nil }
	if BindingMatches(path, "en0") {
		t.Fatal("cold-cache transient DNS timeout must still detect vanished utun4 interface")
	}

	// Explicit BindInterface retries past negative backoff once DNS recovers.
	listHostInterfaces = func() ([]hostInterface, error) { return ifaces, nil }
	mu.Lock()
	failDNS = false
	mu.Unlock()
	rebound, err := BindInterface([]byte("proxies:\n  - {name: ts, type: http, server: usproxy.internal.example.cn, port: 8080}\n"), "en0")
	if err != nil {
		t.Fatal(err)
	}
	_, nodes := proxyMapByName(t, rebound)
	if nodes["ts"]["interface-name"] != "utun4" {
		t.Fatalf("BindInterface after DNS recovery bound to %v, want utun4", nodes["ts"]["interface-name"])
	}
}

func TestBindInterfaceSkipsDNSForLocalVirtualBridgesAndFakeIPTUN(t *testing.T) {
	// Developer host running Docker, libvirt, macOS VZ/OrbStack bridge,
	// Hyper-V/WSL virtual switches, VMware/VirtualBox host-only adapters, and
	// a Clash/Mihomo Fake-IP TUN carrying both 198.18.0.1/30 and ULA IPv6.
	// None of these should trigger host DNS lookups for proxy node domains.
	localVirtualOnly := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "docker0", prefixes: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}},
		{name: "br-9f8e7d6c5b4a", prefixes: []netip.Prefix{netip.MustParsePrefix("172.18.0.1/16")}},
		{name: "virbr0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.122.1/24")}},
		{name: "podman0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.88.0.1/16")}},
		{name: "cni-podman0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.89.0.1/24")}},
		{name: "bridge100", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.64.1/24")}},
		{name: "vmnet8", prefixes: []netip.Prefix{netip.MustParsePrefix("172.16.100.1/24")}},
		{name: "vboxnet0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.56.1/24")}},
		{name: "vEthernet (WSL (Hyper-V firewall))", prefixes: []netip.Prefix{netip.MustParsePrefix("172.24.0.1/20")}},
		{name: "vEthernet (Default Switch)", prefixes: []netip.Prefix{netip.MustParsePrefix("172.29.16.1/20")}},
		{name: "VMware Network Adapter VMnet1", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.153.1/24")}},
		{name: "VirtualBox Host-Only Network", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.56.1/24")}},
		{name: "custombr0", prefixes: []netip.Prefix{netip.MustParsePrefix("10.99.0.1/24")}, localVirtual: true},
		{name: "utun10", prefixes: []netip.Prefix{
			netip.MustParsePrefix("198.18.0.1/30"),
			netip.MustParsePrefix("fdfe:dcba:9876::1/126"),
		}},
	}
	var lookupCalls atomic.Int32
	mockHostNetworkWithDNS(t, localVirtualOnly, func(dst netip.Addr) (netip.Addr, bool) {
		return netip.MustParseAddr("192.168.1.20"), true
	}, func(host string) ([]netip.Addr, error) {
		lookupCalls.Add(1)
		return []netip.Addr{netip.MustParseAddr("100.78.102.7")}, nil
	})

	input := []byte(`proxies:
  - {name: n1, type: http, server: node1.example.com, port: 443}
  - {name: n2, type: http, server: node2.example.com, port: 443}
`)
	bound, err := BindInterface(input, "en0")
	if err != nil {
		t.Fatal(err)
	}
	if got := lookupCalls.Load(); got != 0 {
		t.Fatalf("expected 0 DNS lookups when only local virtual bridges / fake-IP TUN exist, got %d", got)
	}
	_, nodes := proxyMapByName(t, bound)
	for _, name := range []string{"n1", "n2"} {
		if got, has := nodes[name]["interface-name"]; has {
			t.Fatalf("%s unexpectedly bound to %v", name, got)
		}
	}
}

func TestPrefetchNodeHostsBoundsConcurrency(t *testing.T) {
	ifaces := []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	var active, maxActive atomic.Int32
	started := make(chan struct{}, 6)
	release := make(chan struct{})
	mockHostNetworkWithDNS(t, ifaces, func(dst netip.Addr) (netip.Addr, bool) {
		if tailscaleIPv4Prefix.Contains(dst) {
			return netip.MustParseAddr("100.64.9.10"), true
		}
		return netip.MustParseAddr("192.168.1.20"), true
	}, func(host string) ([]netip.Addr, error) {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		started <- struct{}{}
		<-release
		active.Add(-1)
		return []netip.Addr{netip.MustParseAddr("100.78.102.7")}, nil
	})

	input := []byte(`proxies:
  - {name: n1, type: http, server: h1.internal.example.cn, port: 8080}
  - {name: n2, type: http, server: h2.internal.example.cn, port: 8080}
  - {name: n3, type: http, server: h3.internal.example.cn, port: 8080}
  - {name: n4, type: http, server: h4.internal.example.cn, port: 8080}
  - {name: n5, type: http, server: h5.internal.example.cn, port: 8080}
  - {name: n6, type: http, server: h6.internal.example.cn, port: 8080}
`)
	done := make(chan error, 1)
	go func() {
		_, err := BindInterface(input, "en0")
		done <- err
	}()
	for range serverDNSMaxConcurrency {
		<-started
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if peak := maxActive.Load(); peak < 2 || peak > serverDNSMaxConcurrency {
		t.Fatalf("expected concurrent DNS lookups between 2 and %d, got peak=%d", serverDNSMaxConcurrency, peak)
	}
}
