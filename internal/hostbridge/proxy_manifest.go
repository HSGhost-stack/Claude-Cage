package hostbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ProxyTarget is an MCP service already running on this computer, reached
// over streamable HTTP. A plugin whose server is a ProxyTarget has no code:
// Cage connects to the service itself, once for each shared project, and
// offers the service's tools under the plugin's own name. Only this
// computer's own loopback is accepted.
type ProxyTarget struct {
	// Host is 127.0.0.1, ::1 or localhost.
	Host string `json:"host"`
	// Path is the service's MCP endpoint, such as /mcp. Empty means /.
	Path string `json:"path,omitempty"`
	// Port is a fixed port. Exactly one of Port and PortFile is given.
	Port int `json:"port,omitempty"`
	// PortFile names a file inside each shared project that holds the
	// port, read again before every connection: services such as a game
	// engine's editor move to the next free port when theirs is taken.
	PortFile *PortFile `json:"portFile,omitempty"`
	// WaitSeconds is how long a call waits for the service to come back
	// while it is reconnecting; DefaultProxyWait when not given.
	WaitSeconds *int `json:"waitSeconds,omitempty"`
}

// PortFile is a JSON file in the project and the field holding the port.
type PortFile struct {
	// Path is relative to the shared project's folder, written with /.
	Path string `json:"path"`
	// Field is the field holding the port; a dotted name reaches into
	// nested objects. The port may be a number or a string of digits.
	Field string `json:"field"`
}

// Limits of a proxy target.
const (
	DefaultProxyWait = 15 * time.Second
	MaxProxyWait     = 50 * time.Second
	// portFileLimit is the largest port file read.
	portFileLimit = 64 << 10
)

// ProxyHosts are the only hosts a proxy may reach.
var ProxyHosts = []string{"127.0.0.1", "::1", "localhost"}

var (
	portField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}(\.[A-Za-z_][A-Za-z0-9_-]{0,63}){0,3}$`)
	proxyPath = regexp.MustCompile(`^(/[A-Za-z0-9._~!$&'()*+,;=:@%-]*)*$`)
)

// ProxyTarget is the service the plugin forwards, or nil for a plugin
// that runs its own program.
func (m Manifest) ProxyTarget() *ProxyTarget {
	if m.Contributes == nil || len(m.Contributes.MCPServers) == 0 {
		return nil
	}
	return m.Contributes.MCPServers[0].Proxy
}

// IsProxy reports whether the plugin only forwards a service on this
// computer.
func (m Manifest) IsProxy() bool { return m.ProxyTarget() != nil }

// checkProxy validates a forwarded service and what may come with it: the
// service is the plugin's only contribution, and the plugin declares no
// permission, since no program of its own runs.
func (m Manifest) checkProxy(server MCPServer) error {
	target := server.Proxy
	id := server.ID
	switch {
	case m.Kind != KindHost:
		return fmt.Errorf("mcpServers %s: a proxy is for plugins on this computer (kind host)", id)
	case len(m.Contributes.MCPServers) != 1:
		return fmt.Errorf("mcpServers %s: a proxy plugin has exactly one server", id)
	case len(m.Permissions) > 0:
		return fmt.Errorf("mcpServers %s: a proxy plugin runs no program and declares no permissions", id)
	case len(m.Contributes.Views) > 0 || len(m.Contributes.URIHandlers) > 0 || len(m.Contributes.DesktopApps) > 0 || len(m.Contributes.Settings) > 0 || m.Contributes.Platform != nil:
		return fmt.Errorf("mcpServers %s: a proxy plugin contributes only its server: no views, uriHandlers, desktopApps, settings or platform", id)
	case len(m.Roles) > 0:
		return fmt.Errorf("mcpServers %s: a proxy plugin cannot take a role", id)
	case !slices.Contains(ProxyHosts, target.Host):
		return fmt.Errorf("mcpServers %s: proxy host %q is not allowed; only 127.0.0.1, ::1 or localhost on this computer", id, target.Host)
	case len(target.Path) > 200 || !proxyPath.MatchString(target.Path):
		return fmt.Errorf("mcpServers %s: proxy path %q must start with / and hold no query, fragment or spaces", id, target.Path)
	case (target.Port == 0) == (target.PortFile == nil):
		return fmt.Errorf("mcpServers %s: give the proxy either port or portFile", id)
	case target.PortFile == nil && (target.Port < 1 || target.Port > 65535):
		return fmt.Errorf("mcpServers %s: proxy port %d is not between 1 and 65535", id, target.Port)
	case target.WaitSeconds != nil && (*target.WaitSeconds < 0 || time.Duration(*target.WaitSeconds)*time.Second > MaxProxyWait):
		return fmt.Errorf("mcpServers %s: proxy waitSeconds must be between 0 and %d", id, int(MaxProxyWait/time.Second))
	}
	if file := target.PortFile; file != nil {
		switch {
		case !validRelative(file.Path):
			return fmt.Errorf("mcpServers %s: proxy portFile.path %q must be a path inside the project, written with /", id, file.Path)
		case !portField.MatchString(file.Field):
			return fmt.Errorf("mcpServers %s: proxy portFile.field %q must be a field name, optionally dotted", id, file.Field)
		}
	}
	if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], proxySince[:]) < 0 {
		return fmt.Errorf("mcpServers %s: proxy needs engines.cage of at least %d.%d.%d", id, proxySince[0], proxySince[1], proxySince[2])
	}
	return nil
}

