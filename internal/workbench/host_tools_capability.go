package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
)

// hostCapabilities is the user's table of what Claude may do on this
// computer without asking: a mode for each capability, programs the
// built-in lists do not know put under one, and the addresses commands may
// reach. It applies to every project. Only this computer's own window
// changes it (see setHostCapabilities); the file sits in Cage's profile,
// which commands Claude runs cannot write once the egress protection is in
// place.
type hostCapabilities struct {
	path string
	mu   sync.Mutex
}

type hostCapabilityFile struct {
	Version int `json:"version"`
	// Modes are the user's changes from the defaults.
	Modes map[cmdclass.Capability]cmdclass.Mode `json:"modes,omitempty"`
	// Assigned puts unlisted programs under a capability, by lower-case
	// name or full path.
	Assigned map[string]cmdclass.Capability `json:"assigned,omitempty"`
	// Ports are loopback ports commands may reach (local dev services).
	Ports []int `json:"ports,omitempty"`
	// LANHosts are hosts on the local network commands may reach, as an IP
	// address, optionally with a port.
	LANHosts []string `json:"lan_hosts,omitempty"`
}

func (s *Server) hostCapabilityStore() *hostCapabilities {
	s.hostCapabilitiesOnce.Do(func() {
		s.hostCapabilities = &hostCapabilities{path: filepath.Join(s.profile, "host-capabilities.json")}
	})
	return s.hostCapabilities
}

// read loads the table every time, as the grants do: another store may
// have written it. A file that cannot be read changes nothing from the
// defaults.
func (h *hostCapabilities) read() hostCapabilityFile {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.load()
}

func (h *hostCapabilities) load() hostCapabilityFile {
	file, _ := h.loadChecked()
	return file
}

// A setup failure must not be interpreted as a request for empty rules.
func (h *hostCapabilities) loadChecked() (hostCapabilityFile, error) {
	var file hostCapabilityFile
	data, err := os.ReadFile(h.path)
	if err != nil {
		return hostCapabilityFile{}, err
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return hostCapabilityFile{}, err
	}
	// Whatever the file says, a red line stays refused and a mode is one
	// the table offers.
	for c, mode := range file.Modes {
		if info, ok := cmdclass.Lookup(c); !ok || info.RedLine || mode != cmdclass.Allow && mode != cmdclass.Ask || info.NoAlways && mode == cmdclass.Allow {
			delete(file.Modes, c)
		}
	}
	for name, c := range file.Assigned {
		if info, ok := cmdclass.Lookup(c); !ok || !info.Assignable {
			delete(file.Assigned, name)
		}
	}
	file.Ports = slices.DeleteFunc(file.Ports, func(p int) bool { return p < 1 || p > 65535 })
	file.LANHosts = slices.DeleteFunc(file.LANHosts, func(h string) bool { return validLANHost(h) != nil })
	return file, nil
}

func (h *hostCapabilities) update(change func(*hostCapabilityFile) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	file := h.load()
	if err := change(&file); err != nil {
		return err
	}
	file.Version = 1
	return writePrivate(h.path, file)
}

// mode is the current mode of capability c.
func (f hostCapabilityFile) mode(c cmdclass.Capability) cmdclass.Mode {
	info, ok := cmdclass.Lookup(c)
	if !ok || info.RedLine {
		return cmdclass.Deny
	}
	if mode, ok := f.Modes[c]; ok {
		return mode
	}
	return info.Default
}

// allowAlways turns the capabilities a dialog asked about into always
// allowed: the user's "always allow".
func (h *hostCapabilities) allowAlways(capabilities []cmdclass.Capability) error {
	return h.update(func(f *hostCapabilityFile) error {
		for _, c := range capabilities {
			if info, ok := cmdclass.Lookup(c); ok && !info.RedLine && !info.NoAlways {
				if f.Modes == nil {
					f.Modes = map[cmdclass.Capability]cmdclass.Mode{}
				}
				if info.Default == cmdclass.Allow {
					delete(f.Modes, c)
				} else {
					f.Modes[c] = cmdclass.Allow
				}
			}
		}
		return nil
	})
}

// hostCapabilityChange is one change the user makes to the table.
type hostCapabilityChange struct {
	// Capability and Mode set a capability's mode; an empty mode goes back
	// to the default.
	Capability cmdclass.Capability `json:"capability,omitempty"`
	Mode       *cmdclass.Mode      `json:"mode,omitempty"`
	// Program and AssignTo put a program under a capability; an empty
	// AssignTo takes it out.
	Program  string               `json:"program,omitempty"`
	AssignTo *cmdclass.Capability `json:"assign_to,omitempty"`
	Ports    *[]int               `json:"ports,omitempty"`
	LANHosts *[]string            `json:"lan_hosts,omitempty"`
}

