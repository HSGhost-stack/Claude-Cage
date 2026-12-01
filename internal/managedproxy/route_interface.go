package managedproxy

import (
	"context"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	serverDNSLookupTimeout     = 500 * time.Millisecond
	serverDNSCacheTTL          = 60 * time.Second
	serverDNSFailRetryInterval = 10 * time.Second
	serverDNSCacheMaxEntries   = 256
	serverDNSMaxConcurrency    = 4
)

var (
	tailscaleIPv4Prefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleIPv6Prefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	fakeIPPrefix        = netip.MustParsePrefix("198.18.0.0/15")

	// Local container/VM bridges, hypervisor host-only networks, and host
	// service links that carry private subnets on developer machines. They must
	// not trigger host-OS DNS queries for proxy node domains or become domain
	// route targets.
	localVirtualInterfacePattern = regexp.MustCompile(
		`(?i)^(?:docker.*|br-[0-9a-f]+|virbr.*|podman.*|cni.*|lxcbr.*|lxdbr.*|incusbr.*|mpqemubr.*|veth.*|flannel.*|cilium.*|cali.*|weave|kube-.*|nodelocaldns|vboxnet.*|vmnet.*|vmen(?:et)?[0-9]+|lima[0-9]+|bridge[0-9]+|tap[0-9]+|awdl[0-9]+|llw[0-9]+|p2p[0-9]+|anpi[0-9]+|ap[0-9]+|gif[0-9]+|stf[0-9]+|vethernet \(.*|local area connection\*.*)$`,
	)
)

type hostInterface struct {
	name         string
	prefixes     []netip.Prefix
	localVirtual bool
}

// Package-level hooks for deterministic cross-platform route selection tests.
var (
	listHostInterfaces = systemHostInterfaces
	probeRouteSourceIP = systemRouteSourceIP
	lookupServerIPs    = systemLookupServerIPs
	nowFunc            = time.Now
)

type dnsCacheEntry struct {
	addrs     []netip.Addr
	hasResult bool
	expiresAt time.Time
}

type dnsLookupCall struct {
	done  chan struct{}
	addrs []netip.Addr
	ok    bool
}

type serverDNSCache struct {
	mu         sync.Mutex
	generation uint64
	entries    map[string]dnsCacheEntry
	inflight   map[string]*dnsLookupCall
}

var serverDNS = newServerDNSCache()

func newServerDNSCache() *serverDNSCache {
	return &serverDNSCache{
		entries:  map[string]dnsCacheEntry{},
		inflight: map[string]*dnsLookupCall{},
	}
}

func (c *serverDNSCache) reset() {
	c.mu.Lock()
	c.generation++
	c.entries = map[string]dnsCacheEntry{}
	c.mu.Unlock()
}

func (c *serverDNSCache) needsLookup(host string, retryFailed bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, pending := c.inflight[host]; pending {
		return false
	}
	entry, exists := c.entries[host]
	if !exists || !nowFunc().Before(entry.expiresAt) {
		return true
	}
	return retryFailed && !entry.hasResult
}

func (c *serverDNSCache) lookup(host string, retryFailed bool) ([]netip.Addr, bool) {
	c.mu.Lock()
	now := nowFunc()
	if entry, exists := c.entries[host]; exists && now.Before(entry.expiresAt) {
		if entry.hasResult || !retryFailed {
			c.mu.Unlock()
			return entry.addrs, entry.hasResult
		}
	}
	if call, pending := c.inflight[host]; pending {
		c.mu.Unlock()
		<-call.done
		return call.addrs, call.ok
	}
	gen := c.generation
	call := &dnsLookupCall{done: make(chan struct{})}
	c.inflight[host] = call
	c.mu.Unlock()

	rawAddrs, err := lookupServerIPs(host)
	sanitized := sanitizeResolvedIPs(rawAddrs)

	c.mu.Lock()
	now = nowFunc()
	if c.generation != gen {
		if len(sanitized) > 0 && err == nil {
			call.addrs, call.ok = sanitized, true
		}
		if c.inflight[host] == call {
			delete(c.inflight, host)
		}
		close(call.done)
		c.mu.Unlock()
		return call.addrs, call.ok
	}
	prev, hasPrev := c.entries[host]
	if err == nil && len(sanitized) > 0 {
		if !hasPrev {
			c.evictIfFullLocked(now)
		}
		c.entries[host] = dnsCacheEntry{
			addrs:     sanitized,
			hasResult: true,
			expiresAt: now.Add(serverDNSCacheTTL),
		}
		call.addrs, call.ok = sanitized, true
	} else if hasPrev && prev.hasResult {
		// Transient resolution failure or timeout: keep the last known resolved
		// addresses rather than treating the failure as a deterministic route
		// change and restarting the proxy core.
		c.entries[host] = dnsCacheEntry{
			addrs:     prev.addrs,
			hasResult: true,
			expiresAt: now.Add(serverDNSFailRetryInterval),
		}
		call.addrs, call.ok = prev.addrs, true
	} else {
		if !hasPrev {
			c.evictIfFullLocked(now)
		}
		c.entries[host] = dnsCacheEntry{
			addrs:     nil,
			hasResult: false,
			expiresAt: now.Add(serverDNSFailRetryInterval),
		}
		call.addrs, call.ok = nil, false
	}
	if c.inflight[host] == call {
		delete(c.inflight, host)
	}
	close(call.done)
	c.mu.Unlock()
	return call.addrs, call.ok
}

