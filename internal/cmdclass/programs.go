package cmdclass

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// word is one argument as far as it can be known before the command runs.
type word struct {
	// text is how it is written in the command.
	text string
	// values are what it may come to; known is false when that depends on
	// something only the running command has.
	values []string
	known  bool
	// prefix, for a word not known in full, is how it starts.
	prefix string
}

func literal(text string) word { return word{text: text, values: []string{text}, known: true} }

func dynamic(text string) word { return word{text: text} }

// programs the built-in lists know, by lower-case base name. Ones with
// rules of their own are handled in classifyProgram.
var programCapabilities = map[string]Capability{
	// Development tools and builds. They can do anything a script can; the
	// egress filter is what keeps their traffic on this computer.
	"python": DevTools, "python3": DevTools, "py": DevTools, "pythonw": DevTools, "pip": DevTools, "pip3": DevTools,
	"node": DevTools, "npm": DevTools, "npx": DevTools, "pnpm": DevTools, "yarn": DevTools, "tsc": DevTools,
	"dotnet": DevTools, "msbuild": DevTools, "csc": DevTools, "cl": DevTools, "link": DevTools, "cmake": DevTools,
	"make": DevTools, "mingw32-make": DevTools, "ninja": DevTools, "gradle": DevTools, "gradlew": DevTools,
	"java": DevTools, "javac": DevTools, "mvn": DevTools, "go": DevTools, "gofmt": DevTools, "cargo": DevTools, "rustc": DevTools,
	"protoc": DevTools, "tar": DevTools, "7z": DevTools, "7za": DevTools,
	"rg": DevTools, "findstr": DevTools, "fc": DevTools, "sort": DevTools, "more": DevTools, "less": DevTools,
	"grep": DevTools, "sed": DevTools, "awk": DevTools, "head": DevTools, "tail": DevTools, "wc": DevTools,
	"cat": DevTools, "ls": DevTools, "echo": DevTools, "printf": DevTools, "true": DevTools, "false": DevTools,
	"test": DevTools, "diff": DevTools, "patch": DevTools, "cut": DevTools, "tr": DevTools, "uniq": DevTools,
	"xargs": DevTools, "find": DevTools, "basename": DevTools, "dirname": DevTools, "jq": DevTools, "sleep": DevTools,
	"pwd": DevTools, "dir": DevTools, "type": DevTools, "where": DevTools,

	// Version control.
	"svn": VCSSync, "svnversion": VCSSync, "svnadmin": VCSSync, "git": VCSSync, "tortoiseproc": VCSSync,

	// Network and environment details of this computer.
	"ipconfig": HostInfo, "hostname": HostInfo, "whoami": HostInfo, "systeminfo": HostInfo, "getmac": HostInfo,
	"nslookup": HostInfo, "ping": HostInfo, "tracert": HostInfo, "pathping": HostInfo, "arp": HostInfo,
	"route": HostInfo, "netstat": HostInfo, "nbtstat": HostInfo, "tasklist": HostInfo, "driverquery": HostInfo,
	"ver": HostInfo, "msinfo32": HostInfo, "dxdiag": HostInfo, "qwinsta": HostInfo, "query": HostInfo,
	"set": HostInfo, "env": HostInfo, "printenv": HostInfo, "uname": HostInfo, "ifconfig": HostInfo, "ip": HostInfo,
	"dig": HostInfo, "host": HostInfo, "traceroute": HostInfo, "id": HostInfo, "sw_vers": HostInfo, "lsb_release": HostInfo,
	"scutil": HostInfo, "networksetup": HostInfo, "system_profiler": HostInfo, "wmic": HostInfo,

	// Changes to the system.
	"reg": SystemChange, "regedit": SystemChange, "sc": SystemChange, "schtasks": SystemChange, "netsh": SystemChange,
	"msiexec": SystemChange, "winget": SystemChange, "choco": SystemChange, "scoop": SystemChange, "wusa": SystemChange,
	"dism": SystemChange, "bcdedit": SystemChange, "takeown": SystemChange, "icacls": SystemChange, "cacls": SystemChange,
	"setx": SystemChange, "powercfg": SystemChange, "net": SystemChange, "net1": SystemChange, "shutdown": SystemChange,
	"at": SystemChange, "runas": SystemChange, "sudo": SystemChange, "gsudo": SystemChange, "launchctl": SystemChange,
	"systemctl": SystemChange, "crontab": SystemChange, "apt": SystemChange, "apt-get": SystemChange, "brew": SystemChange,
	"defaults": SystemChange, "chown": SystemChange, "mshta": SystemChange, "rundll32": SystemChange, "regsvr32": SystemChange,
	"explorer": Egress, "start": Egress, "cmstp": SystemChange, "wscript": SystemChange, "cscript": SystemChange,

	// Sending data off this computer.
	"ssh": Egress, "scp": Egress, "sftp": Egress, "ftp": Egress, "tftp": Egress, "telnet": Egress, "nc": Egress,
	"ncat": Egress, "netcat": Egress, "bitsadmin": Egress, "certutil": Egress, "rclone": Egress, "aria2c": Egress,
	"rsync": Egress, "plink": Egress, "pscp": Egress, "socat": Egress, "open": Egress, "xdg-open": Egress,

	// Shells nested in a command: what they run is a string this command
	// computes or hides, so they are not followed.
	"powershell": Unrecognized, "pwsh": Unrecognized, "wsl": Unrecognized,
}

