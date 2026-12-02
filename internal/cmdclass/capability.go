// Package cmdclass sorts what Claude asks to do on this computer into
// capabilities: a command, split into the programs and cmdlets it really
// calls, or a plugin, by the permissions it declares. The rules for each
// capability (run, ask or refuse) live with the caller; this package only
// says which capability each part needs.
package cmdclass

import "slices"

// Capability names one kind of thing a request does on this computer.
type Capability string

const (
	ReadProject     Capability = "read_project"
	WriteProject    Capability = "write_project"
	VCSSync         Capability = "vcs_sync"
	LocalDevService Capability = "local_dev_service"
	DevTools        Capability = "dev_tools"

	ScreenInput   Capability = "screen_input"
	DeleteFiles   Capability = "delete_files"
	OutsideFiles  Capability = "outside_files"
	PluginNetwork Capability = "plugin_network"
	PluginCommand Capability = "plugin_commands"

	HostInfo     Capability = "host_info"
	SystemChange Capability = "system_change"
	// Egress is a request for network access ("申请联网"): asked by
	// default, for one run; the user may turn it on for good.
	Egress       Capability = "egress"
	Unrecognized Capability = "unrecognized"
)

// Mode is what happens to a request needing a capability.
type Mode string

const (
	// Allow runs without asking.
	Allow Mode = "allow"
	// Ask shows the approval dialog.
	Ask Mode = "ask"
	// Deny refuses without asking; nothing lifts it.
	Deny Mode = "deny"
)

// Info describes a capability.
type Info struct {
	ID Capability `json:"id"`
	// Label is the name shown to the user; Description what it covers.
	Label       string `json:"label"`
	Description string `json:"description"`
	// Default is the mode before the user changes anything.
	Default Mode `json:"default"`
	// RedLine capabilities are always refused; their mode cannot change.
	RedLine bool `json:"red_line"`
	// AllowOnTimeout marks an asked capability the user agreed may run
	// unanswered when the timeout setting says to allow.
	AllowOnTimeout bool `json:"allow_on_timeout"`
	// Assignable says a program the built-in lists do not know may be put
	// under this capability.
	Assignable bool `json:"assignable"`
	// NoAlways capabilities are asked about every time: the dialog offers
	// no "always allow" and the table cannot set them to allow.
	NoAlways bool `json:"no_always"`
	// Network marks the capabilities whose dialog is a request for network
	// access.
	Network bool `json:"network"`
}

// All lists every capability, in the order they are shown.
var All = []Info{
	{ID: ReadProject, Label: "读项目文件", Description: "读取已共享项目文件夹里的文件", Default: Allow, Assignable: true},
	{ID: WriteProject, Label: "改项目文件", Description: "在已共享项目文件夹里新建或修改文件", Default: Allow, Assignable: true},
	{ID: VCSSync, Label: "版本控制同步", Description: "svn、git 的查询、更新与提交", Default: Allow, Assignable: true},
	{ID: LocalDevService, Label: "本机开发服务", Description: "访问本机 127.0.0.1 上你在设置里添加的端口，以及转接本机 MCP 的插件所连接的服务", Default: Allow, Assignable: true},
	{ID: DevTools, Label: "开发工具和构建", Description: "python、node、dotnet、msbuild 等开发与构建程序", Default: Allow, Assignable: true},
	{ID: ScreenInput, Label: "屏幕与键鼠", Description: "插件查看屏幕或操作键盘鼠标", Default: Ask, AllowOnTimeout: true},
	{ID: DeleteFiles, Label: "删除文件", Description: "删除文件或文件夹", Default: Ask, AllowOnTimeout: true, Assignable: true},
	{ID: OutsideFiles, Label: "项目外文件", Description: "读写已共享项目文件夹以外的文件", Default: Ask, AllowOnTimeout: true, Assignable: true},
	{ID: PluginNetwork, Label: "插件联网", Description: "插件自己访问网络；默认每次询问，可以对某个插件始终允许，也可以在这里改为全部始终允许", Default: Ask, Network: true},
	{ID: PluginCommand, Label: "插件运行命令", Description: "第三方插件自己在这台电脑上运行命令", Default: Ask},
	{ID: HostInfo, Label: "宿主机网络与环境信息", Description: "网卡和 IP、代理设置、系统信息、主机名、时区语言、环境变量、已装软件、硬件信息", Default: Deny, RedLine: true},
	{ID: SystemChange, Label: "系统修改", Description: "装卸软件、注册表、服务、计划任务、防火墙、执行策略", Default: Deny, RedLine: true},
	{ID: Egress, Label: "申请联网", Description: "访问本机白名单端口和指定局域网主机以外的网络；默认每次询问、只对那一次运行生效，改为始终允许后申请联网的命令直接联网；联网从这台电脑直接发出，不改变模型的出口", Default: Ask, Network: true, Assignable: true},
	{ID: Unrecognized, Label: "无法识别的命令", Description: "无法确定会调用哪个程序，或不在任何能力里的命令", Default: Deny, RedLine: true},
}

// Lookup returns a capability's description.
func Lookup(id Capability) (Info, bool) {
	index := slices.IndexFunc(All, func(info Info) bool { return info.ID == id })
	if index < 0 {
		return Info{}, false
	}
	return All[index], true
}

// Label is the name shown for a capability.
func Label(id Capability) string {
	if info, ok := Lookup(id); ok {
		return info.Label
	}
	return string(id)
}

// PluginCapabilities maps the permissions a plugin declares to the
// capabilities its tools need. A plugin cannot say which paths it touches,
// so "files" counts as files outside the projects.
func PluginCapabilities(permissions []string) []Capability {
	var out []Capability
	add := func(c Capability) {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	for _, permission := range permissions {
		switch permission {
		case "files":
			add(OutsideFiles)
		case "commands":
			add(PluginCommand)
		case "screen", "input":
			add(ScreenInput)
		case "network":
			add(PluginNetwork)
		default:
			add(Unrecognized)
		}
	}
	return out
}
