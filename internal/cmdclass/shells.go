package cmdclass

import (
	"strings"
)

// maxNesting bounds commands nested in commands (cmd /c "...").
const maxNesting = 2

// ClassifyCmd finds what a cmd.exe command does. Only plain commands joined
// by & && || | and redirections to written-out files are followed; any
// expansion (%VAR%, !VAR!), escape (^), grouping or input redirection makes
// the whole command unrecognised, since what runs is then computed.
func ClassifyCmd(command string, env Env) Result {
	c := newClassifier(env, shellCmd)
	c.classifyCmdText(command)
	return c.result
}

// ClassifyBash finds what a POSIX shell command does (Git Bash on Windows,
// the system shell elsewhere). Only plain commands joined by ; && || | & or
// new lines, with quoted words and redirections to written-out files, are
// followed; any expansion ($, backquotes), grouping, here-documents or
// unquoted backslashes make the whole command unrecognised.
func ClassifyBash(command string, env Env) Result {
	c := newClassifier(env, shellBash)
	c.classifyBashText(command)
	return c.result
}

type token struct {
	text string
	// op is a separator (&, |, ;) or a redirection (>, >>, 2>, ...).
	op     string
	quoted bool
}

func (c *classifier) classifyCmdText(command string) {
	if strings.ContainsAny(command, "%!^()<\n\r") {
		c.result.add(command, Unrecognized, "cmd 命令里有变量展开、转义、括号或输入重定向，无法确认会运行什么")
		return
	}
	tokens, ok := tokenize(command, false)
	if !ok {
		c.result.add(command, Unrecognized, "引号没有配对")
		return
	}
	for _, segment := range segments(tokens) {
		c.classifyCmdSegment(segment)
	}
}

func (c *classifier) classifyBashText(command string) {
	if bad := bashUnsafe(command); bad != "" {
		c.result.add(command, Unrecognized, bad)
		return
	}
	tokens, ok := tokenize(command, true)
	if !ok {
		c.result.add(command, Unrecognized, "引号没有配对")
		return
	}
	for _, segment := range segments(tokens) {
		c.classifyBashSegment(segment)
	}
}

// bashUnsafe says why a command uses syntax whose result is computed.
func bashUnsafe(command string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(command); i++ {
		ch := command[i]
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
			}
		case ch == '\'' && !inDouble:
			inSingle = true
		case ch == '"':
			inDouble = !inDouble
		case ch == '$' || ch == '`':
			return "命令里有变量或命令替换（$、反引号），无法确认会运行什么"
		case inDouble:
		case ch == '\\':
			return "命令里有不在引号内的反斜杠，请把路径放进单引号"
		case strings.IndexByte("(){}<", ch) >= 0:
			return "命令里有分组、子 Shell 或输入重定向，无法确认会运行什么"
		}
	}
	return ""
}

// tokenize splits a command into words, separators and redirections.
// Quotes are removed; posix also allows single quotes.
func tokenize(command string, posix bool) ([]token, bool) {
	var tokens []token
	var current strings.Builder
	inWord, quoted := false, false
	flush := func() {
		if inWord {
			tokens = append(tokens, token{text: current.String(), quoted: quoted})
		}
		current.Reset()
		inWord, quoted = false, false
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		switch {
		case ch == '"' || posix && ch == '\'':
			end := strings.IndexByte(command[i+1:], ch)
			if end < 0 {
				return nil, false
			}
			current.WriteString(command[i+1 : i+1+end])
			inWord, quoted = true, true
			i += end + 1
		case ch == ' ' || ch == '\t':
			flush()
		case ch == '\n' && posix || ch == ';' && posix:
			flush()
			tokens = append(tokens, token{op: ";"})
		case ch == '&' || ch == '|':
			if ch == '&' && i+1 < len(command) && command[i+1] == '>' {
				flush()
				op := "&>"
				i++
				if i+1 < len(command) && command[i+1] == '>' {
					op, i = "&>>", i+1
				}
				tokens = append(tokens, token{op: op})
				continue
			}
			flush()
			op := string(ch)
			if i+1 < len(command) && command[i+1] == ch {
				op += string(ch)
				i++
			}
			tokens = append(tokens, token{op: op})
		case ch == '>':
			stream := ""
			if inWord && !quoted && (current.String() == "1" || current.String() == "2") {
				stream = current.String()
				current.Reset()
				inWord = false
			}
			flush()
			op := stream + ">"
			if i+1 < len(command) && command[i+1] == '>' {
				op += ">"
				i++
			}
			if i+2 < len(command) && command[i+1] == '&' && (command[i+2] == '1' || command[i+2] == '2') {
				i += 2
				op = "merge"
			}
			tokens = append(tokens, token{op: op})
		default:
			current.WriteByte(ch)
			inWord = true
		}
	}
	flush()
	return tokens, true
}

