package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func part(text string, c cmdclass.Capability) cmdclass.Part {
	return cmdclass.Part{Text: text, Capability: c}
}

func TestCapabilityDecision(t *testing.T) {
	var table hostCapabilityFile
	allow := capabilityDecision([]cmdclass.Part{part("svn status", cmdclass.VCSSync), part("python x.py", cmdclass.DevTools)}, table)
	if allow.verdict != verdictAllow {
		t.Fatalf("always-allowed parts: %+v", allow)
	}
	ask := capabilityDecision([]cmdclass.Part{part("svn status", cmdclass.VCSSync), part("Remove-Item x", cmdclass.DeleteFiles)}, table)
	if ask.verdict != verdictAsk || !ask.allowOnTimeout || len(ask.asked) != 1 || ask.asked[0] != cmdclass.DeleteFiles {
		t.Fatalf("delete: %+v", ask)
	}
	network := capabilityDecision([]cmdclass.Part{part("p/t", cmdclass.ScreenInput), part("p/t", cmdclass.PluginNetwork)}, table)
	if network.verdict != verdictAsk || network.allowOnTimeout {
		t.Fatalf("plugin network may never run unanswered: %+v", network)
	}
	egress := capabilityDecision([]cmdclass.Part{part("curl https://example.com", cmdclass.Egress), part("Remove-Item x", cmdclass.DeleteFiles)}, table)
	if egress.verdict != verdictAsk || egress.allowOnTimeout || !egress.network || egress.noAlways || !egress.runNetwork {
		t.Fatalf("network request: %+v", egress)
	}
	// Network requests set to always allow run at once, with network access;
	// another part still asked about is not a request for network access.
	always := hostCapabilityFile{Modes: map[cmdclass.Capability]cmdclass.Mode{cmdclass.Egress: cmdclass.Allow}}
	if d := capabilityDecision([]cmdclass.Part{part("git clone https://x/y", cmdclass.VCSSync), part("git clone https://x/y", cmdclass.Egress)}, always); d.verdict != verdictAllow || !d.runNetwork {
		t.Fatalf("always-allowed network request: %+v", d)
	}
	if d := capabilityDecision([]cmdclass.Part{part("curl https://x", cmdclass.Egress), part("Remove-Item x", cmdclass.DeleteFiles)}, always); d.verdict != verdictAsk || d.network || !d.runNetwork {
		t.Fatalf("network allowed, delete asked: %+v", d)
	}
	if d := capabilityDecision([]cmdclass.Part{part("svn status", cmdclass.VCSSync)}, always); d.runNetwork {
		t.Fatalf("a command needing no network got it: %+v", d)
	}
	withInfo := capabilityDecision([]cmdclass.Part{part("curl https://example.com", cmdclass.Egress), part("ipconfig", cmdclass.HostInfo)}, table)
	if withInfo.verdict != verdictDeny {
		t.Fatalf("a network command reading host details is refused: %+v", withInfo)
	}
	deny := capabilityDecision([]cmdclass.Part{part("svn status", cmdclass.VCSSync), part("Get-NetIPAddress", cmdclass.HostInfo), part("Remove-Item x", cmdclass.DeleteFiles)}, table)
	if deny.verdict != verdictDeny || !strings.Contains(deny.reason, "第 2 部分「Get-NetIPAddress」属于「宿主机网络与环境信息」") {
		t.Fatalf("red line: %+v", deny)
	}
	if none := capabilityDecision(nil, table); none.verdict != verdictAsk || none.allowOnTimeout {
		t.Fatalf("a plugin declaring nothing is asked about: %+v", none)
	}
	table.Modes = map[cmdclass.Capability]cmdclass.Mode{cmdclass.DevTools: cmdclass.Ask}
	if d := capabilityDecision([]cmdclass.Part{part("python x.py", cmdclass.DevTools)}, table); d.verdict != verdictAsk || d.allowOnTimeout {
		t.Fatalf("dev tools set to ask: %+v", d)
	}
}

