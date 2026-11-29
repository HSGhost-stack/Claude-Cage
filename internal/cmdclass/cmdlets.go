package cmdclass

import (
	"strings"
)

// psAliases are PowerShell's built-in aliases for the cmdlets the rules
// know, as Windows PowerShell 5.1 and PowerShell 7 on Windows define them.
var psAliases = map[string]string{
	"%": "foreach-object", "foreach": "foreach-object", "?": "where-object", "where": "where-object",
	"select": "select-object", "sort": "sort-object", "group": "group-object", "measure": "measure-object",
	"compare": "compare-object", "diff": "compare-object", "ft": "format-table", "fl": "format-list", "fw": "format-wide",
	"fc": "format-custom", "echo": "write-output", "write": "write-output", "gc": "get-content", "cat": "get-content",
	"type": "get-content", "gci": "get-childitem", "ls": "get-childitem", "dir": "get-childitem", "gi": "get-item",
	"gp": "get-itemproperty", "gpv": "get-itempropertyvalue", "cd": "set-location", "sl": "set-location", "chdir": "set-location",
	"pushd": "push-location", "popd": "pop-location", "pwd": "get-location", "gl": "get-location",
	"rm": "remove-item", "ri": "remove-item", "del": "remove-item", "erase": "remove-item", "rd": "remove-item", "rmdir": "remove-item",
	"cp": "copy-item", "cpi": "copy-item", "copy": "copy-item", "mv": "move-item", "mi": "move-item", "move": "move-item",
	"ren": "rename-item", "rni": "rename-item", "ni": "new-item", "md": "new-item", "mkdir": "new-item",
	"ac": "add-content", "sc": "set-content", "clc": "clear-content", "tee": "tee-object",
	"iwr": "invoke-webrequest", "curl": "invoke-webrequest", "wget": "invoke-webrequest", "irm": "invoke-restmethod",
	"iex": "invoke-expression", "icm": "invoke-command", "ipmo": "import-module", "saps": "start-process", "start": "start-process",
	"sleep": "start-sleep", "cls": "clear-host", "clear": "clear-host", "gm": "get-member", "ps": "get-process", "gps": "get-process",
	"kill": "stop-process", "spps": "stop-process", "gsv": "get-service", "gcm": "get-command", "gal": "get-alias",
	"gv": "get-variable", "sv": "set-variable", "set": "set-variable", "nv": "new-variable", "ii": "invoke-item",
	"r": "invoke-history", "gwmi": "get-wmiobject", "gcim": "get-ciminstance", "sls": "select-string", "rvpa": "resolve-path",
	"epcsv": "export-csv", "ipcsv": "import-csv", "oh": "out-host", "ogv": "out-gridview", "gdr": "get-psdrive",
	"si": "set-item", "sp": "set-itemproperty", "rp": "remove-itemproperty", "nal": "new-alias", "sal": "set-alias",
	"gu": "get-unique", "sajb": "start-job", "man": "get-help", "help": "get-help", "nsn": "new-pssession",
	"etsn": "enter-pssession", "h": "get-history", "history": "get-history", "ghy": "get-history",
}

type ruleKind int

const (
	rulePure ruleKind = iota
	ruleRead
	ruleWrite
	ruleDelete
	ruleFixed
)

type psRule struct {
	kind ruleKind
	cap  Capability
	note string
	// params name the path; pos is its position when not named (-1: none).
	params []string
	pos    int
}

var pathParams = []string{"path", "literalpath", "lp", "pspath"}

func pure() psRule { return psRule{kind: rulePure} }

func reads(pos int, params ...string) psRule {
	if len(params) == 0 {
		params = pathParams
	}
	return psRule{kind: ruleRead, params: params, pos: pos}
}

func writes(pos int, params ...string) psRule {
	if len(params) == 0 {
		params = pathParams
	}
	return psRule{kind: ruleWrite, params: params, pos: pos}
}

func fixed(c Capability, note string) psRule { return psRule{kind: ruleFixed, cap: c, note: note} }

var psCmdlets = map[string]psRule{}