// segment is one simple command: its words and where its output goes.
type segment struct {
	words   []token
	targets []string
	text    string
}

func segments(tokens []token) []segment {
	var out []segment
	var current segment
	end := func() {
		if len(current.words) > 0 || len(current.targets) > 0 {
			var parts []string
			for _, w := range current.words {
				parts = append(parts, w.text)
			}
			current.text = strings.Join(parts, " ")
			out = append(out, current)
		}
		current = segment{}
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch t.op {
		case "":
			current.words = append(current.words, t)
		case "merge":
		case ">", ">>", "1>", "1>>", "2>", "2>>", "&>", "&>>":
			if i+1 < len(tokens) && tokens[i+1].op == "" {
				i++
				current.targets = append(current.targets, tokens[i].text)
			} else {
				current.targets = append(current.targets, "")
			}
		default:
			end()
		}
	}
	end()
	return out
}

func (s segment) args() []word {
	var out []word
	for _, w := range s.words[1:] {
		out = append(out, literal(w.text))
	}
	return out
}

// nonOptions are the arguments that are not options.
func nonOptions(words []token, optionPrefix string) []string {
	var out []string
	for _, w := range words {
		if !w.quoted && strings.HasPrefix(w.text, optionPrefix) && w.text != optionPrefix {
			continue
		}
		out = append(out, w.text)
	}
	return out
}

func (c *classifier) redirects(s segment) {
	for _, target := range s.targets {
		if target == "" {
			c.result.add(s.text, Unrecognized, "重定向没有写目标")
			continue
		}
		c.filePath(s.text, target, accessWrite)
	}
}

func (c *classifier) classifyCmdSegment(s segment) {
	c.redirects(s)
	if len(s.words) == 0 {
		return
	}
	name := strings.TrimPrefix(s.words[0].text, "@")
	args := s.words[1:]
	display := s.text
	switch toLower(name) {
	case "echo", "rem", "cls", "title", "exit", "pause", "break":
	case "cd", "chdir", "pushd":
		rest := nonOptions(args, "/")
		c.cwd = ""
		if len(rest) == 1 {
			if p, ok := c.env.resolve(c.env.Dir, rest[0]); ok {
				c.cwd = p
			}
		}
	case "popd":
		c.cwd = ""
	case "set":
		if len(args) == 0 || !strings.Contains(args[0].text, "=") {
			c.result.add(display, HostInfo, "读取环境变量")
		}
	case "ver", "vol", "path":
		c.result.add(display, HostInfo, "")
	case "dir", "type":
		paths := nonOptions(args, "/")
		if len(paths) == 0 {
			paths = []string{"."}
		}
		for _, p := range paths {
			c.filePath(display, p, accessRead)
		}
	case "copy", "xcopy", "robocopy", "move":
		paths := nonOptions(args, "/")
		if len(paths) < 2 {
			c.result.add(display, Unrecognized, "没有写目标路径")
			return
		}
		access := accessRead
		if toLower(name) == "move" {
			access = accessDelete
		}
		for _, p := range paths[:len(paths)-1] {
			c.filePath(display, p, access)
		}
		c.filePath(display, paths[len(paths)-1], accessWrite)
	case "del", "erase", "rd", "rmdir":
		for _, p := range nonOptions(args, "/") {
			c.filePath(display, p, accessDelete)
		}
	case "md", "mkdir", "ren", "rename":
		for _, p := range nonOptions(args, "/") {
			c.filePath(display, p, accessWrite)
		}
	case "call", "for", "if", "goto", "setlocal", "endlocal", "shift", "assoc", "ftype", "mklink":
		c.result.add(display, Unrecognized, "cmd 的 "+name+" 不逐条检查")
	default:
		c.classifyProgram(display, name, s.args())
	}
}

