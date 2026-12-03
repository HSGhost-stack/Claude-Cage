package cmdclass

import "strings"

// fileReaders are programs that read the files named in their arguments
// and print what they find. Their capability in programCapabilities covers
// running them; the files they read are checked like any other file read,
// so a project file needs nothing more and one outside a project is asked
// about.
var fileReaders = map[string]bool{
	"findstr": true, "rg": true, "grep": true, "egrep": true, "fgrep": true, "sed": true, "awk": true, "gawk": true,
	"sort": true, "fc": true, "comp": true, "more": true, "less": true, "head": true, "tail": true, "cat": true,
	"wc": true, "type": true, "strings": true, "xxd": true, "od": true, "hexdump": true, "base64": true,
	"md5sum": true, "sha1sum": true, "sha256sum": true, "sha512sum": true, "cut": true, "uniq": true, "nl": true,
	"tac": true, "diff": true, "cmp": true, "file": true, "stat": true, "jq": true, "yq": true, "iconv": true,
}

// patternOptions are, for a program whose first argument is a pattern or
// script rather than a file, the options that give the pattern another way;
// with one of them every argument is a file.
var patternOptions = map[string][]string{
	"grep": {"-e", "--regexp", "-f", "--file"}, "egrep": {"-e", "--regexp", "-f", "--file"},
	"fgrep": {"-e", "--regexp", "-f", "--file"}, "rg": {"-e", "--regexp", "-f", "--file"},
	"sed": {"-e", "--expression", "-f", "--file"}, "awk": {"-f", "--file", "-e", "--source"},
	"gawk": {"-f", "--file", "-e", "--source"}, "jq": {"-f", "--from-file"}, "yq": {"-f", "--from-file"},
	"findstr": {"/c:", "/g:"},
}

// readerValueOptions take the next argument as a pattern, glob, type or
// count rather than a file. Only options that take a value in every program
// above are listed: skipping a file by mistake would let it be read.
var readerValueOptions = []string{"-e", "--regexp", "-g", "--glob", "-t", "--type", "-T", "--type-not", "-m", "--max-count", "-A", "-B", "-C", "--context"}

// slashOptions are Windows programs whose options start with a slash.
var slashOptions = map[string]bool{"findstr": true, "sort": true, "fc": true, "comp": true, "more": true, "type": true}

// readFileArgs checks every file a fileReaders program is given.
func (c *classifier) readFileArgs(display, base string, args []word) {
	slash := c.env.Windows && slashOptions[base]
	skipPattern := false
	if markers, ok := patternOptions[base]; ok {
		skipPattern = true
		for _, arg := range args {
			for _, value := range arg.values {
				if slash {
					value = toLower(value)
				}
				if hasOption(value, markers) {
					skipPattern = false
				}
			}
		}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg.known && len(arg.values) > 0 {
			value := arg.values[0]
			if isOptionArg(value, slash) {
				// --file=patterns.txt reads a file too.
				if name, file, found := strings.Cut(value, "="); found && strings.HasPrefix(name, "--") && strings.HasSuffix(name, "file") {
					c.filePath(display, file, accessRead)
				}
				if containsString(readerValueOptions, value) || value == "-F" && (base == "awk" || base == "gawk") {
					i++
				}
				continue
			}
			if skipPattern {
				skipPattern = false
				continue
			}
			for _, v := range arg.values {
				if v != "-" && !isNumber(v) {
					c.filePath(display, v, accessRead)
				}
			}
			continue
		}
		if skipPattern {
			skipPattern = false
			continue
		}
		c.filePart(display, arg, accessRead)
	}
}

// sshFamily are the programs that log in to another computer with this
// account's keys. Logging in is network access; the files they are pointed
// at and the local programs they can be told to start are checked here.
var sshFamily = map[string]bool{"ssh": true, "scp": true, "sftp": true, "rsync": true, "plink": true, "pscp": true}

// sshFileOption says whether an option of program takes a local file, and
// how it is used: the config (-F), a key (-i), a log (-E), sftp's batch of
// commands (-b) and plink's command file (-m). ssh's own -b and -m take a
// bind address and a MAC list.
func sshFileOption(program, option string) (fileAccess, bool) {
	switch {
	case option == "-i" || option == "-F" && program != "rsync":
		return accessRead, true
	case option == "-E" && program != "rsync":
		return accessWrite, true
	case option == "-b" && program == "sftp", option == "-m" && program == "plink":
		return accessRead, true
	}
	return 0, false
}

// sshValueOptions take a value that is not a file: a port, login, cipher,
// forwarding or jump host.
var sshValueOptions = map[string][]string{
	"ssh":   {"-p", "-l", "-L", "-R", "-D", "-W", "-J", "-c", "-m", "-b", "-B", "-e", "-I", "-O", "-Q", "-w", "-S"},
	"scp":   {"-P", "-c", "-l", "-J", "-D", "-X"},
	"sftp":  {"-P", "-c", "-l", "-J", "-B", "-R", "-D", "-X"},
	"plink": {"-P", "-l", "-L", "-R", "-D", "-pw", "-hostkey", "-sercfg", "-load"},
	"pscp":  {"-P", "-l", "-pw", "-hostkey", "-load"},
}