func (h *hostCapabilities) apply(change hostCapabilityChange) error {
	return h.update(func(f *hostCapabilityFile) error {
		if change.Mode != nil {
			info, ok := cmdclass.Lookup(change.Capability)
			switch {
			case !ok:
				return errors.New("没有这项能力")
			case info.RedLine:
				return errors.New("「" + info.Label + "」始终直接拒绝，不能更改")
			case info.NoAlways && *change.Mode == cmdclass.Allow:
				return errors.New("「" + info.Label + "」每次都要确认，不能设为始终允许")
			}
			switch *change.Mode {
			case "":
				delete(f.Modes, change.Capability)
			case cmdclass.Allow, cmdclass.Ask:
				if f.Modes == nil {
					f.Modes = map[cmdclass.Capability]cmdclass.Mode{}
				}
				if *change.Mode == info.Default {
					delete(f.Modes, change.Capability)
				} else {
					f.Modes[change.Capability] = *change.Mode
				}
			default:
				return errors.New("只能设为始终允许或询问")
			}
		}
		if change.AssignTo != nil {
			name := normalAssignedName(change.Program)
			if name == "" {
				return errors.New("请填写程序名或完整路径")
			}
			if cmdclass.Known(name) {
				return errors.New("「" + change.Program + "」已在内置列表里，不能重新归类")
			}
			if *change.AssignTo == "" {
				delete(f.Assigned, name)
			} else {
				info, ok := cmdclass.Lookup(*change.AssignTo)
				if !ok || !info.Assignable {
					return errors.New("程序只能归到始终允许或询问类的能力下")
				}
				if f.Assigned == nil {
					f.Assigned = map[string]cmdclass.Capability{}
				}
				f.Assigned[name] = *change.AssignTo
			}
		}
		if change.Ports != nil {
			ports := slices.Clone(*change.Ports)
			for _, p := range ports {
				if p < 1 || p > 65535 {
					return fmt.Errorf("端口 %d 无效", p)
				}
			}
			sort.Ints(ports)
			f.Ports = slices.Compact(ports)
		}
		if change.LANHosts != nil {
			var hosts []string
			for _, host := range *change.LANHosts {
				host = strings.TrimSpace(host)
				if host == "" {
					continue
				}
				if err := validLANHost(host); err != nil {
					return err
				}
				if !slices.Contains(hosts, host) {
					hosts = append(hosts, host)
				}
			}
			f.LANHosts = hosts
		}
		return nil
	})
}

// normalAssignedName is how a program is recorded: its full path, or its
// name with .exe, lower-cased.
func normalAssignedName(program string) string {
	name := strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(program), `"'`)))
	if strings.ContainsAny(name, "\x00\n\r\t") {
		return ""
	}
	return name
}

// validLANHost accepts an address on the local network, optionally with a
// port: the egress filter allows it by address, so names are not accepted.
func validLANHost(text string) error {
	host, port := text, ""
	if h, p, err := net.SplitHostPort(text); err == nil {
		host, port = h, p
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("「%s」不是 IP 地址；局域网主机请填写 IP，例如 10.20.30.40 或 10.20.30.40:3690", text)
	}
	if !ip.IsPrivate() && !ip.IsLinkLocalUnicast() {
		return fmt.Errorf("「%s」不是局域网地址", text)
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("「%s」的端口无效", text)
		}
	}
	return nil
}

// hostCapabilityView is the table as the plugin page shows it.
type hostCapabilityView struct {
	Capabilities []hostCapabilityRow `json:"capabilities"`
	Assigned     []hostAssignedRow   `json:"assigned"`
	Ports        []int               `json:"ports"`
	LANHosts     []string            `json:"lan_hosts"`
}

type hostCapabilityRow struct {
	cmdclass.Info
	Mode cmdclass.Mode `json:"mode"`
}

type hostAssignedRow struct {
	Program    string              `json:"program"`
	Capability cmdclass.Capability `json:"capability"`
}

func (f hostCapabilityFile) view() hostCapabilityView {
	view := hostCapabilityView{Capabilities: []hostCapabilityRow{}, Assigned: []hostAssignedRow{}, Ports: []int{}, LANHosts: []string{}}
	for _, info := range cmdclass.All {
		view.Capabilities = append(view.Capabilities, hostCapabilityRow{Info: info, Mode: f.mode(info.ID)})
	}
	for name, c := range f.Assigned {
		view.Assigned = append(view.Assigned, hostAssignedRow{Program: name, Capability: c})
	}
	sort.Slice(view.Assigned, func(i, j int) bool { return view.Assigned[i].Program < view.Assigned[j].Program })
	view.Ports = append(view.Ports, f.Ports...)
	view.LANHosts = append(view.LANHosts, f.LANHosts...)
	return view
}