func (c *serverDNSCache) evictIfFullLocked(now time.Time) {
	if len(c.entries) < serverDNSCacheMaxEntries {
		return
	}
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < serverDNSCacheMaxEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, e := range c.entries {
		if first || e.expiresAt.Before(oldestTime) {
			oldestKey, oldestTime, first = k, e.expiresAt, false
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}

func sanitizeResolvedIPs(addrs []netip.Addr) []netip.Addr {
	if len(addrs) == 0 {
		return nil
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, addr := range addrs {
		addr = addr.WithZone("").Unmap()
		if addr.IsValid() {
			out = append(out, addr)
		}
	}
	return out
}

type nodeInterfaceResolver struct {
	ifaces          []hostInterface
	hasCandidateNIC bool
	sources         map[netip.Addr]netip.Addr
	probed          map[netip.Addr]bool
}

func initNodeInterfaceResolver(physical string, resolver **nodeInterfaceResolver) *nodeInterfaceResolver {
	if *resolver == nil {
		ifaces, err := listHostInterfaces()
		if err != nil {
			ifaces = nil
		}
		*resolver = &nodeInterfaceResolver{
			ifaces:          ifaces,
			hasCandidateNIC: hasCandidateDNSInterface(ifaces, physical),
			sources:         map[netip.Addr]netip.Addr{},
			probed:          map[netip.Addr]bool{},
		}
	}
	return *resolver
}

func (r *nodeInterfaceResolver) routeSource(target netip.Addr) (netip.Addr, bool) {
	if r.probed[target] {
		src := r.sources[target]
		return src, src.IsValid()
	}
	r.probed[target] = true
	src, ok := probeRouteSourceIP(target)
	if ok && src.IsValid() {
		r.sources[target] = src
		return src, true
	}
	return netip.Addr{}, false
}

func (r *nodeInterfaceResolver) hasActiveCandidateInterface(name, physical string) bool {
	if name == "" || name == physical {
		return false
	}
	for _, iface := range r.ifaces {
		if iface.name == name {
			return isCandidateDNSInterface(iface, physical)
		}
	}
	return false
}

// prefetchNodeHosts resolves any uncached direct domain servers with bounded
// concurrency so multi-node configs do not serialize DNS timeouts on startup
// or cache expiry. Steady-state calls with warm cache perform zero lookups.
func prefetchNodeHosts(servers []string, physical string, resolver **nodeInterfaceResolver, retryFailed bool) {
	var unique []string
	seen := map[string]bool{}
	for _, server := range servers {
		if _, ok := parseLiteralServerIP(server); ok {
			continue
		}
		host := normalizeLookupHostname(server)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		unique = append(unique, host)
	}
	if len(unique) == 0 {
		return
	}
	r := initNodeInterfaceResolver(physical, resolver)
	if !r.hasCandidateNIC {
		return
	}
	var uncached []string
	for _, host := range unique {
		if serverDNS.needsLookup(host, retryFailed) {
			uncached = append(uncached, host)
		}
	}
	if len(uncached) <= 1 {
		return
	}
	workers := min(len(uncached), serverDNSMaxConcurrency)
	jobs := make(chan string, len(uncached))
	for _, host := range uncached {
		jobs <- host
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for host := range jobs {
				serverDNS.lookup(host, retryFailed)
			}
		}()
	}
	wg.Wait()
}

func resolveNodeInterface(server, dialerProxy, physical string, resolver **nodeInterfaceResolver, retryFailed bool) (string, bool) {
	// A chained hop dials through its upstream proxy rather than directly from
	// the host network stack, so host interface routing only applies to direct hops.
	if strings.TrimSpace(dialerProxy) != "" {
		return "", false
	}
	if dst, ok := parseLiteralServerIP(server); ok {
		if !needsRouteInterfaceLookup(dst) {
			return "", false
		}
		r := initNodeInterfaceResolver(physical, resolver)
		if len(r.ifaces) == 0 {
			return "", false
		}
		return selectNodeRouteInterface(dst, physical, r.ifaces, r.routeSource), false
	}
	host := normalizeLookupHostname(server)
	if host == "" {
		return "", false
	}
	r := initNodeInterfaceResolver(physical, resolver)
	if !r.hasCandidateNIC {
		return "", false
	}
	addrs, ok := serverDNS.lookup(host, retryFailed)
	if !ok {
		return "", true
	}
	return selectHostRouteInterface(addrs, physical, r.ifaces, r.routeSource), false
}

func normalizeLookupHostname(server string) string {
	host := strings.TrimSpace(server)
	if host == "" || strings.HasPrefix(host, "[") || strings.ContainsAny(host, " \t\r\n/:") {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	// Reject malformed/unusable literal IP strings (e.g. loopback/link-local)
	// that parseLiteralServerIP intentionally excluded.
	if _, err := netip.ParseAddr(host); err == nil || legacyIPv4(host).IsValid() {
		return ""
	}
	return host
}

func hasCandidateDNSInterface(ifaces []hostInterface, physical string) bool {
	for _, iface := range ifaces {
		if isCandidateDNSInterface(iface, physical) {
			return true
		}
	}
	return false
}

// isCandidateDNSInterface narrows when domain-based proxy servers may be sent
// to the host resolver: only when another active interface is either a
// Tailscale interface or a non-virtual/non-fake-IP private-subnet interface
// (such as WireGuard, ZeroTier, or a secondary private LAN NIC). Local
// container/VM bridges (docker0, br-*, virbr0, bridge100, vEthernet (WSL), etc.)
// and host Fake-IP proxy TUNs (198.18.0.0/15) are excluded so they never cause
// proxy node domains to leak to the host system resolver.
func isCandidateDNSInterface(iface hostInterface, physical string) bool {
	if iface.name == "" || iface.name == physical {
		return false
	}
	if hasFakeIPAddr(iface) {
		return false
	}
	if hasTailscaleAddr(iface) {
		return true
	}
	if isLocalVirtualInterface(iface) {
		return false
	}
	return hasDirectPrivateSubnet(iface)
}

func hasFakeIPAddr(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		if fakeIPPrefix.Contains(pf.Addr()) {
			return true
		}
	}
	return false
}

func hasTailscaleAddr(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		if isTailscaleAddr(pf.Addr()) {
			return true
		}
	}
	return false
}

func hasDirectPrivateSubnet(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		addr := pf.Addr()
		if addr.IsPrivate() && pf.Bits() > 0 && pf.Bits() < addr.BitLen() {
			return true
		}
	}
	return false
}