// svnRunsPrograms are svn options that name a program for svn to start.
var svnRunsPrograms = []string{"--diff-cmd", "--diff3-cmd", "--editor-cmd", "--config-option", "--config-dir", "--extensions"}

// classifyProgram adds what running program with args needs.
func (c *classifier) classifyProgram(display, program string, args []word) {
	env := c.env
	base := programBase(program, env.Windows)
	if env.Windows && env.isUNC(program) {
		c.result.add(display, Egress, "从其他计算机启动程序")
		return
	}
	switch base {
	case "svn":
		for _, arg := range args {
			for _, value := range arg.values {
				for _, option := range svnRunsPrograms {
					if value == option || strings.HasPrefix(value, option+"=") {
						c.result.add(display, Unrecognized, "svn 的 "+option+" 会启动其他程序")
						return
					}
				}
			}
		}
		c.result.add(display, VCSSync, "")
		c.remoteURLs(display, args)
		return
	case "git":
		for _, arg := range args {
			for _, value := range arg.values {
				if value == "-c" || value == "--config-env" || strings.HasPrefix(value, "--config-env=") || strings.HasPrefix(value, "--exec-path") {
					c.result.add(display, Unrecognized, "git 的 "+value+" 可以让 git 启动其他程序")
					return
				}
			}
		}
		c.result.add(display, VCSSync, "")
		if len(args) > 0 && args[0].known && containsString(networkSubcommands["git"], toLower(args[0].values[0])) {
			c.remoteURLs(display, args[1:])
		}
		return
	case "curl", "wget":
		c.classifyURLs(display, args, true)
		return
	case "cmd":
		c.classifyNestedCmd(display, args)
		return
	case "bash", "sh", "zsh":
		c.classifyNestedBash(display, args)
		return
	}
	if base == "python" || base == "python3" || base == "py" {
		// python -m pip install ...
		for i, arg := range args {
			if arg.known && len(arg.values) == 1 && arg.values[0] == "-m" && i+1 < len(args) && args[i+1].known &&
				(args[i+1].values[0] == "pip" || args[i+1].values[0] == "pip3") && packageInstalls("pip", args[i+2:]) {
				c.result.add(display, Egress, "安装软件包需要联网")
			}
		}
	}
	if packageInstalls(base, args) {
		c.result.add(display, DevTools, "")
		c.result.add(display, Egress, "安装或发布软件包需要联网")
		return
	}
	if fileReaders[base] {
		c.readFileArgs(display, base, args)
	}
	if sshFamily[base] && !c.classifySSHArgs(display, base, args) {
		return
	}
	if capability, ok := programCapabilities[base]; ok {
		note := ""
		if capability == Unrecognized {
			note = "嵌套的 Shell 不会被逐条检查，请直接用这个 Shell 发送命令"
		}
		c.result.add(display, capability, note)
		return
	}
	if capability, ok := env.assigned(program); ok {
		c.result.add(display, capability, "")
		return
	}
	c.result.add(display, Unrecognized, "不认识的程序 "+base)
}