// Wait is how long a call waits for the service while reconnecting.
func (t ProxyTarget) Wait() time.Duration {
	if t.WaitSeconds == nil {
		return DefaultProxyWait
	}
	return time.Duration(*t.WaitSeconds) * time.Second
}

// endpoint is the service's address for port.
func (t ProxyTarget) endpoint(port int) string {
	path := t.Path
	if path == "" {
		path = "/"
	}
	host := t.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "http://" + host + ":" + strconv.Itoa(port) + path
}

// errNoPort is a port file missing, unreadable or without the port.
var errNoPort = errors.New("the port file has no port")

// portFileIn is where project dir keeps the port file, after checking that
// the file is a plain file whose real place is inside the project. It also
// returns when the file last changed.
func (f PortFile) portFileIn(dir string) (string, time.Time, error) {
	file := filepath.Join(dir, filepath.FromSlash(f.Path))
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return "", time.Time{}, err
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", time.Time{}, err
	}
	if rel, err := filepath.Rel(root, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", time.Time{}, errors.New("the port file lies outside the project")
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", time.Time{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > portFileLimit {
		return "", time.Time{}, errors.New("the port file is not a small plain file")
	}
	return real, info.ModTime(), nil
}

// Exists reports whether project dir has the port file.
func (f PortFile) Exists(dir string) bool {
	_, _, err := f.portFileIn(dir)
	return err == nil
}

// read returns the port the file in project dir holds, and when the file
// last changed.
func (f PortFile) read(dir string) (int, time.Time, error) {
	file, changed, err := f.portFileIn(dir)
	if err != nil {
		return 0, time.Time{}, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, time.Time{}, err
	}
	// Some editors write a byte order mark.
	data = []byte(strings.TrimPrefix(string(data), "\uFEFF"))
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return 0, time.Time{}, errNoPort
	}
	for _, name := range strings.Split(f.Field, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return 0, time.Time{}, errNoPort
		}
		value = object[name]
	}
	var port int
	switch v := value.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, time.Time{}, errNoPort
		}
		port = int(v)
	case string:
		if port, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
			return 0, time.Time{}, errNoPort
		}
	default:
		return 0, time.Time{}, errNoPort
	}
	if port < 1 || port > 65535 {
		return 0, time.Time{}, errNoPort
	}
	return port, changed, nil
}
