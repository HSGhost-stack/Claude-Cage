package cmdclass

import (
	"encoding/json"
	"strings"
)

type shellKind int

const (
	shellPowerShell shellKind = iota
	shellCmd
	shellBash
)

// maxValues bounds how many values one word is followed through.
const maxValues = 32

// classifier holds what one command is found to do.
type classifier struct {
	env    Env
	shell  shellKind
	result Result
	// cwd is where relative paths start; empty once it cannot be known.
	cwd string
	// depth counts commands nested in commands (cmd /c, bash -c).
	depth int

	// PowerShell only.
	funcs map[string]*psFunc
	// assigns are the values each variable is given anywhere in the
	// command, by lower-case name.
	assigns map[string][]psAssign
	// dynamicVars are variables given values in ways not followed.
	dynamicVars map[string]bool
	// blockVars hold script blocks written in the command.
	blockVars map[string]bool
	// startInfo are variables holding a ProcessStartInfo, by name.
	startInfo map[string]*psStartInfo
	cache     map[string]word
	resolving map[string]bool
}

type psFunc struct {
	def    node
	params []string
	// calls are the arguments each call passes, by parameter.
	calls map[string][]psAssign
	// uncounted is true when some call passes arguments not followed.
	uncounted bool
}

type psAssign struct {
	value node
	scope string
	// dynamic marks a value that is not followed (+=, a pipeline).
	dynamic bool
}

type psStartInfo struct {
	program psAssign
	// changed marks a later change to what it starts or how.
	changed string
}

// ClassifyPowerShell finds what a PowerShell command does from its syntax
// tree, as Parser returns it.
func ClassifyPowerShell(ast json.RawMessage, env Env) Result {
	root, err := decodeAST(ast)
	if err != nil || root == nil {
		return Unknown("", "命令解析结果无法读取")
	}
	c := newClassifier(env, shellPowerShell)
	c.collect(root, "")
	c.bindCalls(root, "")
	c.walk(root, "")
	if len(c.result.Parts) == 0 {
		c.result.add(root.x(), ReadProject, "只做计算和输出")
	}
	return c.result
}

func newClassifier(env Env, shell shellKind) *classifier {
	return &classifier{env: env, shell: shell, cwd: env.Dir,
		funcs: map[string]*psFunc{}, assigns: map[string][]psAssign{}, dynamicVars: map[string]bool{},
		blockVars: map[string]bool{}, startInfo: map[string]*psStartInfo{}, cache: map[string]word{}, resolving: map[string]bool{}}
}

// The parameters that name a variable for the command to fill.
var outVariableParams = map[string]bool{"outvariable": true, "ov": true, "errorvariable": true, "ev": true, "pipelinevariable": true, "pv": true,
	"informationvariable": true, "iv": true, "warningvariable": true, "wv": true, "sessionvariable": true}

// collect records functions and what each variable is given.
func (c *classifier) collect(n node, scope string) {
	switch n.t() {
	case "FunctionDefinitionAst":
		name := toLower(n.s("Name"))
		f := &psFunc{def: n, calls: map[string][]psAssign{}}
		params := n.list("Parameters")
		if len(params) == 0 {
			params = n.n("Body").n("ParamBlock").list("Parameters")
		}
		for _, p := range params {
			pname, _ := p.n("Name").varName()
			f.params = append(f.params, pname)
			if def := p.n("DefaultValue"); def != nil {
				f.calls[pname] = append(f.calls[pname], psAssign{value: def, scope: name})
			}
		}
		if _, taken := c.funcs[name]; taken {
			// Two definitions: calls may reach either; both are walked.
			f.uncounted = true
		}
		c.funcs[name] = f
		c.collect(n.n("Body"), name)
		return
	case "AssignmentStatementAst":
		c.collectAssign(n, scope)
	case "ForEachStatementAst":
		name, _ := n.n("Variable").varName()
		c.assigns[name] = append(c.assigns[name], psAssign{value: n.n("Condition"), scope: scope})
	case "ConvertExpressionAst":
		if strings.EqualFold(n.n("Type").n("TypeName").s("FullName"), "ref") && n.n("Child").t() == "VariableExpressionAst" {
			name, _ := n.n("Child").varName()
			c.dynamicVars[name] = true
		}
	case "CommandAst":
		elems := n.list("CommandElements")
		for i, e := range elems {
			if e.t() != "CommandParameterAst" || !outVariableParams[toLower(e.s("ParameterName"))] {
				continue
			}
			target := e.n("Argument")
			if target == nil && i+1 < len(elems) {
				target = elems[i+1]
			}
			if target != nil {
				c.dynamicVars[toLower(strings.TrimPrefix(target.s("Value"), "+"))] = true
			}
		}
	}
	children, _ := n.children()
	for _, child := range children {
		c.collect(child, scope)
	}
}

