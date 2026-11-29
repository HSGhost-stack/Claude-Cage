package cmdclass

import (
	"strings"
)

// typeAccelerators are PowerShell's short type names, as the rules spell
// the types.
var typeAccelerators = map[string]string{
	"regex": "text.regularexpressions.regex", "xml": "xml.xmldocument", "ipaddress": "net.ipaddress",
	"hashtable": "collections.hashtable", "ordered": "collections.specialized.ordereddictionary",
	"pscustomobject": "management.automation.pscustomobject", "psobject": "management.automation.psobject",
	"scriptblock": "management.automation.scriptblock", "powershell": "management.automation.powershell",
	"wmi": "management.managementobject", "wmiclass": "management.managementclass", "wmisearcher": "management.managementobjectsearcher",
	"adsi": "directoryservices.directoryentry", "adsisearcher": "directoryservices.directorysearcher",
	"cultureinfo": "globalization.cultureinfo", "mailaddress": "net.mail.mailaddress", "pscredential": "management.automation.pscredential",
	"securestring": "security.securestring", "int": "int32", "long": "int64", "float": "single", "bool": "boolean",
	"short": "int16", "uint": "uint32", "ulong": "uint64", "ushort": "uint16", "datetime": "datetime",
}

// normalType spells a type name the way the rules do: lower case, without
// "System.", generic arguments or array brackets.
func normalType(name string) string {
	t := toLower(strings.TrimSpace(name))
	t = strings.TrimPrefix(t, "[")
	t = strings.TrimSuffix(t, "]")
	if i := strings.IndexAny(t, "[`"); i >= 0 {
		t = t[:i]
	}
	t = strings.TrimPrefix(t, "system.")
	if long, ok := typeAccelerators[t]; ok {
		t = long
	}
	return t
}

// pureTypes are types whose members compute and nothing more.
var pureTypes = map[string]bool{
	"string": true, "char": true, "int32": true, "int64": true, "int16": true, "uint32": true, "uint64": true, "uint16": true,
	"byte": true, "sbyte": true, "double": true, "single": true, "decimal": true, "boolean": true, "math": true, "convert": true,
	"bitconverter": true, "datetime": true, "datetimeoffset": true, "timespan": true, "guid": true, "version": true, "uri": true,
	"array": true, "object": true, "text.encoding": true, "text.utf8encoding": true, "text.unicodeencoding": true,
	"text.asciiencoding": true, "text.stringbuilder": true, "text.regularexpressions.regex": true,
	"text.regularexpressions.regexoptions": true, "collections.generic.list": true, "collections.generic.hashset": true,
	"collections.generic.dictionary": true, "collections.generic.sortedset": true, "collections.generic.sorteddictionary": true,
	"collections.generic.queue": true, "collections.generic.stack": true, "collections.generic.keyvaluepair": true,
	"collections.arraylist": true, "collections.hashtable": true, "collections.specialized.ordereddictionary": true,
	"collections.queue": true, "collections.stack": true, "management.automation.pscustomobject": true,
	"management.automation.psobject": true, "diagnostics.stopwatch": true, "io.memorystream": true, "random": true,
	"stringcomparison": true, "stringsplitoptions": true, "globalization.numberstyles": true, "net.ipaddress": true,
	"xml.xmldocument": true, "linq.enumerable": true, "security.cryptography.sha256": true, "security.cryptography.md5": true,
	"security.cryptography.sha1": true, "security.cryptography.sha256managed": true, "web.httputility": true,
	"net.webutility": true, "io.searchoption": true, "io.filemode": true, "io.fileaccess": true, "io.fileshare": true,
	"io.fileattributes": true, "char[]": true, "tuple": true, "valuetuple": true, "dbnull": true, "void": true, "enum": true,
	"io.fileinfo": true, "io.directoryinfo": true, "text.normalizationform": true,
}

// newObjectRule says what creating an object of type t needs; an empty
// capability is nothing.
func newObjectRule(t string) (Capability, string, bool) {
	switch {
	case pureTypes[t]:
		return "", "", true
	case strings.HasPrefix(t, "net."):
		return Egress, "网络对象", true
	case strings.HasPrefix(t, "io.") && (strings.Contains(t, "stream") || strings.Contains(t, "reader") || strings.Contains(t, "writer")):
		return Unrecognized, "不支持直接打开文件流，请用 [IO.File] 的方法", true
	}
	return "", "", false
}

type staticRule struct {
	capability Capability
	note       string
	// read, write and remove are the positions of path arguments.
	read, write, remove []int
	// starts says the call starts a program: argument 0, arguments 1.
	starts bool
	// pure says nothing is needed.
	pure bool
}