func TestCapabilityTableChanges(t *testing.T) {
	store := &hostCapabilities{path: filepath.Join(t.TempDir(), "host-capabilities.json")}
	mode := func(m cmdclass.Mode) *cmdclass.Mode { return &m }
	capability := func(c cmdclass.Capability) *cmdclass.Capability { return &c }
	if err := store.apply(hostCapabilityChange{Capability: cmdclass.HostInfo, Mode: mode(cmdclass.Allow)}); err == nil {
		t.Fatal("a red line was changed")
	}
	// Network requests may be set to always allow and back to asking.
	for _, c := range []cmdclass.Capability{cmdclass.Egress, cmdclass.PluginNetwork} {
		if err := store.apply(hostCapabilityChange{Capability: c, Mode: mode(cmdclass.Allow)}); err != nil || store.read().mode(c) != cmdclass.Allow {
			t.Fatalf("%s set to always allow: %v", c, err)
		}
		if err := store.apply(hostCapabilityChange{Capability: c, Mode: mode(cmdclass.Ask)}); err != nil || store.read().mode(c) != cmdclass.Ask {
			t.Fatalf("%s back to asking: %v", c, err)
		}
	}
	if err := store.apply(hostCapabilityChange{Capability: cmdclass.DeleteFiles, Mode: mode(cmdclass.Allow)}); err != nil {
		t.Fatal(err)
	}
	if store.read().mode(cmdclass.DeleteFiles) != cmdclass.Allow {
		t.Fatal("delete files not allowed")
	}
	if err := store.apply(hostCapabilityChange{Capability: cmdclass.DeleteFiles, Mode: mode("")}); err != nil || store.read().mode(cmdclass.DeleteFiles) != cmdclass.Ask {
		t.Fatalf("back to the default: %v", err)
	}
	if err := store.apply(hostCapabilityChange{Program: "curl.exe", AssignTo: capability(cmdclass.DevTools)}); err == nil {
		t.Fatal("a built-in program was reassigned")
	}
	if err := store.apply(hostCapabilityChange{Program: "Get-NetIPAddress", AssignTo: capability(cmdclass.DevTools)}); err == nil {
		t.Fatal("a built-in cmdlet was reassigned")
	}
	if err := store.apply(hostCapabilityChange{Program: "frob.exe", AssignTo: capability(cmdclass.HostInfo)}); err == nil {
		t.Fatal("a program was put under a red line")
	}
	if err := store.apply(hostCapabilityChange{Program: `E:\Tools\Frob.exe`, AssignTo: capability(cmdclass.DevTools)}); err != nil {
		t.Fatal(err)
	}
	if got := store.read().Assigned[`e:\tools\frob.exe`]; got != cmdclass.DevTools {
		t.Fatalf("assigned %q", got)
	}
	ports := []int{18080, 18080, 5173}
	if err := store.apply(hostCapabilityChange{Ports: &ports}); err != nil {
		t.Fatal(err)
	}
	if got := store.read().Ports; len(got) != 2 || got[0] != 5173 || got[1] != 18080 {
		t.Fatalf("ports %v", got)
	}
	bad := []int{70000}
	if err := store.apply(hostCapabilityChange{Ports: &bad}); err == nil {
		t.Fatal("port 70000 accepted")
	}
	for _, host := range []string{"8.8.8.8", "svn.example.com", "10.20.30.40:99999"} {
		hosts := []string{host}
		if err := store.apply(hostCapabilityChange{LANHosts: &hosts}); err == nil {
			t.Fatalf("%s accepted as a LAN host", host)
		}
	}
	hosts := []string{"10.20.30.40", "10.0.0.5:3690", "[fd00::1]:80"}
	if err := store.apply(hostCapabilityChange{LANHosts: &hosts}); err != nil {
		t.Fatal(err)
	}
	if got := store.read().LANHosts; len(got) != 3 {
		t.Fatalf("hosts %v", got)
	}
}