func (c *classifier) collectAssign(n node, scope string) {
	left := n.n("Left")
	for left.t() == "ConvertExpressionAst" || left.t() == "AttributedExpressionAst" {
		left = left.n("Child")
	}
	right := n.n("Right")
	value := right
	if right.t() == "CommandExpressionAst" {
		value = right.n("Expression")
	} else if right.t() == "PipelineAst" {
		elems := right.list("PipelineElements")
		if len(elems) == 1 && elems[0].t() == "CommandExpressionAst" {
			value = elems[0].n("Expression")
		}
	}
	switch left.t() {
	case "VariableExpressionAst":
		name, drive := left.varName()
		if drive != "" {
			return
		}
		dynamic := n.s("Operator") != "Equals"
		if value.t() == "ScriptBlockExpressionAst" {
			c.blockVars[name] = true
		}
		if program, ok := startInfoProgram(right); ok {
			c.startInfo[name] = &psStartInfo{program: psAssign{value: program, scope: scope}}
		}
		c.assigns[name] = append(c.assigns[name], psAssign{value: value, scope: scope, dynamic: dynamic})
	case "MemberExpressionAst":
		target := left.n("Expression")
		if target.t() != "VariableExpressionAst" {
			return
		}
		name, _ := target.varName()
		member := toLower(left.n("Member").s("Value"))
		info := c.startInfo[name]
		if info == nil {
			return
		}
		switch member {
		case "filename", "verb", "username", "password", "domain", "loaduserprofile", "passwordincleartext":
			info.changed = member
		case "useshellexecute":
			if !strings.EqualFold(value.x(), "$false") {
				info.changed = member
			}
		}
	}
}

// startInfoProgram finds the program in New-Object Diagnostics.
// ProcessStartInfo <program>[, <arguments>].
func startInfoProgram(right node) (node, bool) {
	if right.t() != "PipelineAst" {
		return nil, false
	}
	elems := right.list("PipelineElements")
	if len(elems) != 1 || elems[0].t() != "CommandAst" {
		return nil, false
	}
	parts := elems[0].list("CommandElements")
	if len(parts) < 3 || !strings.EqualFold(parts[0].s("Value"), "New-Object") || !isStartInfoType(parts[1].s("Value")) {
		return nil, false
	}
	arg := parts[2]
	if arg.t() == "ArrayLiteralAst" {
		if elements := arg.list("Elements"); len(elements) > 0 {
			return elements[0], true
		}
	}
	return arg, true
}

func isStartInfoType(name string) bool {
	return normalType(name) == "diagnostics.processstartinfo"
}