func init() {
	for _, name := range []string{"write-output", "write-host", "write-error", "write-warning", "write-verbose", "write-debug",
		"write-information", "write-progress", "out-string", "out-null", "out-default", "out-host", "foreach-object",
		"where-object", "select-object", "sort-object", "group-object", "measure-object", "compare-object", "format-table",
		"format-list", "format-wide", "format-custom", "convertto-json", "convertfrom-json", "convertto-csv", "convertfrom-csv",
		"convertto-html", "convertto-xml", "convertfrom-stringdata", "join-path", "split-path", "get-date", "start-sleep",
		"get-member", "get-location", "get-random", "get-unique", "clear-host", "new-timespan", "measure-command",
		"add-member", "set-strictmode", "new-guid", "test-json", "get-verb", "get-alias", "get-help", "pop-location",
		"get-variable", "out-gridview", "wait-process", "get-error"} {
		psCmdlets[name] = pure()
	}
	for name, pos := range map[string]int{"get-content": 0, "get-childitem": 0, "get-item": 0, "get-itempropertyvalue": 0,
		"test-path": 0, "resolve-path": 0, "convert-path": 0, "import-csv": 0, "import-clixml": 0,
		"import-powershelldatafile": 0, "get-filehash": 0, "get-acl": 0, "format-hex": 0} {
		psCmdlets[name] = reads(pos)
	}
	psCmdlets["get-itemproperty"] = reads(0)
	psCmdlets["select-string"] = reads(1)
	psCmdlets["select-xml"] = reads(-1)
	for _, name := range []string{"set-content", "add-content", "clear-content", "export-clixml", "rename-item", "set-item"} {
		psCmdlets[name] = writes(0)
	}
	psCmdlets["export-csv"] = writes(0)
	psCmdlets["out-file"] = writes(0, "filepath", "literalpath", "lp", "path")
	psCmdlets["tee-object"] = writes(0, "filepath", "literalpath", "lp", "path")
	psCmdlets["new-item"] = writes(0)
	psCmdlets["remove-item"] = psRule{kind: ruleDelete, params: pathParams, pos: 0}
	psCmdlets["new-temporaryfile"] = fixed(OutsideFiles, "在临时文件夹新建文件")
	psCmdlets["clear-recyclebin"] = fixed(DeleteFiles, "清空回收站")

	for _, name := range []string{"get-netipaddress", "get-netipconfiguration", "get-netadapter", "get-netadapterbinding",
		"get-netroute", "get-netneighbor", "get-netconnectionprofile", "get-nettcpconnection", "get-netudpendpoint",
		"get-dnsclient", "get-dnsclientserveraddress", "get-dnsclientcache", "get-netfirewallrule", "get-netfirewallprofile",
		"get-computerinfo", "get-ciminstance", "get-wmiobject", "get-hotfix", "get-process", "get-service", "get-package",
		"get-packageprovider", "get-appxpackage", "get-installedmodule", "get-module", "get-command", "get-winsystemlocale",
		"get-culture", "get-uiculture", "get-timezone", "get-winuserlanguagelist", "get-winhomelocation", "get-host",
		"get-psdrive", "get-volume", "get-disk", "get-physicaldisk", "get-partition", "get-pnpdevice", "get-localuser",
		"get-localgroup", "get-localgroupmember", "get-executionpolicy", "get-psprovider", "get-eventlog", "get-winevent",
		"get-counter", "get-printer", "get-mppreference", "get-mpcomputerstatus", "get-scheduledtask", "get-tpm",
		"get-bitlockervolume", "get-smbshare", "get-smbmapping", "test-connection", "test-netconnection", "resolve-dnsname",
		"get-netipinterface", "get-netadapterstatistics", "get-clipboard", "get-credential"} {
		psCmdlets[name] = fixed(HostInfo, "")
	}
	for _, name := range []string{"set-executionpolicy", "new-service", "set-service", "start-service", "stop-service",
		"restart-service", "suspend-service", "resume-service", "remove-service", "register-scheduledtask",
		"unregister-scheduledtask", "set-scheduledtask", "new-scheduledtask", "new-scheduledtaskaction",
		"new-scheduledtasktrigger", "start-scheduledtask", "new-netfirewallrule", "set-netfirewallrule",
		"set-netfirewallprofile", "remove-netfirewallrule", "enable-netfirewallrule", "disable-netfirewallrule",
		"install-package", "install-module", "install-script", "uninstall-package", "uninstall-module", "update-module",
		"add-appxpackage", "remove-appxpackage", "set-mppreference", "add-mppreference", "remove-mppreference",
		"enable-windowsoptionalfeature", "disable-windowsoptionalfeature", "install-windowsfeature", "restart-computer",
		"stop-computer", "rename-computer", "add-computer", "set-timezone", "set-culture", "set-winsystemlocale",
		"set-winuserlanguagelist", "set-date", "new-localuser", "set-localuser", "remove-localuser", "add-localgroupmember",
		"remove-localgroupmember", "set-netipaddress", "new-netipaddress", "set-dnsclientserveraddress", "set-netadapter",
		"disable-netadapter", "enable-netadapter", "set-acl", "set-itemproperty", "new-itemproperty", "remove-itemproperty",
		"copy-itemproperty", "invoke-wmimethod", "invoke-cimmethod", "set-wmiinstance", "set-ciminstance", "new-ciminstance",
		"register-wmievent", "clear-eventlog", "new-eventlog", "set-psrepository", "register-psrepository",
		"register-pssessionconfiguration", "enable-psremoting", "set-item-property", "set-clipboard"} {
		psCmdlets[name] = fixed(SystemChange, "")
	}
	for _, name := range []string{"send-mailmessage", "start-bitstransfer", "new-pssession", "enter-pssession",
		"new-webserviceproxy", "connect-wsman", "import-pssession", "export-pssession"} {
		psCmdlets[name] = fixed(Egress, "")
	}
	for name, note := range map[string]string{"invoke-expression": "Invoke-Expression 会运行算出来的代码", "add-type": "Add-Type 会编译并运行代码",
		"invoke-command": "Invoke-Command 不逐条检查", "start-job": "后台作业不逐条检查", "start-threadjob": "后台作业不逐条检查",
		"import-module": "加载模块会运行模块里的代码", "set-alias": "不支持改别名", "new-alias": "不支持改别名",
		"set-variable": "不支持用 Set-Variable 赋值", "new-variable": "不支持用 New-Variable 赋值", "invoke-item": "会用默认程序打开文件",
		"register-objectevent": "不支持事件回调", "register-engineevent": "不支持事件回调", "start-transcript": "不支持记录会话",
		"update-typedata": "不支持改类型数据", "invoke-history": "不支持重新运行历史命令", "enter-pshostprocess": "不支持附加到其他进程"} {
		psCmdlets[name] = fixed(Unrecognized, note)
	}
}