// A file edited by hand cannot lift a red line or add a bad entry.
func TestCapabilityFileCannotLiftRedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-capabilities.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"modes":{"egress":"deny","host_info":"allow","dev_tools":"bogus"},"assigned":{"x":"system_change"},"lan_hosts":["8.8.8.8"],"ports":[0,18080]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	table := (&hostCapabilities{path: path}).read()
	// Only allow and ask are modes the table offers.
	if table.mode(cmdclass.Egress) != cmdclass.Ask || table.mode(cmdclass.HostInfo) != cmdclass.Deny || table.mode(cmdclass.DevTools) != cmdclass.Allow {
		t.Fatalf("modes %+v", table.Modes)
	}
	if len(table.Assigned) != 0 || len(table.LANHosts) != 0 || len(table.Ports) != 1 {
		t.Fatalf("table %+v", table)
	}
}

// approvalsByCapability judges commands by the table in dir, with analyze
// standing in for the parser.
func approvalsByCapability(t *testing.T, scope desktop.Scope, asked *atomic.Int32, shown *string, parts ...cmdclass.Part) *hostApprovals {
	approvals := approvalsAnswering(scope, true, asked, shown)
	approvals.capabilities = &hostCapabilities{path: filepath.Join(t.TempDir(), "host-capabilities.json")}
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	approvals.analyze = func(context.Context, hostbridge.CommandRequest) cmdclass.Result { return cmdclass.Result{Parts: parts} }
	return approvals
}

func TestCommandAlwaysTurnsCapabilitiesOnForEveryProject(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsByCapability(t, desktop.Always, &asked, &shown, part("svn status", cmdclass.VCSSync), part(`Remove-Item Assets\old.txt`, cmdclass.DeleteFiles))
	first := hostbridge.CommandRequest{Command: `svn status; Remove-Item Assets\old.txt`, Dir: "/p/a", Project: "/p/a"}
	if err := approvals.approve(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"？删除文件", "版本控制同步", "「始终允许」会把「删除文件」改为始终允许"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("dialog lacks %q:\n%s", want, shown)
		}
	}
	other := hostbridge.CommandRequest{Command: "Remove-Item x", Dir: "/p/b", Project: "/p/b"}
	if err := approvals.approve(context.Background(), other); err != nil || asked.Load() != 1 {
		t.Fatalf("another project: %v, asked %d", err, asked.Load())
	}
	if approvals.capabilities.read().mode(cmdclass.DeleteFiles) != cmdclass.Allow {
		t.Fatal("always allow was not written to the table")
	}
}

func TestCommandRedLineNeverAsksAndOldGrantsDoNotApply(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsByCapability(t, desktop.Always, &asked, nil, part("svn status", cmdclass.VCSSync), part("ipconfig", cmdclass.HostInfo))
	// A grant for the project from an earlier version lets nothing through.
	_ = approvals.grants.grant(hostGrantProject+"/p/a", []string{"commands"})
	approvals.allowed[hostGrantProject+"/p/a"] = true
	approvals.policy = func() (string, time.Duration) { return hostApprovalAllowOnTimeout, time.Minute }
	err := approvals.approve(context.Background(), waitingRequest)
	if err == nil || !strings.Contains(err.Error(), "「ipconfig」属于「宿主机网络与环境信息」") || asked.Load() != 0 {
		t.Fatalf("err %v asked %d", err, asked.Load())
	}
	approvals.analyze = func(context.Context, hostbridge.CommandRequest) cmdclass.Result {
		return cmdclass.Result{Parts: []cmdclass.Part{part("Remove-Item x", cmdclass.DeleteFiles)}}
	}
	if err := approvals.approve(context.Background(), waitingRequest); err != nil || asked.Load() != 1 {
		t.Fatalf("an old project grant skipped the question: %v asked %d", err, asked.Load())
	}
}