// bindCalls records the arguments each call of a function in the command
// passes.
func (c *classifier) bindCalls(n node, scope string) {
	if n.t() == "FunctionDefinitionAst" {
		c.bindCalls(n.n("Body"), toLower(n.s("Name")))
		return
	}
	if n.t() == "CommandAst" {
		elems := n.list("CommandElements")
		if len(elems) > 0 && elems[0].t() == "StringConstantExpressionAst" {
			if f := c.funcs[toLower(elems[0].s("Value"))]; f != nil {
				c.bindCall(f, elems[1:], scope)
			}
		}
	}
	children, _ := n.children()
	for _, child := range children {
		c.bindCalls(child, scope)
	}
}

func (c *classifier) bindCall(f *psFunc, args []node, scope string) {
	position := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg.t() == "VariableExpressionAst" && arg.b("Splatted") {
			f.uncounted = true
			continue
		}
		if arg.t() == "CommandParameterAst" {
			pname := toLower(arg.s("ParameterName"))
			value := arg.n("Argument")
			if value == nil && i+1 < len(args) && args[i+1].t() != "CommandParameterAst" {
				i++
				value = args[i]
			}
			matched := ""
			for _, p := range f.params {
				if p == pname || len(pname) >= 2 && strings.HasPrefix(p, pname) {
					matched = p
				}
			}
			if matched == "" || value == nil {
				f.uncounted = true
				continue
			}
			f.calls[matched] = append(f.calls[matched], psAssign{value: value, scope: scope})
			continue
		}
		if position >= len(f.params) {
			continue
		}
		f.calls[f.params[position]] = append(f.calls[f.params[position]], psAssign{value: arg, scope: scope})
		position++
	}
}

// autoVars are automatic variables a command may read: their values say
// nothing about this computer.
var autoVars = map[string]bool{"_": true, "psitem": true, "args": true, "input": true, "matches": true, "lastexitcode": true,
	"?": true, "true": true, "false": true, "null": true, "this": true, "error": true, "foreach": true, "switch": true,
	"pwd": true, "psscriptroot": true, "pscommandpath": true, "myinvocation": true, "pscmdlet": true, "psboundparameters": true,
	"erroractionpreference": true, "progresspreference": true, "warningpreference": true, "verbosepreference": true,
	"informationpreference": true, "outputencoding": true, "confirmpreference": true, "debugpreference": true,
	"psdefaultparametervalues": true, "nestedpromptlevel": true, "ofs": true, "event": true, "sender": true, "eventargs": true}

// hostVars are automatic variables that describe this computer.
var hostVars = map[string]bool{"host": true, "psversiontable": true, "home": true, "profile": true, "pshome": true,
	"psculture": true, "psuiculture": true, "pid": true, "shellid": true, "psedition": true, "iswindows": true, "islinux": true, "ismacos": true}

// systemPaths are environment variables naming Windows's own folders; a
// command may use them to find a program, and they stand for their usual
// values here.
var systemPaths = map[string]string{"systemroot": `C:\Windows`, "windir": `C:\Windows`, "programfiles": `C:\Program Files`,
	"programfiles(x86)": `C:\Program Files (x86)`, "programw6432": `C:\Program Files`, "programdata": `C:\ProgramData`,
	"commonprogramfiles": `C:\Program Files\Common Files`, "commonprogramfiles(x86)": `C:\Program Files (x86)\Common Files`}

