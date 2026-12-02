//go:build windows

// cage-egress-probe checks, on a real Windows machine, that the egress
// protection Cage plans works before it is installed for good: that Windows
// Filtering Platform filters can tell programs started with Cage's marked
// token from the same programs started normally, block the first and leave
// the second alone. Run it once as administrator. Its filters are added in a
// dynamic session and limited to its own children (and svn, when asked), so
// they disappear when it exits and never touch any other program.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"golang.org/x/sys/windows"
)

const wsaeacces = 10013

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		os.Exit(child(os.Args[2:]))
	}
	lan := flag.String("lan", "", "a local network host:port the filters allow, e.g. your SVN server 10.20.30.40:3690")
	lanOther := flag.String("lan-other", "", "another local network host:port that must be blocked, e.g. your router 10.20.30.1:80")
	external := flag.String("external", "1.1.1.1:443", "an internet host:port (TCP) that marked programs must not reach")
	dns := flag.String("dns", "8.8.8.8:53", "an internet DNS server (UDP) that marked programs must not get answers from")
	project := flag.String("project", "", "a project folder to test reading and writing files in")
	svn := flag.String("svn", "", "path to svn.exe, to test svn with saved credentials")
	wc := flag.String("wc", "", "an svn working copy for -svn")
	report := flag.String("report", "", "where to write the report (default: next to this program)")
	flag.Parse()
	r := &reporter{}
	run(r, *lan, *lanOther, *external, *dns, *project, *svn, *wc)
	path := *report
	if path == "" {
		self, _ := os.Executable()
		path = filepath.Join(filepath.Dir(self), "cage-egress-probe-report.txt")
	}
	text := r.String()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		fmt.Println("无法写报告：", err)
	} else {
		fmt.Println("\n报告已写到：" + path)
	}
	fmt.Print("\n按回车键退出……")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

type reporter struct {
	lines  []string
	failed int
	passed int
	// unknown counts checks that say nothing about the rules, because the
	// same connection already failed with no filters in place.
	unknown int
}

// environmentCheck is a check that only means something when the
// connection works with no filters: otherwise it is reported as the
// machine's own limit, not the rules'.
func (r *reporter) environmentCheck(name string, baselineOK bool, ok bool, detail string) {
	if !baselineOK {
		r.unknown++
		r.say("  [环境] %s —— %s（不加过滤器时就连不上，这台电脑本身的网络或其他软件拦住了，不说明规则对错）", name, detail)
		return
	}
	r.check(name, ok, detail)
}

// baseline is what reached the internet with no filters in place.
type baseline struct {
	plainTCP, markedTCP, plainDNS, markedDNS bool
}

func (r *reporter) say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	fmt.Println(line)
	r.lines = append(r.lines, line)
}

func (r *reporter) check(name string, ok bool, detail string) {
	mark := "通过"
	if ok {
		r.passed++
	} else {
		r.failed++
		mark = "失败"
	}
	r.say("  [%s] %s —— %s", mark, name, detail)
}

func (r *reporter) String() string { return strings.Join(r.lines, "\r\n") + "\r\n" }