func (c *classifier) classifyBashSegment(s segment) {
	c.redirects(s)
	words := s.words
	for len(words) > 0 && !words[0].quoted && isAssignment(words[0].text) {
		words = words[1:]
	}
	if len(words) == 0 {
		return
	}
	s.words = words
	name := words[0].text
	args := words[1:]
	display := s.text
	paths := func() []string { return nonOptions(args, "-") }
	switch name {
	case "echo", "printf", "true", "false", "test", "[", ":", "pwd", "sleep", "exit":
	case "export":
		if len(args) == 0 {
			c.result.add(display, HostInfo, "读取环境变量")
		}
	case "cd", "pushd":
		rest := paths()
		c.cwd = ""
		if len(rest) == 1 {
			if p, ok := c.env.resolve(c.env.Dir, rest[0]); ok {
				c.cwd = p
			}
		}
	case "popd":
		c.cwd = ""
	case "cat", "head", "tail", "less", "more", "ls", "wc", "stat", "file", "diff", "cmp", "md5sum", "sha256sum":
		rest := paths()
		if len(rest) == 0 && name == "ls" {
			rest = []string{"."}
		}
		for _, p := range rest {
			c.filePath(display, p, accessRead)
		}
	case "rm", "rmdir", "unlink":
		for _, p := range paths() {
			c.filePath(display, p, accessDelete)
		}
	case "mkdir", "touch", "tee", "truncate":
		for _, p := range paths() {
			c.filePath(display, p, accessWrite)
		}
	case "cp", "mv":
		rest := paths()
		if len(rest) < 2 {
			c.result.add(display, Unrecognized, "没有写目标路径")
			return
		}
		access := accessRead
		if name == "mv" {
			access = accessDelete
		}
		for _, p := range rest[:len(rest)-1] {
			c.filePath(display, p, access)
		}
		c.filePath(display, rest[len(rest)-1], accessWrite)
	case "ln":
		c.result.add(display, OutsideFiles, "创建链接")
	case "eval", "exec", "source", ".", "command", "builtin", "trap", "alias", "function", "nohup", "time", "env":
		if name == "env" && len(args) == 0 {
			c.result.add(display, HostInfo, "读取环境变量")
			return
		}
		c.result.add(display, Unrecognized, name+" 不逐条检查")
	default:
		c.classifyProgram(display, name, s.args())
	}
}

func isAssignment(text string) bool {
	name, _, found := strings.Cut(text, "=")
	if !found || name == "" {
		return false
	}
	for i, ch := range name {
		if !(ch == '_' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || i > 0 && ch >= '0' && ch <= '9') {
			return false
		}
	}
	return true
}

// classifyNestedCmd follows cmd /c "<command>" when the command is
// written out.
func (c *classifier) classifyNestedCmd(display string, args []word) {
	for i, arg := range args {
		if !arg.known || len(arg.values) != 1 {
			c.result.add(display, Unrecognized, "嵌套的 cmd 命令是算出来的")
			return
		}
		switch toLower(arg.values[0]) {
		case "/c", "/k", "/s/c", "/d/c":
			var rest []string
			for _, r := range args[i+1:] {
				if !r.known || len(r.values) != 1 {
					c.result.add(display, Unrecognized, "嵌套的 cmd 命令是算出来的")
					return
				}
				rest = append(rest, r.values[0])
			}
			c.nested(display, strings.Join(rest, " "), shellCmd)
			return
		}
	}
	c.result.add(display, Unrecognized, "交互式 cmd 不逐条检查")
}

// classifyNestedBash follows bash -c '<command>' when the command is
// written out; bash <script> runs a script file, like python.
func (c *classifier) classifyNestedBash(display string, args []word) {
	for i, arg := range args {
		if !arg.known || len(arg.values) != 1 {
			c.result.add(display, Unrecognized, "嵌套的 Shell 命令是算出来的")
			return
		}
		value := arg.values[0]
		if value == "-c" {
			if i+1 >= len(args) || !args[i+1].known || len(args[i+1].values) != 1 {
				c.result.add(display, Unrecognized, "嵌套的 Shell 命令是算出来的")
				return
			}
			c.nested(display, args[i+1].values[0], shellBash)
			return
		}
		if !strings.HasPrefix(value, "-") {
			c.result.add(display, DevTools, "运行脚本文件")
			return
		}
	}
	c.result.add(display, Unrecognized, "交互式 Shell 不逐条检查")
}

func (c *classifier) nested(display, command string, shell shellKind) {
	if c.depth >= maxNesting {
		c.result.add(display, Unrecognized, "嵌套层数太多")
		return
	}
	inner := newClassifier(c.env, shell)
	inner.cwd, inner.depth = c.cwd, c.depth+1
	if shell == shellCmd {
		inner.classifyCmdText(command)
	} else {
		inner.classifyBashText(command)
	}
	for _, part := range inner.result.Parts {
		c.result.add(part.Text, part.Capability, part.Note)
	}
}
