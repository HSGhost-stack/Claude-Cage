// Package egress keeps the programs Claude starts on this computer off the
// network, except for the loopback ports and local network hosts the user
// lists. Commands without network access run under a restricted copy of
// the user's token that carries MarkerSID among its restricting SIDs (see
// markers.go); their children inherit it.
// Windows Filtering Platform filters match that mark and block every other
// connection, so the same program run by the user is not affected.
//
// The filters cannot test for a restricting SID directly: an access check
// grants an ACE only when both the token's enabled SIDs and its restricting
// SIDs allow it. So the filters' condition denies the marker and allows
// everyone (MarkedSDDL): an unmarked token passes the check and a marked
// one fails it, and the filters match the failures (FWP_MATCH_NOT_EQUAL).
// Whether Windows evaluates the restricting SIDs this way for the
// ALE_USER_ID condition is what the probe (cmd/cage-egress-probe) checks
// on a real machine before the filters are installed for good.
package egress

import (
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// MarkedSDDL is the security descriptor the filters test tokens against:
// it denies the marker and allows every identity a token's restricting
// SIDs usually include (Everyone, the null SID, RESTRICTED, all application
// packages), so that only a marked token fails the check.
const MarkedSDDL = "O:SYG:SYD:(D;;CC;;;" + MarkerSID + ")(A;;CC;;;WD)(A;;CC;;;S-1-0-0)(A;;CC;;;RC)(A;;CC;;;AC)(A;;CC;;;S-1-15-2-2)"

// Layer is where a filter applies.
type Layer int

const (
	ConnectV4 Layer = iota
	ConnectV6
	AcceptV4
	AcceptV6
)

func (l Layer) String() string {
	return [...]string{"connect-v4", "connect-v6", "accept-v4", "accept-v6"}[l]
}

// Filter is one rule: for marked programs, permit or block connections to
// (or, at an accept layer, from) Remote, optionally only on Port.
type Filter struct {
	Name   string
	Layer  Layer
	Permit bool
	// Weight orders the rules: higher first. Blocks sit below permits.
	Weight uint8
	// Remote, if valid, limits the rule to these addresses.
	Remote netip.Prefix
	// Port, if not zero, limits the rule to this remote port.
	Port uint16
}

// Whitelist is what marked programs may reach.
type Whitelist struct {
	// Ports are loopback ports.
	Ports []int
	// Hosts are local network hosts, as an IP address optionally with a
	// port.
	Hosts []string
}

// Plan is the filters that enforce w.
func Plan(w Whitelist) ([]Filter, error) {
	var filters []Filter
	loop4, loop6 := netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")
	ports := append([]int(nil), w.Ports...)
	sort.Ints(ports)
	for _, port := range ports {
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("port %d is not valid", port)
		}
		p := uint16(port)
		filters = append(filters,
			Filter{Name: "loopback port " + strconv.Itoa(port), Layer: ConnectV4, Permit: true, Weight: 14, Remote: loop4, Port: p},
			Filter{Name: "loopback port " + strconv.Itoa(port), Layer: ConnectV6, Permit: true, Weight: 14, Remote: loop6, Port: p})
	}
	for _, host := range w.Hosts {
		addr, port, err := parseHost(host)
		if err != nil {
			return nil, err
		}
		layer := ConnectV4
		if addr.Is6() {
			layer = ConnectV6
		}
		filters = append(filters, Filter{Name: "local network host " + host, Layer: layer, Permit: true, Weight: 13,
			Remote: netip.PrefixFrom(addr, addr.BitLen()), Port: port})
	}
	filters = append(filters,
		// Programs Claude starts may serve this computer, not the network.
		Filter{Name: "loopback inbound", Layer: AcceptV4, Permit: true, Weight: 14, Remote: loop4},
		Filter{Name: "loopback inbound", Layer: AcceptV6, Permit: true, Weight: 14, Remote: loop6},
		Filter{Name: "block outbound", Layer: ConnectV4, Weight: 1},
		Filter{Name: "block outbound", Layer: ConnectV6, Weight: 1},
		Filter{Name: "block inbound", Layer: AcceptV4, Weight: 1},
		Filter{Name: "block inbound", Layer: AcceptV6, Weight: 1})
	return filters, nil
}

// parseHost reads a local network host, as settings store it.
func parseHost(text string) (netip.Addr, uint16, error) {
	host, portText := text, ""
	if h, p, err := net.SplitHostPort(text); err == nil {
		host, portText = h, p
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, 0, fmt.Errorf("%q is not an IP address", text)
	}
	addr = addr.Unmap()
	if !addr.IsPrivate() && !addr.IsLinkLocalUnicast() {
		return netip.Addr{}, 0, fmt.Errorf("%q is not on the local network", text)
	}
	var port uint16
	if portText != "" {
		n, err := strconv.Atoi(portText)
		if err != nil || n < 1 || n > 65535 {
			return netip.Addr{}, 0, fmt.Errorf("%q has an invalid port", text)
		}
		port = uint16(n)
	}
	return addr, port, nil
}

// PlanVersion changes whenever the filters Plan makes change shape, so an
// older installation is reinstalled.
const PlanVersion = 1