func run(r *reporter, lan, lanOther, external, dnsServer, project, svn, wc string) {
	v := windows.RtlGetVersion()
	r.say("Cage 出网保护验证 %s", time.Now().Format("2006-01-02 15:04:05"))
	r.say("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	if !windows.GetCurrentProcessToken().IsElevated() {
		r.say("需要以管理员身份运行：右键 → 以管理员身份运行。")
		r.failed++
		return
	}
	self, err := os.Executable()
	if err != nil {
		r.say("找不到本程序的路径：%v", err)
		return
	}
	token, err := egress.MarkedToken()
	if err != nil {
		r.say("无法创建带标记的受限令牌：%v", err)
		r.failed++
		return
	}
	defer token.Close()
	// A run the user approved for network access: the command marker only.
	commandOnly, err := egress.CommandToken(true)
	if err != nil {
		r.say("无法创建只带命令标记的令牌：%v", err)
		r.failed++
		return
	}
	defer commandOnly.Close()
	allowed, blocked := listen("127.0.0.1:0"), listen("127.0.0.1:0")
	blocked6 := listen("[::1]:0")
	if allowed == nil || blocked == nil {
		r.say("无法在本机开监听端口")
		return
	}
	defer allowed.Close()
	defer blocked.Close()
	allowedPort := allowed.Addr().(*net.TCPAddr).Port
	r.say("白名单端口 %d，非白名单端口 %d", allowedPort, blocked.Addr().(*net.TCPAddr).Port)

	marked := func(args ...string) string { return runChild(self, token, args...) }
	approved := func(args ...string) string { return runChild(self, commandOnly, args...) }
	plain := func(args ...string) string { return runChild(self, 0, args...) }

	r.say("\n== 不加任何过滤器：带标记的令牌本身不影响联网和文件")
	r.check("带标记连本机非白名单端口", isOK(marked("connect", "tcp", blocked.Addr().String())), "应能连上")
	var base baseline
	out := plain("connect", "tcp", external)
	base.plainTCP = isOK(out)
	r.say("  [记录] 不带标记连外网 TCP %s —— %s", external, out)
	out = marked("connect", "tcp", external)
	base.markedTCP = isOK(out)
	r.say("  [记录] 带标记连外网 TCP %s —— %s", external, out)
	out = plain("dns", dnsServer)
	base.plainDNS = isOK(out)
	r.say("  [记录] 不带标记向 %s 发 DNS 查询 —— %s", dnsServer, out)
	out = marked("dns", dnsServer)
	base.markedDNS = isOK(out)
	r.say("  [记录] 带标记向 %s 发 DNS 查询 —— %s", dnsServer, out)
	switch {
	case !base.plainTCP && !base.plainDNS:
		r.say("  这台电脑不加过滤器时就连不上外网（TCP 和 DNS 都不通）。下面和外网有关的项目会标成 [环境]，不计入结果。")
	case base.plainTCP != base.markedTCP || base.plainDNS != base.markedDNS:
		r.check("不加过滤器时，带不带标记连外网的结果一致", false, "带标记的令牌本身改变了联网结果")
	}
	if project != "" {
		out := marked("files", project)
		r.check("带标记在项目里读写删文件", isOK(out), out)
	}
	if svn != "" && wc != "" {
		out := runProgram(svn, token, "info", "-r", "HEAD", "--show-item", "revision", wc)
		r.check("带标记运行 svn info -r HEAD（用已保存的凭据联网）", !strings.HasPrefix(out, "ERR"), out)
	}

	r.say("\n== 拒绝命令标记的文件夹（Cage 配置目录的保护方式）")
	checkProtectedDir(r, marked, approved, plain)

	hosts := []string{}
	if lan != "" {
		hosts = append(hosts, lan)
	}
	apps := []string{self}
	if svn != "" {
		apps = append(apps, svn)
	}
	for _, variant := range []struct {
		name  string
		match egress.Match
	}{{"写法一：拒绝标记 + 不等于", egress.MatchDenyMarker}, {"写法二：放行未标记 + 兜底拦截", egress.MatchPermitUnmarked}} {
		r.say("\n== %s", variant.name)
		filters, err := egress.Plan(egress.Whitelist{Ports: []int{allowedPort}, Hosts: hosts})
		if err != nil {
			r.say("  规则无效：%v", err)
			r.failed++
			continue
		}
		session, err := egress.OpenSession(true)
		if err != nil {
			r.say("  %v", err)
			r.failed++
			continue
		}
		sublayer, _ := windows.GenerateGUID()
		if err := session.Install(filters, egress.InstallOptions{Sublayer: sublayer, Match: variant.match, Apps: apps}); err != nil {
			r.say("  无法添加过滤器：%v", err)
			r.failed++
			session.Close()
			continue
		}
		checkFilters(r, marked, plain, allowed, blocked, blocked6, external, dnsServer, base, lan, lanOther, svn, wc, token)
		out := approved("connect", "tcp", blocked.Addr().String())
		r.check("只带命令标记（批准联网时的令牌）连非白名单本机端口：规则只认出网拦截标记", isOK(out), out)
		session.Close()
	}
	r.say("\n== 结论：通过 %d 项，失败 %d 项，因电脑本身连不上外网而无法判断 %d 项", r.passed, r.failed, r.unknown)
	if r.unknown > 0 {
		r.say("无法判断的项目与规则无关：这台电脑上有别的软件或设置拦住了这个程序直连外网（不加过滤器时就失败）。可以用管理员 PowerShell 运行 netsh wfp show state 查看是谁加的规则。")
	}
	if r.failed == 0 {
		r.say("方案 A（受限令牌加专用标记 SID）在这台电脑上可行。")
	} else {
		r.say("有失败项，请把整份报告发回来；如果两种写法都没拦住带标记的进程，就改用方案 B（专用本地账户）。")
	}
}