// staticMember says what calling or reading member of type t needs.
func staticMember(t, member string) (staticRule, bool) {
	m := toLower(member)
	switch t {
	case "io.file":
		switch m {
		case "readalltext", "readallbytes", "readalllines", "readlines", "exists", "openread", "opentext", "getlastwritetime",
			"getlastwritetimeutc", "getcreationtime", "getattributes", "getlastaccesstime":
			return staticRule{read: []int{0}}, true
		case "writealltext", "writeallbytes", "writealllines", "appendalltext", "appendalllines", "create", "createtext",
			"appendtext", "openwrite", "open", "setlastwritetime", "setattributes", "setcreationtime":
			return staticRule{write: []int{0}}, true
		case "copy":
			return staticRule{read: []int{0}, write: []int{1}}, true
		case "move", "replace":
			return staticRule{remove: []int{0}, write: []int{1}}, true
		case "delete":
			return staticRule{remove: []int{0}}, true
		}
	case "io.directory":
		switch m {
		case "exists", "getfiles", "getdirectories", "enumeratefiles", "enumeratedirectories", "enumeratefilesystementries",
			"getfilesystementries", "getlastwritetime", "getcreationtime", "getparent":
			return staticRule{read: []int{0}}, true
		case "createdirectory":
			return staticRule{write: []int{0}}, true
		case "delete":
			return staticRule{remove: []int{0}}, true
		case "move":
			return staticRule{remove: []int{0}, write: []int{1}}, true
		case "getcurrentdirectory", "setcurrentdirectory":
			return staticRule{pure: true}, true
		}
	case "io.path":
		switch m {
		case "gettemppath", "gettempfilename":
			return staticRule{capability: OutsideFiles, note: "使用临时文件夹"}, true
		}
		return staticRule{pure: true}, true
	case "console":
		switch m {
		case "title", "readkey", "readline", "write", "writeline", "outputencoding", "inputencoding", "out", "error", "in",
			"setout", "seterror", "beep", "resetcolor", "foregroundcolor", "backgroundcolor", "openstandardoutput", "openstandardinput":
			return staticRule{pure: true}, true
		}
		return staticRule{capability: HostInfo, note: "读取控制台信息"}, true
	case "diagnostics.process":
		switch m {
		case "start":
			return staticRule{starts: true}, true
		case "getprocesses", "getprocessbyid", "getprocessesbyname", "getcurrentprocess":
			return staticRule{capability: HostInfo, note: "读取进程列表"}, true
		}
	case "environment":
		switch m {
		case "newline", "tickcount", "tickcount64", "exit", "currentdirectory", "getcommandlineargs", "processorcount":
			return staticRule{pure: true}, true
		case "setenvironmentvariable":
			return staticRule{capability: SystemChange, note: "改环境变量"}, true
		}
		return staticRule{capability: HostInfo, note: "读取本机信息"}, true
	case "net.dns", "net.networkinformation.networkinterface", "net.networkinformation.ipglobalproperties":
		return staticRule{capability: HostInfo, note: "读取本机网络信息"}, true
	case "security.principal.windowsidentity", "security.principal.windowsprincipal", "globalization.cultureinfo",
		"timezoneinfo", "runtime.interopservices.runtimeinformation", "operatingsystem":
		return staticRule{capability: HostInfo, note: "读取本机信息"}, true
	case "microsoft.win32.registry", "microsoft.win32.registrykey":
		return staticRule{capability: SystemChange, note: "访问注册表"}, true
	}
	if pureTypes[t] {
		return staticRule{pure: true}, true
	}
	switch {
	case strings.HasPrefix(t, "net."):
		return staticRule{capability: Egress, note: "网络类"}, true
	case strings.HasPrefix(t, "management.") || strings.HasPrefix(t, "reflection.") || t == "appdomain" || t == "activator" ||
		strings.HasPrefix(t, "runtime.interopservices"):
		return staticRule{capability: Unrecognized, note: "可以运行任意代码"}, true
	}
	return staticRule{}, false
}

// pureMethods are instance methods that compute, change a collection or
// read a stream a command already opened.
var pureMethods = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`add addrange append appendline appendformat clear contains containskey containsvalue
		compareto endswith equals foreach format getenumerator gethashcode gettype getvalueordefault indexof indexofany insert
		ismatch join lastindexof lastindexofany match matches normalize padleft padright peek pop push enqueue dequeue remove
		removeat removeall removerange replace reverse sort split startswith substring toarray tochararray toint32 tolower
		tolowerinvariant tostring toupper toupperinvariant trim trimend trimstart where getbytes getstring getcharcount
		getbytecount close dispose flush waitforexit start stop restart reset readtoend readline read readtoendasync
		adddays addhours addminutes addseconds addmilliseconds addmonths addyears totalseconds toshortdatestring
		tolongdatestring toshorttimestring tofiletime tofiletimeutc touniversaltime tolocaltime trygetvalue keys values
		getrange exists find findall findindex findlast trueforall containsall unionwith intersectwith exceptwith
		issubsetof issupersetof overlaps copyto clone getlength getupperbound getlowerbound selectnodes selectsinglenode
		getattribute getelementsbytagname loadxml importnode tryparse parse groups captures nextmatch result todictionary`) {
		pureMethods[name] = true
	}
}