func isLocalVirtualInterface(iface hostInterface) bool {
	return iface.localVirtual || isLocalVirtualInterfaceName(iface.name)
}

func isLocalVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	if localVirtualInterfacePattern.MatchString(lower) {
		return true
	}
	return strings.Contains(lower, "vmware network adapter vmnet") ||
		strings.Contains(lower, "virtualbox host-only")
}

func selectHostRouteInterface(addrs []netip.Addr, physical string, ifaces []hostInterface, routeSource func(netip.Addr) (netip.Addr, bool)) string {
	if len(addrs) == 0 {
		return ""
	}
	chosen := ""
	for _, raw := range addrs {
		dst := raw.WithZone("").Unmap()
		if !dst.IsValid() || dst.IsLoopback() || dst.IsUnspecified() || dst.IsLinkLocalUnicast() || dst.IsMulticast() {
			return ""
		}
		if !needsRouteInterfaceLookup(dst) {
			return ""
		}
		src, ok := routeSource(dst)
		if !ok || !src.IsValid() || src.IsLoopback() || src.IsUnspecified() {
			// Unroutable address family (e.g. AAAA on an IPv4-only host): ignore
			// this record unless no other resolved IP yields a valid route.
			continue
		}
		matched, found := findInterfaceByAddr(ifaces, src)
		if found && matched.name == physical {
			return ""
		}
		if !found || !isCandidateDNSInterface(matched, physical) {
			return ""
		}
		iface := selectNodeRouteInterface(dst, physical, ifaces, routeSource)
		if iface == "" {
			return ""
		}
		if chosen == "" {
			chosen = iface
		} else if chosen != iface {
			return ""
		}
	}
	return chosen
}

func systemLookupServerIPs(host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), serverDNSLookupTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return sanitizeResolvedIPs(addrs), nil
}