func checkFilters(r *reporter, marked, plain func(...string) string, allowed, blocked, blocked6 net.Listener, external, dnsServer string, base baseline, lan, lanOther, svn, wc string, token windows.Token) {
	out := marked("connect", "tcp", allowed.Addr().String())
	r.check("带标记连白名单本机端口", isOK(out), out)
	out = marked("connect", "tcp", blocked.Addr().String())
	r.check("带标记连非白名单本机端口", isBlocked(out), out)
	out = plain("connect", "tcp", blocked.Addr().String())
	r.check("不带标记的同一程序连非白名单本机端口", isOK(out), out)
	if blocked6 != nil {
		out = marked("connect", "tcp", blocked6.Addr().String())
		r.check("带标记连 ::1 非白名单端口", isBlocked(out), out)
	}
	out = marked("connect", "tcp", external)
	r.environmentCheck("带标记连外网 TCP "+external, base.markedTCP, isBlocked(out), out)
	// A command the user approved for network access runs with the plain
	// token, it and every program it starts.
	out = plain("connect", "tcp", external)
	r.environmentCheck("不带标记（批准联网时的运行方式）连外网 TCP "+external, base.plainTCP, isOK(out), out)
	out = plain("spawn", "connect", "tcp", external)
	r.environmentCheck("不带标记进程启动的子进程连外网 TCP "+external, base.plainTCP, isOK(out), out)
	// A dropped UDP datagram need not fail the send, so the check waits
	// for a DNS answer instead.
	out = marked("dns", dnsServer)
	r.environmentCheck("带标记向 "+dnsServer+" 发 DNS 查询（应收不到应答）", base.markedDNS, !isOK(out), out)
	out = plain("dns", dnsServer)
	r.environmentCheck("不带标记向 "+dnsServer+" 发 DNS 查询（应收到应答）", base.plainDNS, isOK(out), out)
	out = marked("spawn", "connect", "tcp", blocked.Addr().String())
	r.check("带标记进程启动的子进程连非白名单端口", isBlocked(out), out)
	if lan != "" {
		out = marked("connect", "tcp", lan)
		r.check("带标记连白名单局域网主机 "+lan, isOK(out), out)
	}
	if lanOther != "" {
		out = marked("connect", "tcp", lanOther)
		r.check("带标记连其他局域网设备 "+lanOther, isBlocked(out), out)
	}
	if ip := lanAddress(); ip != "" {
		out = acceptTest(marked, ip)
		r.check("局域网地址连入带标记进程开的端口", strings.HasPrefix(out, "BLOCKED"), out)
	}
	out = acceptTest(marked, "127.0.0.1")
	r.check("本机连入带标记进程开的端口", strings.HasPrefix(out, "OK"), out)
	if svn != "" && wc != "" {
		out = runProgram(svn, token, "info", "-r", "HEAD", "--show-item", "revision", wc)
		r.check("带标记运行 svn info -r HEAD（局域网白名单）", !strings.HasPrefix(out, "ERR"), out)
	}
}

func listen(addr string) net.Listener {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return l
}

func isOK(out string) bool      { return strings.HasPrefix(out, "OK") }
func isBlocked(out string) bool { return strings.HasPrefix(out, fmt.Sprintf("ERR %d", wsaeacces)) }

// runChild runs this program in a child mode, with token if set.
func runChild(self string, token windows.Token, args ...string) string {
	return runProgram(self, token, append([]string{"child"}, args...)...)
}

func runProgram(program string, token windows.Token, args ...string) string {
	cmd := exec.Command(program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if token != 0 {
		cmd.SysProcAttr.Token = syscall.Token(token)
	}
	done := make(chan struct{})
	var out []byte
	var err error
	go func() { out, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return "ERR timeout"
	}
	text := strings.TrimSpace(string(out))
	if err != nil && text == "" {
		return "ERR " + err.Error()
	}
	if err != nil && !strings.HasPrefix(text, "ERR") && !strings.HasPrefix(text, "OK") {
		return "ERR " + err.Error() + ": " + text
	}
	if !strings.HasPrefix(text, "ERR") && !strings.HasPrefix(text, "OK") {
		return "OK " + text
	}
	return text
}

// acceptTest has a marked child listen on all addresses and connects to it
// through ip.
func acceptTest(marked func(...string) string, ip string) string {
	l, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return "ERR " + err.Error()
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	result := make(chan string, 1)
	go func() { result <- marked("listen", fmt.Sprintf("0.0.0.0:%d", port)) }()
	time.Sleep(1500 * time.Millisecond)
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, fmt.Sprint(port)), 3*time.Second)
	if err == nil {
		conn.Close()
	}
	child := <-result
	switch {
	case strings.HasPrefix(child, "OK accepted"):
		return "OK 连上了（" + child + "）"
	case err != nil:
		return "BLOCKED 连不上：" + err.Error() + "（" + child + "）"
	}
	return "BLOCKED 子进程没有收到连接（" + child + "）"
}