func (c *classifier) classifyInvoke(n node, scope string) {
	member := n.n("Member").s("Value")
	if member == "" {
		c.result.add(n.x(), Unrecognized, "调用的方法名是算出来的")
		return
	}
	if n.b("Static") {
		c.classifyStatic(n, n.list("Arguments"), scope)
		return
	}
	m := toLower(member)
	switch {
	case m == "copyto":
		// Stream.CopyTo, as in reading a started program's output into a
		// file it opened; a FileInfo's CopyTo would copy a file.
		target := toLower(n.n("Expression").x())
		if strings.HasSuffix(target, ".basestream") || strings.HasSuffix(target, ".standardoutput") || strings.HasSuffix(target, ".standarderror") {
			return
		}
		if len(n.list("Arguments")) == 2 {
			return
		}
		c.result.add(n.x(), Unrecognized, "不支持 .CopyTo() 复制文件，请用 Copy-Item")
	case m == "loadxml" || pureMethods[m]:
	default:
		c.result.add(n.x(), Unrecognized, "不支持调用方法 ."+member+"()")
	}
}

// classifyStatic classifies [Type]::Member, called with args or read.
func (c *classifier) classifyStatic(n node, args []node, scope string) {
	typeNode := n.n("Expression")
	display := n.x()
	if typeNode.t() != "TypeExpressionAst" {
		c.result.add(display, Unrecognized, "类型是算出来的")
		return
	}
	member := n.n("Member").s("Value")
	t := normalType(typeNode.n("TypeName").s("FullName"))
	rule, ok := staticMember(t, member)
	if !ok {
		c.result.add(display, Unrecognized, "不支持 ["+typeNode.n("TypeName").s("FullName")+"]::"+member)
		return
	}
	switch {
	case rule.pure:
		return
	case rule.capability != "":
		c.result.add(display, rule.capability, rule.note)
		return
	case rule.starts:
		c.classifyProcessStart(display, args, scope)
		return
	}
	arg := func(i int) word {
		if i < len(args) {
			return c.eval(args[i], scope)
		}
		return dynamic("")
	}
	for _, i := range rule.read {
		c.filePart(display, arg(i), accessRead)
	}
	for _, i := range rule.write {
		c.filePart(display, arg(i), accessWrite)
	}
	for _, i := range rule.remove {
		c.filePart(display, arg(i), accessDelete)
	}
}

// classifyProcessStart classifies [Diagnostics.Process]::Start, given a
// program and arguments, or a ProcessStartInfo made in the command.
func (c *classifier) classifyProcessStart(display string, args []node, scope string) {
	if len(args) == 0 {
		c.result.add(display, Unrecognized, "无法确认启动的程序")
		return
	}
	first := args[0]
	var program word
	if first.t() == "VariableExpressionAst" {
		name, _ := first.varName()
		if info := c.startInfo[name]; info != nil && len(c.assigns[name]) == 1 {
			if info.changed != "" {
				c.result.add(display, Unrecognized, "启动信息的 "+info.changed+" 被改过")
				return
			}
			program = c.eval(info.program.value, info.program.scope)
		} else {
			program = c.eval(first, scope)
		}
	} else {
		program = c.eval(first, scope)
	}
	if !program.known {
		c.result.add(display, Unrecognized, "要启动的程序是算出来的")
		return
	}
	var rest []word
	for _, a := range args[1:] {
		rest = append(rest, c.eval(a, scope))
	}
	for _, p := range program.values {
		if looksLikeURL(p) {
			c.result.add(display, Egress, "交给浏览器打开网址")
			continue
		}
		c.classifyProgram(display, p, rest)
	}
}

// castTypes are the types a value may be converted to.
var castTypes = map[string]bool{"io.fileinfo": true, "io.directoryinfo": true, "ref": true}

func (c *classifier) classifyCast(n node) {
	t := normalType(n.n("Type").n("TypeName").s("FullName"))
	if pureTypes[t] || castTypes[t] {
		return
	}
	c.result.add(n.x(), Unrecognized, "不支持转换成 ["+n.n("Type").n("TypeName").s("FullName")+"]")
}
