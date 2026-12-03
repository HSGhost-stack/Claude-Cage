package hostbridge

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/user"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The placeholders that stand in for this computer's identifying details in
// what a tool returns. They are plain ASCII, so they survive any encoding a
// caller uses, and the doubled braces do not occur in ordinary output.
// IP and MAC addresses are numbered, {{HOST_IP_1}}, {{HOST_MAC_1}} and so on,
// and keep their number for as long as this program runs.
const (
	PlaceholderHome   = "{{HOST_HOME}}"
	PlaceholderUser   = "{{HOST_USER}}"
	PlaceholderName   = "{{HOST_NAME}}"
	PlaceholderDomain = "{{HOST_DOMAIN}}"
	// PlaceholderUserDir stands in for any other folder directly under a
	// users folder: another account's, or this account's in a spelling the
	// rules above do not know. It is never restored.
	PlaceholderUserDir = "{{USER_DIR}}"
	placeholderIP      = "{{HOST_IP_%d}}"
	placeholderMAC     = "{{HOST_MAC_%d}}"
)

// HostIdentity is what identifies this computer and its user. Every field
// may hold several spellings of the same thing.
type HostIdentity struct {
	Users     []string
	Computers []string
	Domains   []string
	// Homes are the user's profile folders, as this computer spells them.
	Homes []string
	IPs   []net.IP
	MACs  []net.HardwareAddr
}