func isSSHFile(program, option string) bool {
	_, ok := sshFileOption(program, option)
	return ok
}

// sshFileSettings are -o settings that name a local file.
var sshFileSettings = map[string]bool{
	"identityfile": true, "certificatefile": true, "userknownhostsfile": true, "globalknownhostsfile": true,
	"include": true, "revokedhostkeys": true, "securitykeyprovider": true, "pkcs11provider": true,
}

// sshProgramSettings are -o settings that make ssh start a program on this
// computer, which is not followed.
var sshProgramSettings = map[string]bool{
	"proxycommand": true, "localcommand": true, "permitlocalcommand": true, "knownhostscommand": true,
	"match": true, "sshaskpass": true,
}

// classifySSHArgs checks an ssh-family program's options and local paths.
// It reports false when the command was refused and nothing else applies.
func (c *classifier) classifySSHArgs(display, base string, args []word) bool {
	copies := base == "scp" || base == "rsync" || base == "pscp"
	// The paths a copy is given, in order; the last is where it copies to.
	type copyPath struct {
		arg   word
		local bool
	}
	var paths []copyPath
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !arg.known || len(arg.values) != 1 {
			if copies {
				paths = append(paths, copyPath{arg, true})
			}
			continue
		}
		value := arg.values[0]
		next := func() (word, bool) {
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return word{}, false
		}
		switch {
		case value == "-G" && base == "ssh":
			c.result.add(display, OutsideFiles, "ssh -G 会打印 ~/.ssh 里的配置")
		case (value == "-S" && base != "ssh") || value == "-e" && base == "rsync" || value == "--rsh" || strings.HasPrefix(value, "--rsh=") ||
			value == "-proxycmd" || base == "rsync" && (value == "--rsync-path" || strings.HasPrefix(value, "--rsync-path=")):
			c.result.add(display, Unrecognized, base+" 的 "+value+" 会启动其他程序")
			return false
		case value == "-o":
			setting, ok := next()
			if !ok || !setting.known || len(setting.values) != 1 {
				c.result.add(display, Unrecognized, base+" 的 -o 设置是算出来的")
				return false
			}
			if !c.sshSetting(display, base, setting.values[0]) {
				return false
			}
		case strings.HasPrefix(value, "-o") && len(value) > 2:
			if !c.sshSetting(display, base, value[2:]) {
				return false
			}
		case isSSHFile(base, value):
			access, _ := sshFileOption(base, value)
			if file, ok := next(); ok {
				c.filePart(display, file, access)
			}
		case containsString(sshValueOptions[base], value):
			next()
		case len(value) > 2 && value[0] == '-' && value[1] != '-' && (value[1] == 'i' || value[1] == 'F' && base != "rsync"):
			// -i~/.ssh/key, -F./config: the file follows the letter.
			c.filePath(display, value[2:], accessRead)
		case strings.HasPrefix(value, "-"):
		default:
			if copies {
				paths = append(paths, copyPath{arg, !remotePath(value, c.env.Windows)})
			}
		}
	}
	for i, p := range paths {
		if !p.local {
			continue
		}
		access := accessRead
		if i == len(paths)-1 && len(paths) > 1 {
			access = accessWrite
		}
		c.filePart(display, p.arg, access)
	}
	return true
}

// sshSetting checks one -o Name=value or "Name value" setting.
func (c *classifier) sshSetting(display, base, setting string) bool {
	name, value, found := strings.Cut(setting, "=")
	if !found {
		name, value, _ = strings.Cut(setting, " ")
	}
	name = toLower(strings.TrimSpace(name))
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	switch {
	case sshProgramSettings[name]:
		c.result.add(display, Unrecognized, base+" 的 "+name+" 会在这台电脑上启动其他程序")
		return false
	case sshFileSettings[name]:
		c.filePath(display, value, accessRead)
	}
	return true
}

// remotePath says a scp or rsync argument names a file on another computer:
// host:path or user@host:path, rsync's host::module, or an scp:// address.
// A Windows drive such as C:\ is local.
func remotePath(value string, windows bool) bool {
	if strings.Contains(value, "://") {
		return true
	}
	colon := strings.Index(value, ":")
	if colon < 0 {
		return false
	}
	if windows && colon == 1 {
		return false
	}
	// A slash before the colon makes it part of a local path.
	return !strings.ContainsAny(value[:colon], `/\`)
}

func hasOption(value string, markers []string) bool {
	for _, marker := range markers {
		if value == marker || strings.HasSuffix(marker, ":") && strings.HasPrefix(value, marker) ||
			strings.HasPrefix(marker, "--") && strings.HasPrefix(value, marker+"=") ||
			!strings.HasPrefix(marker, "--") && len(marker) == 2 && strings.HasPrefix(value, marker) && len(value) > 2 && !strings.HasPrefix(value, "--") {
			return true
		}
	}
	return false
}

// isOptionArg says an argument is an option rather than a file. A lone "-"
// means standard input.
func isOptionArg(value string, slash bool) bool {
	if strings.HasPrefix(value, "-") && value != "-" {
		return true
	}
	// findstr /i, sort /r, but not a Unix path such as /home.
	return slash && strings.HasPrefix(value, "/") && len(value) >= 2 && !strings.Contains(value[1:], "/")
}

func isNumber(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}