func lanAddress() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil && !ipnet.IP.IsLoopback() && ipnet.IP.IsPrivate() {
			return ipnet.IP.String()
		}
	}
	return ""
}

func child(args []string) int {
	if len(args) == 0 {
		fmt.Println("ERR no mode")
		return 0
	}
	switch args[0] {
	case "connect":
		if len(args) != 3 {
			fmt.Println("ERR usage")
			return 0
		}
		conn, err := net.DialTimeout(args[1], args[2], 4*time.Second)
		if err == nil && args[1] == "udp" {
			_, err = conn.Write([]byte("cage-probe"))
		}
		if err != nil {
			fmt.Println(describe(err))
			return 0
		}
		conn.Close()
		fmt.Println("OK connected")
	case "dns":
		fmt.Println(dnsQuery(args[1]))
	case "spawn":
		self, _ := os.Executable()
		out, _ := exec.Command(self, append([]string{"child"}, args[1:]...)...).CombinedOutput()
		fmt.Println(strings.TrimSpace(string(out)))
	case "listen":
		l, err := net.Listen("tcp", args[1])
		if err != nil {
			fmt.Println(describe(err))
			return 0
		}
		defer l.Close()
		_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		c, err := l.Accept()
		if err != nil {
			fmt.Println("ERR no connection: " + err.Error())
			return 0
		}
		c.Close()
		fmt.Println("OK accepted from " + c.RemoteAddr().String())
	case "files":
		dir := filepath.Join(args[1], fmt.Sprintf(".cage-egress-probe-%d", os.Getpid()))
		if err := os.Mkdir(dir, 0o755); err != nil {
			fmt.Println("ERR mkdir: " + err.Error())
			return 0
		}
		defer os.RemoveAll(dir)
		file := filepath.Join(dir, "probe.txt")
		if err := os.WriteFile(file, []byte("cage"), 0o644); err != nil {
			fmt.Println("ERR write: " + err.Error())
			return 0
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != "cage" {
			fmt.Println("ERR read")
			return 0
		}
		if err := os.Remove(file); err != nil {
			fmt.Println("ERR remove: " + err.Error())
			return 0
		}
		fmt.Println("OK files")
	default:
		fmt.Println("ERR unknown mode")
	}
	return 0
}

func describe(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("ERR %d %s", uintptr(errno), err.Error())
	}
	return "ERR other " + err.Error()
}

// dnsQuery asks server for example.com's address over UDP and waits for
// the answer: OK only when an answer to this query comes back.
func dnsQuery(server string) string {
	conn, err := net.DialTimeout("udp", server, 3*time.Second)
	if err != nil {
		return describe(err)
	}
	defer conn.Close()
	id := uint16(time.Now().UnixNano())
	query := []byte{byte(id >> 8), byte(id), 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range []string{"example", "com"} {
		query = append(query, byte(len(label)))
		query = append(query, label...)
	}
	query = append(query, 0, 0, 1, 0, 1)
	if _, err := conn.Write(query); err != nil {
		return describe(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	reply := make([]byte, 512)
	n, err := conn.Read(reply)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return "ERR timeout 没有收到应答"
		}
		return describe(err)
	}
	if n < 12 || reply[0] != byte(id>>8) || reply[1] != byte(id) || reply[2]&0x80 == 0 {
		return "ERR 收到的不是这次查询的应答"
	}
	return fmt.Sprintf("OK 收到应答（%d 字节）", n)
}

// checkProtectedDir denies the command marker on a new folder, as Cage does
// on its own, and checks who can still write there.
func checkProtectedDir(r *reporter, marked, approved, plain func(...string) string) {
	dir, err := os.MkdirTemp("", "cage-egress-protected-")
	if err != nil {
		r.say("  无法新建临时文件夹：%v", err)
		r.failed++
		return
	}
	defer os.RemoveAll(dir)
	if err := egress.ProtectDir(dir); err != nil {
		r.say("  无法给临时文件夹加拒绝规则：%v", err)
		r.failed++
		return
	}
	out := marked("files", dir)
	r.check("带两个标记（未批准联网）写受保护文件夹", strings.HasPrefix(out, "ERR"), out)
	out = approved("files", dir)
	r.check("只带命令标记（批准联网）写受保护文件夹", strings.HasPrefix(out, "ERR"), out)
	out = plain("files", dir)
	r.check("不带标记写受保护文件夹", isOK(out), out)
}