// varWord is what variable name may hold where scope reads it.
func (c *classifier) varWord(v node, scope string) word {
	name, drive := v.varName()
	text := v.x()
	switch drive {
	case "env":
		if value, ok := systemPaths[name]; ok {
			return word{text: text, values: []string{value}, known: true}
		}
		return dynamic(text)
	case "":
	default:
		return dynamic(text)
	}
	switch name {
	case "true":
		return literal("True")
	case "false":
		return literal("False")
	case "null":
		return literal("")
	}
	key := scope + "\x00" + name
	if w, ok := c.cache[key]; ok {
		return w
	}
	if c.resolving[key] {
		return dynamic(text)
	}
	c.resolving[key] = true
	defer delete(c.resolving, key)
	var sources []psAssign
	if f := c.funcs[scope]; f != nil && containsString(f.params, name) {
		if f.uncounted {
			return c.remember(key, dynamic(text))
		}
		sources = append(sources, f.calls[name]...)
		for _, a := range c.assigns[name] {
			if a.scope == scope {
				sources = append(sources, a)
			}
		}
	} else {
		sources = c.assigns[name]
	}
	if c.dynamicVars[name] || len(sources) == 0 {
		return c.remember(key, dynamic(text))
	}
	out := word{text: text, known: true}
	for _, source := range sources {
		if source.dynamic {
			return c.remember(key, dynamic(text))
		}
		w := c.eval(source.value, source.scope)
		if !w.known {
			return c.remember(key, word{text: text, prefix: sharedPrefix(out, w)})
		}
		out.values = appendValues(out.values, w.values...)
		if len(out.values) > maxValues {
			return c.remember(key, dynamic(text))
		}
	}
	return c.remember(key, out)
}

func (c *classifier) remember(key string, w word) word {
	c.cache[key] = w
	return w
}

func sharedPrefix(known, w word) string {
	if len(known.values) == 0 {
		return w.prefix
	}
	return ""
}

// eval is what an expression may come to.
func (c *classifier) eval(n node, scope string) word {
	text := n.x()
	switch n.t() {
	case "StringConstantExpressionAst":
		return literal(n.s("Value"))
	case "ConstantExpressionAst":
		return word{text: text, values: []string{n.s("Value")}, known: true}
	case "ExpandableStringExpressionAst":
		return c.expand(n, scope)
	case "VariableExpressionAst":
		return c.varWord(n, scope)
	case "ParenExpressionAst":
		return c.eval(n.n("Pipeline"), scope)
	case "CommandExpressionAst":
		return c.eval(n.n("Expression"), scope)
	case "PipelineAst":
		elems := n.list("PipelineElements")
		if len(elems) == 1 {
			if elems[0].t() == "CommandExpressionAst" {
				return c.eval(elems[0].n("Expression"), scope)
			}
			if elems[0].t() == "CommandAst" {
				return c.evalCommand(elems[0], scope)
			}
		}
	case "ArrayLiteralAst":
		return c.evalAll(text, n.list("Elements"), scope)
	case "ArrayExpressionAst":
		statements := n.n("SubExpression").list("Statements")
		if len(statements) == 1 {
			w := c.eval(statements[0], scope)
			w.text = text
			return w
		}
		if len(statements) == 0 {
			return word{text: text, known: true}
		}
	case "ConvertExpressionAst":
		switch toLower(n.n("Type").n("TypeName").s("FullName")) {
		case "string", "int", "string[]", "array", "object[]", "system.string":
			w := c.eval(n.n("Child"), scope)
			w.text = text
			return w
		}
	case "BinaryExpressionAst":
		if n.s("Operator") == "Plus" {
			left, right := c.eval(n.n("Left"), scope), c.eval(n.n("Right"), scope)
			if left.known && right.known && len(left.values) == 1 && len(right.values) == 1 {
				return word{text: text, values: []string{left.values[0] + right.values[0]}, known: true}
			}
			if left.known && len(left.values) == 1 {
				return word{text: text, prefix: left.values[0]}
			}
		}
	}
	return dynamic(text)
}

func (c *classifier) evalAll(text string, elements []node, scope string) word {
	out := word{text: text, known: true}
	for _, e := range elements {
		w := c.eval(e, scope)
		if !w.known {
			return dynamic(text)
		}
		out.values = appendValues(out.values, w.values...)
		if len(out.values) > maxValues {
			return dynamic(text)
		}
	}
	return out
}