func TestCommandAskedCapabilitiesRunOnTimeout(t *testing.T) {
	approvals := approvalsWaiting(hostApprovalAllowOnTimeout, 50*time.Millisecond, 0, nil)
	approvals.capabilities = &hostCapabilities{path: filepath.Join(t.TempDir(), "host-capabilities.json")}
	approvals.analyze = func(context.Context, hostbridge.CommandRequest) cmdclass.Result {
		return cmdclass.Result{Parts: []cmdclass.Part{part("Remove-Item x", cmdclass.DeleteFiles), part(`Get-Content C:\x`, cmdclass.OutsideFiles)}}
	}
	if err := approvals.approve(context.Background(), waitingRequest); err != nil {
		t.Fatalf("delete and outside files may run on timeout: %v", err)
	}
	approvals.analyze = func(context.Context, hostbridge.CommandRequest) cmdclass.Result {
		return cmdclass.Result{Parts: []cmdclass.Part{part("Remove-Item x", cmdclass.DeleteFiles), part("python x.py", cmdclass.DevTools)}}
	}
	if store := approvals.capabilities; store.apply(hostCapabilityChange{Capability: cmdclass.DevTools, Mode: ptrMode(cmdclass.Ask)}) != nil {
		t.Fatal("set dev tools to ask")
	}
	if err := approvals.approve(context.Background(), waitingRequest); !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("dev tools set to ask may not run unanswered: %v", err)
	}
}

func ptrMode(m cmdclass.Mode) *cmdclass.Mode { return &m }

func TestPluginToolIsJudgedByItsPermissions(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsByCapability(t, desktop.Always, &asked, &shown)
	approvals.permissions = map[string][]string{"computer": {"screen", "input"}, "fetcher": {"network"}}
	call := hostbridge.ToolRequest{Plugin: "computer", Tool: "screenshot", Arguments: "{}"}
	if err := approvals.approveTool(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown, "需要　屏幕与键鼠") {
		t.Fatalf("dialog: %s", shown)
	}
	// "Always" is kept for that plugin, not turned on for every plugin.
	if err := approvals.approveTool(context.Background(), call); err != nil || asked.Load() != 1 {
		t.Fatalf("second call: %v asked %d", err, asked.Load())
	}
	if approvals.capabilities.read().mode(cmdclass.ScreenInput) != cmdclass.Ask {
		t.Fatal("a plugin's always allow changed the table")
	}
	if !approvals.grants.allowed(hostGrantPlugin+"computer", []string{"screen", "input"}) {
		t.Fatal("the plugin grant was not written")
	}
	// Screen and input set to always allow covers every plugin needing it.
	if err := approvals.capabilities.apply(hostCapabilityChange{Capability: cmdclass.ScreenInput, Mode: ptrMode(cmdclass.Allow)}); err != nil {
		t.Fatal(err)
	}
	approvals.permissions["viewer"] = []string{"screen"}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "viewer", Tool: "look", Arguments: "{}"}); err != nil || asked.Load() != 1 {
		t.Fatalf("viewer: %v asked %d", err, asked.Load())
	}
	// Network is asked about until the user allows it.
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "fetcher", Tool: "get", Arguments: "{}"}); err != nil || asked.Load() != 2 {
		t.Fatalf("fetcher: %v asked %d", err, asked.Load())
	}
}

