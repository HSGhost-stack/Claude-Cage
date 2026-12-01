package pluginplatform

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Limits on the hosts of a secret and of a manifest.
const (
	MaxSecretHosts   = 16
	MaxManifestHosts = 64
)

var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// localSuffixes are names that never leave the local network; a secret must
// not be sent to one, whichever way they resolve.
var localSuffixes = []string{".localhost", ".local", ".internal", ".lan", ".home.arpa", ".arpa", ".invalid", ".test", ".example"}

// Pattern is a parsed host pattern: an exact host such as api.example.com;
// *.example.com for the names one label below example.com, as
// api.example.com but not a.b.example.com; or **.example.com for every name
// below it, at any depth. Neither wildcard matches example.com itself. The
// port is optional and defaults to 443.
type Pattern struct {
	// Wildcard is *. (one label), Deep is **. (any depth).
	Wildcard bool
	Deep     bool
	// Host is the exact host, or for a wildcard the suffix after it.
	Host string
	Port int
}

func (p Pattern) String() string {
	text := p.Host
	if p.Deep {
		text = "**." + text
	} else if p.Wildcard {
		text = "*." + text
	}
	if p.Port != 443 {
		text += ":" + strconv.Itoa(p.Port)
	}
	return text
}

// validDNSName reports whether name is a public-looking DNS name: at least
// two labels, no IP literal, no local-only name.
func validDNSName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return false
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	// An all-digit last label is an IP address in disguise, as 10.1.
	if _, err := strconv.Atoi(labels[len(labels)-1]); err == nil {
		return false
	}
	for _, suffix := range localSuffixes {
		if strings.HasSuffix("."+name, suffix) {
			return false
		}
	}
	return true
}

// ParsePattern reads one host pattern.
func ParsePattern(raw string) (Pattern, bool) {
	if raw == "" || len(raw) > 260 || raw != strings.ToLower(raw) || strings.ContainsAny(raw, "/@?#[] \t") {
		return Pattern{}, false
	}
	p := Pattern{Port: 443}
	host := raw
	if name, port, found := strings.Cut(raw, ":"); found {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
			return Pattern{}, false
		}
		host, p.Port = name, number
	}
	if rest, found := strings.CutPrefix(host, "**."); found {
		p.Deep, host = true, rest
	} else if rest, found := strings.CutPrefix(host, "*."); found {
		p.Wildcard, host = true, rest
	}
	if !validDNSName(host) {
		return Pattern{}, false
	}
	// A public suffix, such as co.uk or github.io, belongs to no one: it is
	// refused outright, and as the base of a wildcard, which would reach
	// every site under it.
	if publicSuffix(host) {
		return Pattern{}, false
	}
	p.Host = host
	return p, true
}

// ParsePatterns reads a list of patterns, which must be valid, distinct and
// between 1 and max long.
func ParsePatterns(raw []string, max int) ([]Pattern, bool) {
	if len(raw) == 0 || len(raw) > max {
		return nil, false
	}
	seen := map[string]bool{}
	patterns := make([]Pattern, 0, len(raw))
	for _, text := range raw {
		p, ok := ParsePattern(text)
		if !ok || seen[p.String()] {
			return nil, false
		}
		seen[p.String()] = true
		patterns = append(patterns, p)
	}
	return patterns, true
}

// Matches reports whether host:port is one the pattern allows.
func (p Pattern) Matches(host string, port int) bool {
	if port != p.Port {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch {
	case p.Deep:
		return strings.HasSuffix(host, "."+p.Host) && len(host) > len(p.Host)+1
	case p.Wildcard:
		label, found := strings.CutSuffix(host, "."+p.Host)
		return found && label != "" && !strings.Contains(label, ".")
	}
	return host == p.Host
}

// Covers reports whether every host the other pattern allows, this one
// allows too: how a secret's hosts are kept inside the manifest's.
func (p Pattern) Covers(other Pattern) bool {
	if p.Port != other.Port {
		return false
	}
	switch {
	case p.Deep:
		// Every name below, and every wildcard at or below the same base.
		return other.Host != p.Host && strings.HasSuffix(other.Host, "."+p.Host) || (other.Wildcard || other.Deep) && other.Host == p.Host
	case p.Wildcard:
		if other.Wildcard || other.Deep {
			return other.Wildcard && other.Host == p.Host
		}
		return p.Matches(other.Host, other.Port)
	}
	return !other.Wildcard && !other.Deep && other.Host == p.Host
}

// publicSuffix reports whether name is a public suffix, ICANN or private
// (as github.io or workers.dev), by the list golang.org/x/net carries.
func publicSuffix(name string) bool {
	suffix, _ := publicsuffix.PublicSuffix(name)
	return suffix == name
}

// AnyMatches reports whether one of the patterns allows host:port.
func AnyMatches(patterns []Pattern, host string, port int) bool {
	for _, p := range patterns {
		if p.Matches(host, port) {
			return true
		}
	}
	return false
}

// AllCovered reports whether every pattern of inner is covered by one of
// outer.
func AllCovered(outer, inner []Pattern) bool {
	for _, p := range inner {
		covered := false
		for _, o := range outer {
			if o.Covers(p) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// ExtraHosts are the requested patterns outside the ceiling: hosts the user
// must approve one by one. An extra host may name one host or one label of
// wildcard, never any depth.
func ExtraHosts(ceiling, requested []Pattern) ([]Pattern, error) {
	var extra []Pattern
	for _, p := range requested {
		if AllCovered(ceiling, []Pattern{p}) {
			continue
		}
		if p.Deep {
			return nil, Fail(CodeHostNotAllowed, "插件声明范围以外的网站不能用 **. 通配："+p.String())
		}
		extra = append(extra, p)
	}
	return extra, nil
}

// PatternStrings writes patterns back.
func PatternStrings(patterns []Pattern) []string {
	out := make([]string, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, p.String())
	}
	return out
}

// CheckURL reads the target of inject-send: https only, to a DNS name, with
// no user information. It returns the URL without fragment, its host and its
// port.
func CheckURL(raw string) (*url.URL, string, int, error) {
	if len(raw) > 8192 || strings.ContainsAny(raw, "\x00\r\n\t ") {
		return nil, "", 0, Fail(CodeURLNotAllowed, "地址无效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.Host == "" {
		return nil, "", 0, Fail(CodeURLNotAllowed, "只能发送到 https 地址")
	}
	if u.User != nil {
		return nil, "", 0, Fail(CodeURLNotAllowed, "地址里不能带用户名或密码")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := 443
	if text := u.Port(); text != "" {
		number, err := strconv.Atoi(text)
		if err != nil || number < 1 || number > 65535 {
			return nil, "", 0, Fail(CodeURLNotAllowed, "端口无效")
		}
		port = number
	}
	if !validDNSName(host) {
		return nil, "", 0, Fail(CodeURLNotAllowed, "只能发送到公开的域名，不能是 IP 地址或本地名称")
	}
	u.Fragment, u.RawFragment = "", ""
	return u, host, port, nil
}