// classifyURLs looks at the addresses a network program or cmdlet is given.
// This computer's own address on a listed port is a local service, a
// listed local network host is allowed; anything else is a request for
// network access, noted with its target so the dialog can show it.
func (c *classifier) classifyURLs(display string, args []word, program bool) {
	found := false
	for _, arg := range args {
		if !arg.known {
			if looksLikeURL(arg.text) {
				found = true
				if host, port, ok := urlHost(arg.text); ok {
					c.addTarget(display, host, port, arg.text)
				} else {
					c.result.add(display, Egress, "目标地址是算出来的："+arg.text)
				}
			}
			continue
		}
		for _, value := range arg.values {
			if !looksLikeURL(value) && !(program && strings.Contains(value, ".") && !strings.HasPrefix(value, "-")) {
				continue
			}
			found = true
			host, port, ok := urlHost(value)
			if !ok {
				c.result.add(display, Egress, "目标 "+value)
				continue
			}
			c.addTarget(display, host, port, value)
		}
	}
	if !found {
		c.result.add(display, Egress, "看不出目标地址")
	}
}

// addTarget classifies reaching host:port, written as target.
func (c *classifier) addTarget(display, host, port, target string) {
	switch {
	case isLoopback(host):
		c.addLoopback(display, port)
	case c.env.allowedHost(host, port):
		c.result.add(display, LocalDevService, "白名单局域网主机 "+host)
	default:
		c.result.add(display, Egress, "目标 "+target)
	}
}

func (c *classifier) addLoopback(display, port string) {
	if port == "" {
		c.result.add(display, Egress, "访问本机时没有写端口")
		return
	}
	if n, err := strconv.Atoi(port); err == nil {
		if !c.env.allowedPort(n) {
			c.result.add(display, Egress, "本机端口 "+port+" 不在设置里添加的端口中")
			return
		}
	}
	// A port only known when the command runs is held to the list by the
	// egress filter instead.
	c.result.add(display, LocalDevService, "")
}

// remoteURLs adds a request for network access for each address in args
// that is not a listed local network host. Version control and package
// tools whose target cannot be seen are left to the egress filter: they
// are blocked if they reach out, and the caller is told to ask.
func (c *classifier) remoteURLs(display string, args []word) {
	for _, arg := range args {
		for _, value := range arg.values {
			if strings.HasPrefix(value, "-") {
				continue
			}
			target := value
			if !looksLikeURL(target) {
				// scp-like git remotes: user@host:path
				at, colon := strings.Index(target, "@"), strings.Index(target, ":")
				if at < 0 || colon < at || strings.Contains(target[:colon], "/") {
					continue
				}
				target = "ssh://" + target[at+1:colon]
			}
			host, port, ok := urlHost(target)
			if !ok {
				if u, err := url.Parse(target); err == nil && u.Hostname() != "" {
					host, port, ok = strings.ToLower(u.Hostname()), u.Port(), true
				}
			}
			if !ok {
				c.result.add(display, Egress, "目标 "+value)
				continue
			}
			if isLoopback(host) || c.env.allowedHost(host, port) {
				continue
			}
			c.result.add(display, Egress, "目标 "+value)
		}
	}
}