func TestNetworkRequestIsApprovedForOneRun(t *testing.T) {
	var asked atomic.Int32
	var title, shown string
	approvals := approvalsByCapability(t, desktop.Always, &asked, nil,
		part("git clone https://github.com/x/y.git", cmdclass.VCSSync), cmdclass.Part{Text: "git clone https://github.com/x/y.git", Capability: cmdclass.Egress, Note: "目标 https://github.com/x/y.git"})
	var noAlways bool
	approvals.ask = nil
	approvals.askShown = func(_ context.Context, q desktop.Question, shownFn func()) (desktop.Scope, bool) {
		asked.Add(1)
		title, shown, noAlways = q.Title, q.Message, q.NoAlways
		shownFn()
		return desktop.Always, true
	}
	request := hostbridge.CommandRequest{Command: "git clone https://github.com/x/y.git", Dir: "/p/a", Project: "/p/a"}
	grant, err := approvals.approveRun(context.Background(), request)
	if err != nil || !grant.Network {
		t.Fatalf("grant %+v err %v", grant, err)
	}
	if !strings.HasPrefix(title, "申请联网") || noAlways {
		t.Fatalf("title %q noAlways %v", title, noAlways)
	}
	for _, want := range []string{"git clone https://github.com/x/y.git", "目标 https://github.com/x/y.git", "不会改变模型的出口", "只对这一条命令的这一次运行生效", "「始终允许」会把「申请联网」改为始终允许"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("dialog lacks %q:\n%s", want, shown)
		}
	}
	// The targets are hosts, not the command again.
	if _, targets, _ := strings.Cut(shown, "联网目标：\n"); !strings.HasPrefix(targets, "　github.com\n") {
		t.Fatalf("targets are not the host:\n%s", shown)
	}
	// "Always" turns network requests on for good: the next run gets the
	// network without asking.
	if approvals.capabilities.read().mode(cmdclass.Egress) != cmdclass.Allow {
		t.Fatal("always allow did not turn network requests on")
	}
	if grant, err := approvals.approveRun(context.Background(), request); err != nil || !grant.Network || asked.Load() != 1 {
		t.Fatalf("second run: %+v %v asked %d", grant, err, asked.Load())
	}
}

// "Allow once" leaves network requests asked about.
func TestNetworkRequestAllowedOnceAsksAgain(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsByCapability(t, desktop.Once, &asked, nil,
		cmdclass.Part{Text: "curl https://example.com", Capability: cmdclass.Egress, Note: "目标 https://example.com"})
	request := hostbridge.CommandRequest{Command: "curl https://example.com", Dir: "/p/a", Project: "/p/a"}
	for range 2 {
		if grant, err := approvals.approveRun(context.Background(), request); err != nil || !grant.Network {
			t.Fatalf("grant %+v err %v", grant, err)
		}
	}
	if asked.Load() != 2 || approvals.capabilities.read().mode(cmdclass.Egress) != cmdclass.Ask {
		t.Fatalf("asked %d mode %s", asked.Load(), approvals.capabilities.read().mode(cmdclass.Egress))
	}
}

func TestNetworkParameterAsksAndTimeoutRefuses(t *testing.T) {
	approvals := approvalsWaiting(hostApprovalAllowOnTimeout, 50*time.Millisecond, 0, nil)
	approvals.capabilities = &hostCapabilities{path: filepath.Join(t.TempDir(), "host-capabilities.json")}
	approvals.analyze = func(context.Context, hostbridge.CommandRequest) cmdclass.Result {
		return cmdclass.Result{Parts: []cmdclass.Part{part("python fetch.py", cmdclass.DevTools)}}
	}
	plain := hostbridge.CommandRequest{Command: "python fetch.py", Dir: "/p/a", Project: "/p/a"}
	if grant, err := approvals.approveRun(context.Background(), plain); err != nil || grant.Network {
		t.Fatalf("without the parameter the command runs without network access: %+v %v", grant, err)
	}
	plain.Network = true
	if _, err := approvals.approveRun(context.Background(), plain); !errors.Is(err, errHostApprovalTimedOut) {
		t.Fatalf("an unanswered request for network access ran: %v", err)
	}
}