// CurrentHostIdentity reads this computer's identity from the system.
func CurrentHostIdentity() HostIdentity {
	var id HostIdentity
	if current, err := user.Current(); err == nil {
		name := current.Username
		if domain, rest, found := strings.Cut(name, `\`); found {
			id.Domains = append(id.Domains, domain)
			name = rest
		}
		id.Users = append(id.Users, name)
		id.Homes = append(id.Homes, current.HomeDir)
	}
	id.Users = append(id.Users, os.Getenv("USERNAME"), os.Getenv("USER"))
	if name, err := os.Hostname(); err == nil {
		id.Computers = append(id.Computers, name)
		// A fully qualified name also counts by its first label.
		if first, _, found := strings.Cut(name, "."); found {
			id.Computers = append(id.Computers, first)
		}
	}
	id.Computers = append(id.Computers, os.Getenv("COMPUTERNAME"))
	// USERDNSDOMAIN is left alone on purpose: work servers such as the
	// version-control host live under it, and their names must stay usable.
	id.Domains = append(id.Domains, os.Getenv("USERDOMAIN"))
	if home, err := os.UserHomeDir(); err == nil {
		id.Homes = append(id.Homes, home)
	}
	id.Homes = append(id.Homes, os.Getenv("USERPROFILE"))
	// Programs may print the profile folder in its 8.3 form, such as
	// C:\Users\ALICEW~1, which no other spelling matches.
	for _, home := range id.Homes {
		if short := shortPath(home); short != "" {
			id.Homes = append(id.Homes, short)
		}
	}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if len(iface.HardwareAddr) == 6 {
			id.MACs = append(id.MACs, iface.HardwareAddr)
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				id.IPs = append(id.IPs, ipnet.IP)
			}
		}
	}
	return id
}

// Account and domain names too generic to replace wherever they appear as a
// word; they are still replaced inside the profile folder's path.
var genericNames = []string{"user", "users", "admin", "administrator", "owner", "default", "public", "test", "dev", "pc", "home", "workgroup", "azuread", "microsoftaccount", "localhost"}

// Scrubber replaces this computer's identifying details with placeholders
// in what tools return. A nil Scrubber changes nothing.
type Scrubber struct {
	load   func() HostIdentity
	maxAge time.Duration

	mu       sync.Mutex
	loaded   time.Time
	rules    []scrubRule
	home     string
	ipIndex  map[string]int
	macIndex map[string]int
}

type scrubKind int

const (
	scrubPath scrubKind = iota
	scrubName
	scrubIPv4
	scrubIPv6
	scrubMAC
)

type scrubRule struct {
	// needle is matched with ASCII letters folded to lower case.
	needle      string
	placeholder string
	kind        scrubKind
}

// NewScrubber returns a Scrubber that reads the identity with load, again
// once a minute since addresses change. load nil reads this computer's.
func NewScrubber(load func() HostIdentity) *Scrubber {
	if load == nil {
		load = CurrentHostIdentity
	}
	return &Scrubber{load: load, maxAge: time.Minute, ipIndex: map[string]int{}, macIndex: map[string]int{}}
}

func (s *Scrubber) current() ([]scrubRule, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rules == nil || time.Since(s.loaded) > s.maxAge {
		s.rules, s.home = s.build(s.load())
		s.loaded = time.Now()
	}
	return s.rules, s.home
}

// build turns an identity into rules, longest needle first so that a
// profile path wins over the user name inside it.
func (s *Scrubber) build(id HostIdentity) ([]scrubRule, string) {
	rules := []scrubRule{}
	seen := map[string]bool{}
	add := func(needle, placeholder string, kind scrubKind) {
		folded := foldASCII(needle)
		if needle == "" || seen[folded] {
			return
		}
		seen[folded] = true
		rules = append(rules, scrubRule{needle: folded, placeholder: placeholder, kind: kind})
	}
	home := ""
	for _, each := range id.Homes {
		each = strings.TrimRight(strings.TrimSpace(each), `\/`)
		// A root or a bare drive is not a profile folder.
		if len(each) < 4 {
			continue
		}
		if home == "" {
			home = each
		}
		for _, spelling := range homeSpellings(each) {
			add(spelling, PlaceholderHome, scrubPath)
		}
	}
	names := func(values []string, placeholder string) {
		for _, value := range values {
			value = strings.TrimSpace(value)
			// A short or generic name would replace ordinary words.
			if utf8.RuneCountInString(value) < 3 || slices.Contains(genericNames, foldASCII(value)) || seen[foldASCII(value)] {
				continue
			}
			add(value, placeholder, scrubName)
		}
	}
	names(id.Users, PlaceholderUser)
	names(id.Computers, PlaceholderName)
	names(id.Domains, PlaceholderDomain)
	for _, ip := range id.IPs {
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		text := ip.String()
		index, known := s.ipIndex[text]
		if !known {
			index = len(s.ipIndex) + 1
			s.ipIndex[text] = index
		}
		kind := scrubIPv6
		if ip.To4() != nil {
			kind = scrubIPv4
		}
		add(text, strings.Replace(placeholderIP, "%d", strconv.Itoa(index), 1), kind)
	}
	for _, mac := range id.MACs {
		if len(mac) != 6 || bytes.Equal(mac, make([]byte, 6)) {
			continue
		}
		text := strings.ToLower(mac.String())
		index, known := s.macIndex[text]
		if !known {
			index = len(s.macIndex) + 1
			s.macIndex[text] = index
		}
		placeholder := strings.Replace(placeholderMAC, "%d", strconv.Itoa(index), 1)
		add(text, placeholder, scrubMAC)
		add(strings.ReplaceAll(text, ":", "-"), placeholder, scrubMAC)
		add(strings.ReplaceAll(text, ":", ""), placeholder, scrubMAC)
	}
	slices.SortStableFunc(rules, func(a, b scrubRule) int { return len(b.needle) - len(a.needle) })
	return rules, home
}

// homeSpellings are the ways output may write a profile folder: as given,
// with the other slash, with backslashes escaped as in JSON, as Git Bash
// writes a Windows path, and percent-encoded as in a URL.
func homeSpellings(home string) []string {
	spellings := []string{home}
	if strings.Contains(home, `\`) {
		forward := strings.ReplaceAll(home, `\`, "/")
		spellings = append(spellings, forward, strings.ReplaceAll(home, `\`, `\\`))
		if len(forward) > 2 && forward[1] == ':' {
			spellings = append(spellings, "/"+strings.ToLower(forward[:1])+forward[2:])
		}
		for _, slash := range []string{"%5C", "%2F"} {
			encoded := strings.ReplaceAll(home, `\`, slash)
			spellings = append(spellings, encoded)
			if len(encoded) > 2 && encoded[1] == ':' {
				spellings = append(spellings, encoded[:1]+"%3A"+encoded[2:])
			}
		}
	}
	return spellings
}

// Scrub returns text with this computer's details replaced.
func (s *Scrubber) Scrub(text string) string {
	if s == nil || text == "" {
		return text
	}
	rules, _ := s.current()
	return scrubUserDirs(scrubWith(rules, text))
}

// The folders that hold one folder per account: C:\Users\<name> in any
// slash, escaping or percent-encoding; Git Bash's /c/Users/<name>; and the
// Unix /home/<name> and macOS /Users/<name>. A users folder further down a
// path, such as a project's Assets/Users, does not start a match.
var userDirPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[a-z](?::|%3a)(?:\\+|/|%5c|%2f)users(?:\\+|/|%5c|%2f)`),
	regexp.MustCompile(`(?i)(?:^|[\s"'=(:,;\[])/[a-z]/users/`),
	regexp.MustCompile(`(?:^|[\s"'=(:,;\[])/(?:home|Users)/`),
}

// sharedUserDirs are folders under a users folder that belong to no one.
var sharedUserDirs = []string{"public", "default", "all", "all users", "default user", "shared"}

// scrubUserDirs replaces the account folder name after a users folder with
// a placeholder, whoever's it is. The profile rules catch this account's
// folder in the spellings they know; this catches the rest, such as another
// account's folder or a spelling of this one no rule has.
func scrubUserDirs(text string) string {
	for _, pattern := range userDirPatterns {
		locations := pattern.FindAllStringIndex(text, -1)
		if locations == nil {
			continue
		}
		var out strings.Builder
		last := 0
		for _, loc := range locations {
			end := loc[1]
			if end < last {
				continue
			}
			name := userDirName(text[end:])
			if name == "" || slices.Contains(sharedUserDirs, foldASCII(name)) {
				continue
			}
			out.WriteString(text[last:end])
			out.WriteString(PlaceholderUserDir)
			last = end + len(name)
		}
		out.WriteString(text[last:])
		text = out.String()
	}
	return text
}

// userDirName is the folder name text starts with: up to the next slash,
// quote, space or other character a folder name or the line around it ends
// with. A placeholder already there is not a name.
func userDirName(text string) string {
	end := strings.IndexAny(text, "\\/%\"'<>|:*?,;()[]{}\r\n\t ")
	if end < 0 {
		end = len(text)
	}
	// "All Users" and "Default User" hold a space.
	for _, shared := range []string{"all users", "default user"} {
		if len(text) >= len(shared) && foldASCII(text[:len(shared)]) == shared {
			return text[:len(shared)]
		}
	}
	return text[:end]
}

func scrubWith(rules []scrubRule, text string) string {
	if len(rules) == 0 {
		return text
	}
	folded := foldASCII(text)
	type match struct {
		start, end  int
		placeholder string
	}
	var matches []match
	for _, rule := range rules {
		for from := 0; from < len(folded); {
			at := strings.Index(folded[from:], rule.needle)
			if at < 0 {
				break
			}
			start := from + at
			end := start + len(rule.needle)
			if rule.bounded(folded, start, end) {
				matches = append(matches, match{start, end, rule.placeholder})
				from = end
			} else {
				from = start + 1
			}
		}
	}
	if len(matches) == 0 {
		return text
	}
	// Earlier first; at the same place the longer rule, which came first.
	slices.SortStableFunc(matches, func(a, b match) int { return a.start - b.start })
	var out strings.Builder
	last := 0
	for _, m := range matches {
		if m.start < last {
			continue
		}
		out.WriteString(text[last:m.start])
		out.WriteString(m.placeholder)
		last = m.end
	}
	out.WriteString(text[last:])
	return out.String()
}

// bounded reports whether the match stands on its own rather than being part
// of a longer word, number or address.
func (r scrubRule) bounded(text string, start, end int) bool {
	before, after := byte(0), byte(0)
	if start > 0 {
		before = text[start-1]
	}
	if end < len(text) {
		after = text[end]
	}
	beyond := func(at int) byte {
		if at >= 0 && at < len(text) {
			return text[at]
		}
		return 0
	}
	switch r.kind {
	case scrubPath:
		// A longer folder name that only starts like the profile is another
		// folder.
		return !isWordByte(before) && !isWordByte(after) && after != '.' && after != '-'
	case scrubName:
		// A dot between letters makes a dotted host name, such as a work
		// server's, which is left alone.
		if isWordByte(before) || isWordByte(after) {
			return false
		}
		if before == '.' && isWordByte(beyond(start-2)) || after == '.' && isWordByte(beyond(end+1)) {
			return false
		}
		return true
	case scrubIPv4:
		if isDigit(before) || before == '.' || isDigit(after) {
			return false
		}
		return !(after == '.' && isDigit(beyond(end+1)))
	case scrubIPv6, scrubMAC:
		return !isHexByte(before) && !isHexByte(after) && before != ':' && after != ':' && before != '-' && after != '-'
	}
	return true
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isHexByte(b byte) bool { return isDigit(b) || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' }

func isWordByte(b byte) bool {
	return isDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

// foldASCII lowers ASCII letters only, so byte offsets stay the same.
func foldASCII(text string) string {
	for i := 0; i < len(text); i++ {
		if c := text[i]; c >= 'A' && c <= 'Z' {
			b := []byte(text)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return text
}

// ScrubError returns err with its text scrubbed, or err itself when the text
// has nothing to replace, so its type is kept where nothing is hidden.
func (s *Scrubber) ScrubError(err error) error {
	if s == nil || err == nil {
		return err
	}
	text := err.Error()
	if clean := s.Scrub(text); clean != text {
		return scrubbedError{clean, err}
	}
	return err
}

type scrubbedError struct {
	text  string
	cause error
}

func (e scrubbedError) Error() string { return e.text }
func (e scrubbedError) Unwrap() error { return e.cause }

// ScrubResult scrubs a tool's result in place: its text, embedded resources
// and structured content. Images are passed on as they are.
func (s *Scrubber) ScrubResult(result *mcp.CallToolResult) {
	if s == nil {
		return
	}
	MapResultText(result, s.Scrub)
}

// MapResultText applies change, in place, to the text of a tool's result:
// its text, embedded resources, links and structured content.
func MapResultText(result *mcp.CallToolResult, change func(string) string) {
	if result == nil {
		return
	}
	for _, content := range result.Content {
		switch c := content.(type) {
		case *mcp.TextContent:
			c.Text = change(c.Text)
		case *mcp.EmbeddedResource:
			if c.Resource != nil {
				c.Resource.Text = change(c.Resource.Text)
				c.Resource.URI = change(c.Resource.URI)
			}
		case *mcp.ResourceLink:
			c.URI = change(c.URI)
		}
	}
	if result.StructuredContent != nil {
		if raw, err := json.Marshal(result.StructuredContent); err == nil {
			if clean, changed := mapJSONStrings(raw, change); changed {
				result.StructuredContent = clean
			}
		}
	}
}

// scrubPrompt scrubs the text of a prompt a plugin returned, in place.
func (s *Scrubber) scrubPrompt(result *mcp.GetPromptResult) {
	if s == nil {
		return
	}
	mapPromptText(result, s.Scrub)
}

func mapPromptText(result *mcp.GetPromptResult, change func(string) string) {
	if result == nil {
		return
	}
	result.Description = change(result.Description)
	for _, message := range result.Messages {
		if message == nil {
			continue
		}
		switch c := message.Content.(type) {
		case *mcp.TextContent:
			c.Text = change(c.Text)
		case *mcp.EmbeddedResource:
			if c.Resource != nil {
				c.Resource.Text = change(c.Resource.Text)
			}
		}
	}
}

// mapJSONStrings applies change to every string, keys included, in a JSON
// value. It reports whether anything changed; raw is returned as it was
// otherwise, so its formatting stays.
func mapJSONStrings(raw json.RawMessage, change func(string) string) (json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return raw, false
	}
	changed := false
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			if next := change(v); next != v {
				changed = true
				return next
			}
			return v
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
			return v
		case map[string]any:
			out := make(map[string]any, len(v))
			for key, item := range v {
				next := change(key)
				if next != key {
					changed = true
				}
				out[next] = walk(item)
			}
			return out
		}
		return v
	}
	value = walk(value)
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw, false
	}
	return encoded, true
}

// Restore puts real values back where a caller wrote placeholders, before
// anything runs on this computer. See RestoreHostPaths for what is restored.
func (s *Scrubber) Restore(text string) string {
	if s == nil {
		return text
	}
	_, home := s.current()
	return RestoreHostPaths(text, home)
}

// RestoreJSON restores placeholders inside the strings of a JSON value, such
// as a plugin tool's arguments, so escaping stays correct.
func (s *Scrubber) RestoreJSON(raw json.RawMessage) json.RawMessage {
	if s == nil || !bytes.Contains(raw, []byte(PlaceholderHome)) {
		return raw
	}
	restored, _ := mapJSONStrings(raw, s.Restore)
	return restored
}

// RestoreHostPaths turns the profile-folder placeholder back into home where
// it begins a path: at the start of the text or after a character that
// cannot be part of a path, and followed by a slash or backslash, as in
// {{HOST_HOME}}\AppData. A forward slash gets home spelled with forward
// slashes, which every shell on this computer accepts.
//
// Only paths are restored. The user, computer and domain names and the IP
// and MAC addresses stay placeholders, so a command that needs them fails
// instead of handing them back to the caller.
func RestoreHostPaths(text, home string) string {
	if home == "" || !strings.Contains(text, PlaceholderHome) {
		return text
	}
	var out strings.Builder
	rest := text
	for {
		at := strings.Index(rest, PlaceholderHome)
		if at < 0 {
			out.WriteString(rest)
			break
		}
		consumed := len(text) - len(rest)
		end := at + len(PlaceholderHome)
		before := byte(0)
		if consumed+at > 0 {
			before = text[consumed+at-1]
		}
		after := byte(0)
		if end < len(rest) {
			after = rest[end]
		}
		out.WriteString(rest[:at])
		switch {
		case isPathByte(before) || after != '\\' && after != '/':
			out.WriteString(PlaceholderHome)
		case after == '/':
			out.WriteString(strings.ReplaceAll(home, `\`, "/"))
		default:
			out.WriteString(home)
		}
		rest = rest[end:]
	}
	return out.String()
}

// isPathByte is a character that would make a placeholder after it the
// middle of a path or word rather than its start.
func isPathByte(b byte) bool {
	return isWordByte(b) || b == '.' || b == '-' || b == '\\' || b == '/' || b >= 0x80
}