// valueParams are parameters that take a value, so the word after them is
// that value and not a positional argument.
var valueParams = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`path literalpath lp pspath filepath destination destinationpath encoding itemtype type value
		name filter include exclude depth first last skip skiplast tail totalcount head readcount delimiter erroraction ea
		warningaction wa outvariable ov errorvariable ev pipelinevariable pv outbuffer ob informationaction infa
		informationvariable iv warningvariable wv uri method body contenttype headers timeoutsec outfile infile proxy
		proxycredential credential useragent sessionvariable websession maximumredirection maximumretrycount argumentlist args
		verb workingdirectory windowstyle redirectstandardoutput redirectstandarderror redirectstandardinput typename
		comobject property inputobject pattern algorithm stream childpath additionalchildpath width culture expandproperty
		format id processname timeout seconds milliseconds context newname target codepage separator count index
		parent leaf qualifier extension object scriptblock process begin end membername as`) {
		valueParams[name] = true
	}
}

// psArgList is a cmdlet's arguments, by parameter and position.
type psArgList struct {
	named      map[string][]word
	positional []word
	// splatted means some arguments come from a hashtable or array.
	splatted bool
}

func (c *classifier) psArgs(elems []node, scope string) psArgList {
	args := psArgList{named: map[string][]word{}}
	for i := 0; i < len(elems); i++ {
		e := elems[i]
		if e.t() == "VariableExpressionAst" && e.b("Splatted") {
			args.splatted = true
			continue
		}
		if e.t() == "CommandParameterAst" {
			name := toLower(e.s("ParameterName"))
			if arg := e.n("Argument"); arg != nil {
				args.named[name] = append(args.named[name], c.eval(arg, scope))
				continue
			}
			if valueParams[name] && i+1 < len(elems) && elems[i+1].t() != "CommandParameterAst" {
				i++
				args.named[name] = append(args.named[name], c.eval(elems[i], scope))
				continue
			}
			args.named[name] = append(args.named[name], literal("True"))
			continue
		}
		args.positional = append(args.positional, c.eval(e, scope))
	}
	return args
}