// "Always" for a plugin that reaches the network is kept for that plugin,
// and the dialog says where its connections leave from.
func TestNetworkPluginAlwaysIsRemembered(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsByCapability(t, desktop.Always, &asked, &shown)
	approvals.permissions = map[string][]string{"fetcher": {"network"}, "mesh": {"network"}}
	approvals.guest["mesh"] = true
	call := hostbridge.ToolRequest{Plugin: "fetcher", Tool: "get", Arguments: "{}"}
	for range 2 {
		if err := approvals.approveTool(context.Background(), call); err != nil {
			t.Fatal(err)
		}
	}
	if asked.Load() != 1 {
		t.Fatalf("always allow was not remembered: asked %d", asked.Load())
	}
	if !strings.Contains(shown, networkNote) || !strings.Contains(shown, "「始终允许」会记住对这个插件的授权（包括联网）") {
		t.Fatalf("dialog for a plugin on this computer:\n%s", shown)
	}
	if approvals.capabilities.read().mode(cmdclass.PluginNetwork) != cmdclass.Ask {
		t.Fatal("a plugin's always allow changed the table")
	}
	// A plugin inside the environment is another plugin, asked about once,
	// and its connections do not leave from this computer.
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "mesh", Tool: "run", Arguments: "{}"}); err != nil || asked.Load() != 2 {
		t.Fatalf("mesh: %v asked %d", err, asked.Load())
	}
	if strings.Contains(shown, networkNote) || !strings.Contains(shown, guestNetworkNote) {
		t.Fatalf("dialog for a plugin inside the environment:\n%s", shown)
	}
	// Plugin network set to always allow covers every plugin.
	if err := approvals.capabilities.apply(hostCapabilityChange{Capability: cmdclass.PluginNetwork, Mode: ptrMode(cmdclass.Allow)}); err != nil {
		t.Fatal(err)
	}
	approvals.permissions["other"] = []string{"network"}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "other", Tool: "x", Arguments: "{}"}); err != nil || asked.Load() != 2 {
		t.Fatalf("other: %v asked %d", err, asked.Load())
	}
}

// Without the egress protection no command runs and nobody is asked.
func TestCommandsAreRefusedWhileProtectionIsMissing(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsByCapability(t, desktop.Once, &asked, nil, part("svn status", cmdclass.VCSSync))
	approvals.requireRun = func() error { return fmt.Errorf("%w：没有安装", egress.ErrProtectionMissing) }
	_, err := approvals.approveRun(context.Background(), waitingRequest)
	if !errors.Is(err, egress.ErrProtectionMissing) || asked.Load() != 0 {
		t.Fatalf("err %v asked %d", err, asked.Load())
	}
	approvals.requireRun = func() error { return nil }
	if _, err := approvals.approveRun(context.Background(), waitingRequest); err != nil {
		t.Fatal(err)
	}
}

func TestEgressViewOffWindows(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	view := s.hostEgressView()
	if runtime.GOOS != "windows" && (view.Supported || view.State != egress.StateUnsupported) {
		t.Fatalf("view %+v", view)
	}
	if err := s.hostEgressGuard().Require(egress.PurposeCommand); runtime.GOOS != "windows" && err != nil {
		t.Fatal(err)
	}
}

func TestNetworkTargetsShowEachHostOnce(t *testing.T) {
	egress := func(text, note string) cmdclass.Part {
		return cmdclass.Part{Text: text, Capability: cmdclass.Egress, Note: note}
	}
	got := networkTargets([]cmdclass.Part{
		egress(`curl.exe -sS https://example.com`, "目标 https://example.com"),
		egress(`curl.exe -sS https://example.com/a`, "目标 https://example.com/a"),
		egress(`git push git@github.com:x/y.git`, "目标 git@github.com:x/y.git"),
		egress(`Invoke-WebRequest http://10.0.0.5:8080/x`, "目标 http://10.0.0.5:8080/x"),
		egress(`ping example.org`, "目标 example.org"),
		egress(`curl $u`, "目标地址是算出来的：$u"),
		egress(`nc`, ""),
		part("Get-ChildItem", cmdclass.ReadProject),
	})
	want := "　example.com\n　github.com\n　10.0.0.5:8080\n　example.org\n　目标地址是算出来的：$u\n　nc"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