// capabilityDecision applies the table to what a request needs: any part
// refused refuses it all, any part asked about asks, else it runs. Parts
// with no capability, such as a plugin declaring nothing, are asked about.
func capabilityDecision(parts []cmdclass.Part, table hostCapabilityFile) hostDecision {
	var refused []string
	var asked []cmdclass.Capability
	network := false
	for i, part := range parts {
		mode := table.mode(part.Capability)
		switch mode {
		case cmdclass.Deny:
			refused = append(refused, describePart(i, len(parts), part))
		case cmdclass.Ask:
			if !slices.Contains(asked, part.Capability) {
				asked = append(asked, part.Capability)
			}
		}
		// A network part the user set to always allow still needs the
		// network: the run it allows must not carry the egress marker.
		if info, _ := cmdclass.Lookup(part.Capability); info.Network && mode != cmdclass.Deny {
			network = true
		}
	}
	if len(refused) > 0 {
		return hostDecision{verdict: verdictDeny, reason: "按能力规则直接拒绝：" + strings.Join(refused, "；")}
	}
	if len(asked) == 0 && len(parts) > 0 {
		return hostDecision{verdict: verdictAllow, runNetwork: network}
	}
	decision := hostDecision{verdict: verdictAsk, asked: asked, allowOnTimeout: len(asked) > 0, runNetwork: network}
	for _, c := range asked {
		info, _ := cmdclass.Lookup(c)
		decision.allowOnTimeout = decision.allowOnTimeout && info.AllowOnTimeout
		decision.network = decision.network || info.Network
		decision.noAlways = decision.noAlways || info.NoAlways
	}
	return decision
}

// networkTargets lists where the parts asking for network access go, for
// the dialog: each host once, as the command itself is shown above it.
func networkTargets(parts []cmdclass.Part) string {
	var lines []string
	for _, part := range parts {
		if info, _ := cmdclass.Lookup(part.Capability); info.Network {
			if line := "　" + networkTarget(part); !slices.Contains(lines, line) {
				lines = append(lines, line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// networkTarget is where a part goes: the host (and port, when written) of
// the address its note names; otherwise the note, which then says why the
// target cannot be seen, or the part itself when there is no note.
func networkTarget(part cmdclass.Part) string {
	if value, ok := strings.CutPrefix(part.Note, "目标 "); ok {
		return targetHost(value)
	}
	if part.Note != "" {
		return part.Note
	}
	return part.Text
}

// targetHost is the host[:port] of an address as a command wrote it: a URL,
// an scp-like remote (user@host:path) or a bare host/path; the address
// itself when no host can be read from it.
func targetHost(value string) string {
	if u, err := url.Parse(value); err == nil && u.Host != "" {
		return u.Host
	}
	if at, colon := strings.Index(value, "@"), strings.Index(value, ":"); at >= 0 && colon > at+1 && !strings.Contains(value[:colon], "/") {
		return value[at+1 : colon]
	}
	if !strings.Contains(value, "://") {
		if u, err := url.Parse("//" + value); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return value
}

// networkNote is what a request for network access on this computer says.
const networkNote = "这次联网从你的电脑直接发出，用的是电脑本身的网络，不经过 Cage 环境的网络，不会改变模型的出口。"

// guestNetworkNote is what a request for network access by a plugin running
// inside the environment says: its connections leave through the
// environment's network, not from this computer directly.
const guestNetworkNote = "这个插件在 Cage 环境里运行，联网走环境的网络出口，不是从你的电脑直接发出。"

func describePart(index, total int, part cmdclass.Part) string {
	text := "「" + part.Text + "」属于「" + cmdclass.Label(part.Capability) + "」"
	if total > 1 {
		text = "第 " + strconv.Itoa(index+1) + " 部分" + text
	}
	if part.Note != "" {
		text += "（" + part.Note + "）"
	}
	return text
}

// partsMessage lists what a request needs, for the dialog.
func partsMessage(parts []cmdclass.Part, table hostCapabilityFile) string {
	var lines []string
	for _, part := range parts {
		mark := "　"
		if table.mode(part.Capability) == cmdclass.Ask {
			mark = "？"
		}
		line := mark + cmdclass.Label(part.Capability) + "：" + part.Text
		if part.Note != "" {
			line += "（" + part.Note + "）"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func capabilityLabels(capabilities []cmdclass.Capability) string {
	var labels []string
	for _, c := range capabilities {
		labels = append(labels, "「"+cmdclass.Label(c)+"」")
	}
	return strings.Join(labels, "、")
}