func parseLiteralServerIP(server string) (netip.Addr, bool) {
	host := strings.TrimSpace(server)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		addr = legacyIPv4(host)
		if !addr.IsValid() {
			return netip.Addr{}, false
		}
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
		return netip.Addr{}, false
	}
	return addr, true
}

func isTailscaleAddr(addr netip.Addr) bool {
	return tailscaleIPv4Prefix.Contains(addr) || tailscaleIPv6Prefix.Contains(addr)
}

func needsRouteInterfaceLookup(dst netip.Addr) bool {
	return isTailscaleAddr(dst) || dst.IsPrivate()
}

func selectNodeRouteInterface(dst netip.Addr, physical string, ifaces []hostInterface, routeSource func(netip.Addr) (netip.Addr, bool)) string {
	if !needsRouteInterfaceLookup(dst) {
		return ""
	}
	src, ok := routeSource(dst)
	if !ok || !src.IsValid() || src.IsLoopback() || src.IsUnspecified() {
		return ""
	}
	matched, found := findInterfaceByAddr(ifaces, src)
	if !found || matched.name == "" || matched.name == physical {
		return ""
	}
	// Tailscale/CGNAT peers (100.64.0.0/10 and fd7a:115c:a1e0::/48) typically
	// sit on a /32 or /128 tunnel interface, so validate that both destination
	// and chosen source address belong to the same tailnet range. A host VPN or
	// Clash TUN carrying a non-tailnet address (such as 198.18.0.1) is rejected
	// even if it owns the default route.
	if tailscaleIPv4Prefix.Contains(dst) && tailscaleIPv4Prefix.Contains(src) {
		return matched.name
	}
	if tailscaleIPv6Prefix.Contains(dst) && tailscaleIPv6Prefix.Contains(src) {
		return matched.name
	}
	// For RFC 1918 / ULA private addresses, only honor a non-physical interface
	// when the destination falls inside one of that interface's own directly
	// attached subnets (e.g. secondary LAN NIC or WireGuard/ZeroTier subnet),
	// never a 0.0.0.0/0 default-route capture.
	if dst.IsPrivate() {
		for _, pf := range matched.prefixes {
			if pf.Addr().Is4() == dst.Is4() && pf.Bits() > 0 && pf.Bits() < pf.Addr().BitLen() && pf.Contains(dst) {
				return matched.name
			}
		}
	}
	return ""
}

func findInterfaceByAddr(ifaces []hostInterface, addr netip.Addr) (hostInterface, bool) {
	for _, iface := range ifaces {
		for _, pf := range iface.prefixes {
			if pf.Addr() == addr {
				return iface, true
			}
		}
	}
	return hostInterface{}, false
}

func systemHostInterfaces() ([]hostInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]hostInterface, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Name == "" {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var prefixes []netip.Prefix
		for _, addr := range addrs {
			switch a := addr.(type) {
			case *net.IPNet:
				ip, ok := netip.AddrFromSlice(a.IP)
				if !ok {
					continue
				}
				ones, bits := a.Mask.Size()
				if bits == 32 {
					ip = ip.Unmap()
				}
				if pf := netip.PrefixFrom(ip.WithZone(""), ones); pf.IsValid() {
					prefixes = append(prefixes, pf)
				}
			case *net.IPAddr:
				ip, ok := netip.AddrFromSlice(a.IP)
				if !ok {
					continue
				}
				ip = ip.WithZone("").Unmap()
				if pf := netip.PrefixFrom(ip, ip.BitLen()); pf.IsValid() {
					prefixes = append(prefixes, pf)
				}
			}
		}
		if len(prefixes) > 0 {
			out = append(out, hostInterface{
				name:         iface.Name,
				prefixes:     prefixes,
				localVirtual: isOSLocalVirtualInterface(iface.Name),
			})
		}
	}
	return out, nil
}

// systemRouteSourceIP queries the OS routing table (including Windows IP Helper
// routes, macOS scoped routes, and Linux policy routing tables such as
// Tailscale's table 52) without sending any packets on the wire.
func systemRouteSourceIP(dst netip.Addr) (netip.Addr, bool) {
	network := "udp4"
	if dst.Is6() {
		network = "udp6"
	}
	conn, err := net.DialUDP(network, nil, &net.UDPAddr{IP: dst.AsSlice(), Port: 9})
	if err != nil {
		return netip.Addr{}, false
	}
	defer conn.Close()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || local == nil {
		return netip.Addr{}, false
	}
	src, ok := netip.AddrFromSlice(local.IP)
	if !ok {
		return netip.Addr{}, false
	}
	return src.WithZone("").Unmap(), true
}
