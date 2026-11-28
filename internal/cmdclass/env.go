package cmdclass

import (
	"net"
	"path"
	"slices"
	"strings"
)

// Env is what classifying a command needs to know about where it runs.
type Env struct {
	// Windows says paths are Windows paths: case-insensitive, either slash.
	Windows bool
	// Dir is the directory the command starts in.
	Dir string
	// Roots are the shared project folders; files inside them are project
	// files.
	Roots []string
	// Ports are the loopback ports the user allowed for local services.
	Ports []int
	// Hosts are the local network hosts commands may reach, as an IP
	// address optionally with a port.
	Hosts []string
	// Assigned puts programs and cmdlets the built-in lists do not know
	// under a capability, by lower-case name (with or without .exe) or full
	// path.
	Assigned map[string]Capability
	// MapPath, if set, turns a path a shell spells its own way (Git Bash's
	// /e/...) into this computer's spelling.
	MapPath func(string) string
}

// clean normalises p for its platform, keeping it absolute if it was.
func (e Env) clean(p string) string {
	if !e.Windows {
		return path.Clean(p)
	}
	p = strings.ReplaceAll(p, "/", `\`)
	prefix := ""
	switch {
	case len(p) >= 2 && p[1] == ':':
		prefix, p = strings.ToUpper(p[:1])+":", p[2:]
	case strings.HasPrefix(p, `\\`):
		prefix, p = `\\`, p[2:]
	}
	rooted := strings.HasPrefix(p, `\`)
	var parts []string
	for _, segment := range strings.Split(p, `\`) {
		switch segment {
		case "", ".":
		case "..":
			if len(parts) > 0 && parts[len(parts)-1] != ".." {
				parts = parts[:len(parts)-1]
			} else if !rooted {
				parts = append(parts, "..")
			}
		default:
			parts = append(parts, segment)
		}
	}
	joined := strings.Join(parts, `\`)
	if rooted {
		joined = `\` + joined
	}
	return prefix + joined
}

// isAbs says p names one place whatever the current directory.
func (e Env) isAbs(p string) bool {
	if !e.Windows {
		return strings.HasPrefix(p, "/")
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

// isUNC says p names a file on another computer.
func (e Env) isUNC(p string) bool {
	return e.Windows && (strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//"))
}

// resolve gives p as an absolute path, against dir when relative. ok is
// false when it cannot be known.
func (e Env) resolve(dir, p string) (string, bool) {
	if p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "~") {
		return "", false
	}
	if e.MapPath != nil {
		p = e.MapPath(p)
	}
	if e.isAbs(p) {
		return e.clean(p), true
	}
	if e.Windows && (len(p) >= 2 && p[1] == ':' || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/")) {
		// Drive-relative or root-relative: depends on state not known here.
		return "", false
	}
	if dir == "" {
		return "", false
	}
	if e.Windows {
		return e.clean(dir + `\` + p), true
	}
	return path.Join(dir, p), true
}

// inside says whether absolute path p lies in one of the project roots.
func (e Env) inside(p string) bool {
	p = e.clean(p)
	for _, root := range e.Roots {
		root = e.clean(root)
		if e.Windows {
			lp, lr := strings.ToLower(p), strings.TrimSuffix(strings.ToLower(root), `\`)
			if lp == lr || strings.HasPrefix(lp, lr+`\`) {
				return true
			}
			continue
		}
		r := strings.TrimSuffix(root, "/")
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

// assigned is the capability the user gave a program, by path or name.
func (e Env) assigned(program string) (Capability, bool) {
	if len(e.Assigned) == 0 {
		return "", false
	}
	key := strings.ToLower(program)
	if c, ok := e.Assigned[key]; ok {
		return c, true
	}
	base := programBase(program, e.Windows)
	for _, name := range []string{base, base + ".exe"} {
		if c, ok := e.Assigned[name]; ok {
			return c, true
		}
	}
	return "", false
}

// allowedPort says a loopback port is on the user's list.
func (e Env) allowedPort(port int) bool { return slices.Contains(e.Ports, port) }

// allowedHost says host (and port, "" when not known) is on the user's list
// of local network hosts.
func (e Env) allowedHost(host, port string) bool {
	for _, entry := range e.Hosts {
		h, p, err := net.SplitHostPort(entry)
		if err != nil {
			h, p = entry, ""
		}
		if strings.EqualFold(strings.Trim(h, "[]"), host) && (p == "" || p == port) {
			return true
		}
	}
	return false
}

// programBase is a program's name without directory or Windows extension,
// lower-cased: what the built-in lists know it by.
func programBase(program string, windows bool) string {
	name := program
	if windows {
		name = strings.ReplaceAll(name, `\`, "/")
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.ToLower(name)
	if windows {
		for _, ext := range []string{".exe", ".cmd", ".bat", ".com"} {
			if trimmed, found := strings.CutSuffix(name, ext); found {
				return trimmed
			}
		}
	}
	return name
}