// evalCommand follows the commands whose output is a path built from their
// arguments.
func (c *classifier) evalCommand(cmd node, scope string) word {
	elems := cmd.list("CommandElements")
	if len(elems) == 0 || elems[0].t() != "StringConstantExpressionAst" || !strings.EqualFold(elems[0].s("Value"), "Join-Path") {
		return dynamic(cmd.x())
	}
	args := c.psArgs(elems[1:], scope)
	base, child := args.first([]string{"path"}, 0), args.first([]string{"childpath"}, 1)
	if base == nil || child == nil {
		return dynamic(cmd.x())
	}
	sep := `\`
	if !c.env.Windows {
		sep = "/"
	}
	if base.known && child.known {
		out := word{text: cmd.x(), known: true}
		for _, b := range base.values {
			for _, ch := range child.values {
				out.values = appendValues(out.values, strings.TrimRight(b, `\/`)+sep+strings.TrimLeft(ch, `\/`))
			}
		}
		if len(out.values) <= maxValues {
			return out
		}
	}
	if base.known && len(base.values) == 1 {
		return word{text: cmd.x(), prefix: strings.TrimRight(base.values[0], `\/`) + sep}
	}
	return dynamic(cmd.x())
}

// expand follows a double-quoted string through the values of what it
// names.
func (c *classifier) expand(n node, scope string) word {
	value := n.s("Value")
	results := []string{""}
	prefix, known := "", true
	rest := value
	for _, nested := range n.list("NestedExpressions") {
		at := strings.Index(rest, nested.x())
		if at < 0 {
			return dynamic(n.x())
		}
		literalPart := rest[:at]
		rest = rest[at+len(nested.x()):]
		for i := range results {
			results[i] += literalPart
		}
		if !known {
			continue
		}
		w := c.eval(nested, scope)
		if !w.known || len(w.values)*len(results) > maxValues {
			known = false
			prefix = results[0]
			if len(results) > 1 {
				prefix = ""
			}
			if w.prefix != "" && len(results) == 1 {
				prefix += w.prefix
			}
			continue
		}
		var next []string
		for _, r := range results {
			for _, v := range w.values {
				next = append(next, r+v)
			}
		}
		results = next
	}
	if !known {
		return word{text: value, prefix: prefix}
	}
	for i := range results {
		results[i] += rest
	}
	return word{text: n.x(), values: results, known: true}
}

func appendValues(values []string, more ...string) []string {
	for _, v := range more {
		if !containsString(values, v) {
			values = append(values, v)
		}
	}
	return values
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// The syntax a command may use. Anything else is not classified.
var plainNodes = map[string]bool{"ScriptBlockAst": true, "NamedBlockAst": true, "StatementBlockAst": true, "PipelineAst": true,
	"PipelineChainAst": true, "CommandExpressionAst": true, "CommandParameterAst": true, "StringConstantExpressionAst": true,
	"ExpandableStringExpressionAst": true, "ConstantExpressionAst": true, "ArrayLiteralAst": true, "ArrayExpressionAst": true,
	"SubExpressionAst": true, "ParenExpressionAst": true, "BinaryExpressionAst": true, "UnaryExpressionAst": true,
	"IndexExpressionAst": true, "HashtableAst": true, "ScriptBlockExpressionAst": true, "IfStatementAst": true,
	"ForEachStatementAst": true, "ForStatementAst": true, "WhileStatementAst": true, "DoWhileStatementAst": true,
	"DoUntilStatementAst": true, "SwitchStatementAst": true, "TryStatementAst": true, "CatchClauseAst": true,
	"TrapStatementAst": true, "ParamBlockAst": true, "ParameterAst": true, "AttributeAst": true,
	"TypeConstraintAst": true, "NamedAttributeArgumentAst": true, "AttributedExpressionAst": true, "ReturnStatementAst": true,
	"BreakStatementAst": true, "ContinueStatementAst": true, "ThrowStatementAst": true, "ExitStatementAst": true,
	"MergingRedirectionAst": true, "TernaryExpressionAst": true, "TypeExpressionAst": true, "MemberExpressionAst": true}

// walk classifies every element of the tree, statements in order.
func (c *classifier) walk(n node, scope string) {
	if n == nil {
		return
	}
	switch t := n.t(); t {
	case "FunctionDefinitionAst":
		if n.b("IsWorkflow") {
			c.result.add(n.x(), Unrecognized, "不支持工作流")
			return
		}
		saved := c.cwd
		c.walk(n.n("Body"), toLower(n.s("Name")))
		c.cwd = saved
		return
	case "CommandAst":
		c.classifyCommand(n, scope)
	case "InvokeMemberExpressionAst":
		c.classifyInvoke(n, scope)
	case "MemberExpressionAst":
		if n.b("Static") {
			c.classifyStatic(n, nil, scope)
		}
	case "ConvertExpressionAst":
		c.classifyCast(n)
	case "VariableExpressionAst":
		c.classifyVariable(n)
	case "FileRedirectionAst":
		location := n.n("Location")
		if location.t() == "VariableExpressionAst" {
			if name, drive := location.varName(); name == "null" && drive == "" {
				return
			}
		}
		c.filePart(n.x(), c.eval(location, scope), accessWrite)
	case "AssignmentStatementAst":
		left := n.n("Left")
		for left.t() == "ConvertExpressionAst" || left.t() == "AttributedExpressionAst" {
			if left.t() == "ConvertExpressionAst" {
				c.classifyCast(left)
			}
			left = left.n("Child")
		}
		if left.t() != "VariableExpressionAst" {
			c.walk(left, scope)
		} else if _, drive := left.varName(); drive != "" && drive != "env" {
			c.result.add(left.x(), Unrecognized, "不支持给 "+drive+": 赋值")
		}
		c.walk(n.n("Right"), scope)
		return
	default:
		if !plainNodes[t] {
			c.result.add(n.x(), Unrecognized, "不支持的写法（"+strings.TrimSuffix(t, "Ast")+"）")
			return
		}
	}
	children, complete := n.children()
	if !complete {
		c.result.add(n.x(), Unrecognized, "命令解析结果不完整")
		return
	}
	for _, child := range children {
		c.walk(child, scope)
	}
}

func (c *classifier) classifyVariable(v node) {
	name, drive := v.varName()
	switch drive {
	case "":
	case "env":
		if _, ok := systemPaths[name]; !ok {
			c.result.add(v.x(), HostInfo, "读取环境变量")
		}
		return
	default:
		c.result.add(v.x(), Unrecognized, "不支持读取 "+drive+": 驱动器")
		return
	}
	switch {
	case name == "executioncontext":
		c.result.add(v.x(), Unrecognized, "$ExecutionContext 可以运行任意代码")
	case hostVars[name]:
		c.result.add(v.x(), HostInfo, "读取本机信息")
	}
}

// classifyCommand classifies one command in a pipeline.
func (c *classifier) classifyCommand(cmd node, scope string) {
	elems := cmd.list("CommandElements")
	if len(elems) == 0 {
		return
	}
	display := cmd.x()
	head := elems[0]
	dot := cmd.s("InvocationOperator") == "Dot"
	var names []string
	switch head.t() {
	case "StringConstantExpressionAst":
		names = []string{head.s("Value")}
	case "ScriptBlockExpressionAst":
		return
	default:
		if head.t() == "VariableExpressionAst" {
			if name, drive := head.varName(); drive == "" && c.blockVars[name] && len(c.assigns[name]) == 1 {
				return
			}
		}
		w := c.eval(head, scope)
		if !w.known {
			c.result.add(display, Unrecognized, "要运行的程序是算出来的，只认同一条命令里赋成固定字符串的变量")
			return
		}
		names = w.values
	}
	for _, name := range names {
		if dot && c.funcs[toLower(name)] == nil {
			c.result.add(display, Unrecognized, "不支持用点号引入脚本文件")
			continue
		}
		c.classifyName(display, name, elems[1:], scope)
	}
}