// get finds the values of a parameter, written out or abbreviated.
func (a psArgList) get(names ...string) ([]word, bool) {
	var out []word
	found := false
	for key, values := range a.named {
		for _, name := range names {
			if key == name || len(key) >= 3 && strings.HasPrefix(name, key) {
				out = append(out, values...)
				found = true
				break
			}
		}
	}
	return out, found
}

// first is the parameter named, or else the positional argument at pos.
func (a psArgList) first(names []string, pos int) *word {
	if values, ok := a.get(names...); ok && len(values) > 0 {
		return &values[0]
	}
	if pos >= 0 && pos < len(a.positional) {
		return &a.positional[pos]
	}
	return nil
}

// paths are the words a rule's path parameter names.
func (a psArgList) paths(params []string, pos int) []word {
	if values, ok := a.get(params...); ok {
		return values
	}
	if pos >= 0 && pos < len(a.positional) {
		return []word{a.positional[pos]}
	}
	return nil
}

// classifyName classifies a call of name with the arguments in elems.
func (c *classifier) classifyName(display, name string, elems []node, scope string) {
	lower := toLower(name)
	if c.funcs[lower] != nil {
		return
	}
	program := strings.ContainsAny(name, `\/`) || strings.Contains(lower, ".")
	if program {
		if _, after, found := strings.Cut(lower, `\`); found && strings.HasPrefix(lower, "microsoft.powershell.") {
			lower, program = after, false
		}
	}
	if !program {
		if canonical, ok := psAliases[lower]; ok {
			lower = canonical
		}
		if rule, ok := psCmdlets[lower]; ok || specialCmdlets[lower] {
			c.applyRule(display, lower, rule, c.psArgs(elems, scope))
			return
		}
		if capability, ok := c.env.assigned(lower); ok {
			c.result.add(display, capability, "")
			return
		}
		if strings.Contains(lower, "-") {
			c.result.add(display, Unrecognized, "不认识的命令 "+name)
			return
		}
	}
	var args []word
	for _, e := range elems {
		if e.t() == "CommandParameterAst" {
			args = append(args, literal(e.x()))
			if arg := e.n("Argument"); arg != nil {
				args = append(args, c.eval(arg, scope))
			}
			continue
		}
		args = append(args, c.eval(e, scope))
	}
	c.classifyProgram(display, name, args)
}

var specialCmdlets = map[string]bool{"set-location": true, "push-location": true, "new-object": true, "start-process": true,
	"invoke-webrequest": true, "invoke-restmethod": true, "copy-item": true, "move-item": true, "expand-archive": true,
	"compress-archive": true}

func (c *classifier) applyRule(display, name string, rule psRule, args psArgList) {
	switch name {
	case "set-location", "push-location":
		w := args.first(pathParams, 0)
		c.cwd = ""
		if w != nil && w.known && len(w.values) == 1 {
			if p, ok := c.env.resolve(c.env.Dir, w.values[0]); ok && !c.env.isUNC(p) {
				c.cwd = p
			}
		}
		return
	case "new-object":
		c.classifyNewObject(display, args)
		return
	case "start-process":
		c.classifyStartProcess(display, args)
		return
	case "invoke-webrequest", "invoke-restmethod":
		if _, ok := args.get("proxy"); ok {
			c.result.add(display, Egress, "经代理访问")
			return
		}
		if uri := args.first([]string{"uri"}, 0); uri != nil {
			c.classifyURLs(display, []word{*uri}, false)
		} else {
			c.result.add(display, Egress, "无法确认访问的地址")
		}
		for _, w := range args.paths([]string{"outfile"}, -1) {
			c.filePart(display, w, accessWrite)
		}
		for _, w := range args.paths([]string{"infile"}, -1) {
			c.filePart(display, w, accessRead)
		}
		return
	case "copy-item", "move-item", "expand-archive", "compress-archive":
		access := accessRead
		if name == "move-item" {
			access = accessDelete
		}
		for _, w := range args.paths(pathParams, 0) {
			c.filePart(display, w, access)
		}
		dest := args.paths([]string{"destination", "destinationpath"}, 1)
		if len(dest) == 0 {
			if name == "compress-archive" {
				c.result.add(display, Unrecognized, "没有写目标路径")
				return
			}
			dest = []word{literal(".")}
		}
		for _, w := range dest {
			c.filePart(display, w, accessWrite)
		}
		return
	}
	if args.splatted && rule.kind != rulePure && rule.kind != ruleFixed {
		c.result.add(display, OutsideFiles, "参数来自展开的变量，无法确认路径")
		return
	}
	switch rule.kind {
	case rulePure:
	case ruleFixed:
		c.result.add(display, rule.cap, rule.note)
	case ruleRead, ruleWrite, ruleDelete:
		access := map[ruleKind]fileAccess{ruleRead: accessRead, ruleWrite: accessWrite, ruleDelete: accessDelete}[rule.kind]
		paths := args.paths(rule.params, rule.pos)
		if name == "new-item" {
			if kinds, ok := args.get("itemtype", "type"); ok {
				for _, k := range kinds {
					for _, v := range k.values {
						switch toLower(v) {
						case "symboliclink", "junction", "hardlink":
							c.result.add(display, OutsideFiles, "创建链接")
						}
					}
					if !k.known {
						c.result.add(display, OutsideFiles, "无法确认创建的类型")
					}
				}
			}
		}
		if len(paths) == 0 {
			if rule.kind == ruleRead && rule.pos >= 0 {
				paths = []word{literal(".")}
			} else if rule.kind != ruleRead {
				c.result.add(display, OutsideFiles, "没有写路径")
				return
			}
		}
		for _, w := range paths {
			c.filePart(display, w, access)
		}
	}
}

func (c *classifier) classifyStartProcess(display string, args psArgList) {
	if verbs, ok := args.get("verb"); ok {
		for _, v := range verbs {
			if !v.known {
				c.result.add(display, Unrecognized, "Verb 是算出来的")
				return
			}
			for _, value := range v.values {
				switch toLower(value) {
				case "runas", "runasuser":
					c.result.add(display, SystemChange, "以管理员身份运行")
					return
				default:
					c.result.add(display, Unrecognized, "不支持用 "+value+" 方式启动")
					return
				}
			}
		}
	}
	if _, ok := args.get("credential"); ok {
		c.result.add(display, SystemChange, "以其他账户运行")
		return
	}
	file := args.first([]string{"filepath"}, 0)
	if file == nil || !file.known {
		c.result.add(display, Unrecognized, "要启动的程序是算出来的")
		return
	}
	var list []word
	if values, ok := args.get("argumentlist", "args"); ok {
		list = values
	} else if len(args.positional) > 1 {
		list = args.positional[1:]
	}
	for _, program := range file.values {
		if looksLikeURL(program) {
			c.result.add(display, Egress, "交给浏览器打开网址")
			continue
		}
		base := programBase(program, c.env.Windows)
		if c.env.Windows && strings.Contains(base, ".") && !strings.HasSuffix(toLower(program), ".exe") {
			c.result.add(display, Unrecognized, "会用默认程序打开文件")
			continue
		}
		c.classifyProgram(display, program, list)
	}
}

func (c *classifier) classifyNewObject(display string, args psArgList) {
	if _, ok := args.get("comobject"); ok {
		c.result.add(display, Unrecognized, "COM 对象不逐条检查")
		return
	}
	typeName := args.first([]string{"typename"}, 0)
	if typeName == nil || !typeName.known {
		c.result.add(display, Unrecognized, "类型是算出来的")
		return
	}
	for _, name := range typeName.values {
		t := normalType(name)
		if t == "diagnostics.processstartinfo" {
			// What it starts is checked where it is started.
			continue
		}
		if capability, note, ok := newObjectRule(t); ok {
			if capability != "" {
				c.result.add(display, capability, note)
			}
			continue
		}
		c.result.add(display, Unrecognized, "不支持新建 "+name+" 对象")
	}
}