// networkSubcommands are the subcommands of tools that fetch from or send
// to the internet.
var networkSubcommands = map[string][]string{
	"git":    {"clone", "fetch", "pull", "push", "ls-remote", "submodule", "remote"},
	"svn":    {"checkout", "co", "export", "import", "list", "ls", "info", "log", "cat", "diff", "copy", "cp", "mkdir", "delete", "del", "rm", "move", "mv", "switch", "relocate", "merge", "mergeinfo", "blame", "propget", "proplist"},
	"npm":    {"install", "i", "ci", "add", "update", "up", "publish", "view", "info"},
	"pnpm":   {"install", "i", "add", "update", "up", "publish", "dlx"},
	"yarn":   {"install", "add", "upgrade", "up", "publish", "dlx"},
	"npx":    {""},
	"pip":    {"install", "download", "search"},
	"pip3":   {"install", "download", "search"},
	"nuget":  {"install", "restore", "push", "update"},
	"dotnet": {"restore", "add", "tool", "nuget", "new"},
	"go":     {"get", "install", "mod"},
	"cargo":  {"install", "fetch", "publish", "update", "search"},
	"gem":    {"install", "update", "push"},
}

// packageInstalls says a command fetches packages from the internet, given
// its program and arguments.
func packageInstalls(base string, args []word) bool {
	subs, ok := networkSubcommands[base]
	if !ok || base == "git" || base == "svn" {
		return false
	}
	if base == "npx" {
		return true
	}
	first := ""
	for _, arg := range args {
		if len(arg.values) == 1 && !strings.HasPrefix(arg.values[0], "-") {
			first = toLower(arg.values[0])
			break
		}
	}
	switch base {
	case "dotnet":
		if first == "add" {
			return wordsContain(args, "package")
		}
		if first == "new" {
			return wordsContain(args, "install")
		}
		if first == "tool" {
			return wordsContain(args, "install") || wordsContain(args, "update")
		}
	case "go":
		if first == "mod" {
			return wordsContain(args, "download")
		}
	}
	return containsString(subs, first)
}

func wordsContain(args []word, value string) bool {
	for _, arg := range args {
		for _, v := range arg.values {
			if strings.EqualFold(v, value) {
				return true
			}
		}
	}
	return false
}

func looksLikeURL(text string) bool {
	lower := strings.ToLower(strings.Trim(text, `"'`))
	for _, scheme := range []string{"http://", "https://", "ftp://", "ws://", "wss://", "file://", "svn://", "ssh://"} {
		if strings.HasPrefix(lower, scheme) {
			return true
		}
	}
	return false
}

// urlHost finds the host and port in a URL. In one known only in part, the
// host must still be written out; a port that is not stays empty only when
// none is written, and comes back as "?" when it is computed.
func urlHost(text string) (host, port string, ok bool) {
	text = strings.Trim(text, `"'`)
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}
	scheme, rest, _ := strings.Cut(text, "://")
	authority := rest
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	if strings.Contains(authority, "@") {
		return "", "", false
	}
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return "", "", false
		}
		host, port = authority[1:end], strings.TrimPrefix(authority[end+1:], ":")
	} else if h, p, found := strings.Cut(authority, ":"); found {
		host, port = h, p
	} else {
		host = authority
	}
	if strings.ContainsAny(host, "$`(){}") || host == "" {
		return "", "", false
	}
	if strings.ContainsAny(port, "$`(){}") {
		port = "?"
	}
	if port == "" {
		if u, err := url.Parse(text); err == nil && u.Port() == "" {
			switch strings.ToLower(scheme) {
			case "http", "ws":
				port = "80"
			case "https", "wss":
				port = "443"
			}
		}
	}
	return strings.ToLower(host), port, true
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Known says the built-in lists already put name, a program or a
// PowerShell command, under a capability, so the user cannot assign it.
func Known(name string) bool {
	lower := toLower(name)
	if _, ok := psCmdlets[lower]; ok || specialCmdlets[lower] {
		return true
	}
	if _, ok := psAliases[lower]; ok {
		return true
	}
	for _, windows := range []bool{true, false} {
		if _, ok := programCapabilities[programBase(name, windows)]; ok {
			return true
		}
	}
	switch programBase(name, true) {
	case "svn", "git", "curl", "wget", "cmd", "bash", "sh", "zsh":
		return true
	}
	return false
}
