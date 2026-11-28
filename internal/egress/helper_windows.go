//go:build windows

package egress

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// HelperCommand and CanaryCommand are the hidden subcommands of cage.exe
// that run the elevated installation and the marked test program.
const (
	HelperCommand = "egress-helper"
	CanaryCommand = "egress-canary"
)

// HelperMain is cage.exe egress-helper install|remove [--ports a,b]
// [--hosts x,y] --result <file>. It runs elevated, started by Cage with the
// user's consent, and refuses to act for a program started for Claude.
func HelperMain(args []string) int {
	if len(args) == 0 {
		return 2
	}
	action, rest := args[0], args[1:]
	var w Whitelist
	result := ""
	for i := 0; i+1 < len(rest); i += 2 {
		switch rest[i] {
		case "--ports":
			for _, p := range strings.Split(rest[i+1], ",") {
				if p = strings.TrimSpace(p); p == "" {
					continue
				}
				n, err := strconv.Atoi(p)
				if err != nil {
					return 2
				}
				w.Ports = append(w.Ports, n)
			}
		case "--hosts":
			for _, h := range strings.Split(rest[i+1], ",") {
				if h = strings.TrimSpace(h); h != "" {
					w.Hosts = append(w.Hosts, h)
				}
			}
		case "--result":
			result = rest[i+1]
		}
	}
	report := func(err error) int {
		if result != "" {
			text := "ok"
			if err != nil {
				text = err.Error()
			}
			_ = os.WriteFile(result, []byte(text), 0o644)
		}
		if err != nil {
			return 1
		}
		return 0
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return report(errors.New("需要管理员权限"))
	}
	if refuse, err := launcherRefused(); err != nil || refuse {
		return report(errors.New("拒绝：发起者是为 Claude 启动的程序，或无法确认发起者"))
	}
	switch action {
	case "install":
		return report(installPersistent(w))
	case "remove":
		return report(removePersistent())
	}
	return report(fmt.Errorf("unknown action %q", action))
}

// launcherRefused says the process that started this one carries the
// command marker: a command Claude ran, with or without network access,
// trying to change its own limits.
func launcherRefused() (bool, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(snapshot)
	self := windows.GetCurrentProcessId()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	parent := uint32(0)
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == self {
			parent = entry.ParentProcessID
			break
		}
	}
	if parent == 0 {
		return false, errors.New("no parent")
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, parent)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer token.Close()
	sids, err := RestrictingSIDs(token)
	if err != nil {
		return false, err
	}
	return RefuseLauncher(sids), nil
}

// runElevated starts cage.exe egress-helper with administrator rights,
// asking the user (UAC), and waits for it.
func runElevated(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	resultFile, err := os.CreateTemp("", "cage-egress-*.txt")
	if err != nil {
		return err
	}
	resultPath := resultFile.Name()
	resultFile.Close()
	defer os.Remove(resultPath)
	args = append([]string{HelperCommand}, append(args, "--result", resultPath)...)
	var quoted []string
	for _, a := range args {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(self)
	params, _ := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	info := shellExecuteInfo{mask: seeMaskNoCloseProcess | seeMaskNoAsync, verb: verb, file: file, parameters: params, show: 0}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, callErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errors.New("没有获得管理员授权（在 UAC 窗口中取消了）")
		}
		return fmt.Errorf("无法以管理员身份启动：%w", callErr)
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, uint32((5 * time.Minute).Milliseconds())); err != nil {
		return err
	}
	var code uint32
	_ = windows.GetExitCodeProcess(info.process, &code)
	text, _ := os.ReadFile(resultPath)
	if code != 0 {
		if len(text) > 0 {
			return errors.New(strings.TrimSpace(string(text)))
		}
		return fmt.Errorf("管理员辅助程序失败（退出码 %d）", code)
	}
	return nil
}

var (
	shell32            = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteEx = shell32.NewProc("ShellExecuteExW")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

type shellExecuteInfo struct {
	size          uint32
	mask          uint32
	hwnd          windows.HWND
	verb          *uint16
	file          *uint16
	parameters    *uint16
	directory     *uint16
	show          int32
	instApp       windows.Handle
	idList        uintptr
	class         *uint16
	keyClass      windows.Handle
	hotKey        uint32
	iconOrMonitor windows.Handle
	process       windows.Handle
}

// CanaryMain is cage.exe egress-canary <addr>: it tries to connect and
// prints BLOCKED when the filters refuse it.
func CanaryMain(args []string) int {
	if len(args) != 1 {
		return 2
	}
	conn, err := net.DialTimeout("tcp", args[0], 3*time.Second)
	if err == nil {
		conn.Close()
		fmt.Println("CONNECTED")
		return 0
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == 10013 {
		fmt.Println("BLOCKED")
		return 0
	}
	fmt.Println("ERROR " + err.Error())
	return 0
}

// Windows is the egress backend for this platform.
type Windows struct {
	mu     sync.Mutex
	tokens map[bool]windows.Token
}

func (*Windows) Supported() bool { return true }

func (*Windows) Verify(w Whitelist) (State, string, bool) { return verifyPersistent(w) }

func (*Windows) Install(w Whitelist) error {
	args := []string{"install"}
	if len(w.Ports) > 0 {
		var ports []string
		for _, p := range w.Ports {
			ports = append(ports, strconv.Itoa(p))
		}
		args = append(args, "--ports", strings.Join(ports, ","))
	}
	if len(w.Hosts) > 0 {
		args = append(args, "--hosts", strings.Join(w.Hosts, ","))
	}
	return runElevated(args...)
}

func (*Windows) Remove() error { return runElevated("remove") }

// Token is the token commands are started with, made once for each kind:
// with network access approved (command marker only) or not (both).
func (b *Windows) Token(network bool) (windows.Token, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if token, ok := b.tokens[network]; ok {
		return token, nil
	}
	token, err := CommandToken(network)
	if err != nil {
		return 0, err
	}
	if b.tokens == nil {
		b.tokens = map[bool]windows.Token{}
	}
	b.tokens[network] = token
	return token, nil
}

// Canary starts this program, marked, against a loopback port it is
// listening on that is not on any whitelist: the filters must refuse it.
func (b *Windows) Canary() error {
	// The filters must stop a run without network access.
	token, err := b.Token(false)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, CanaryCommand, listener.Addr().String())
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token), HideWindow: true, CreationFlags: 0x08000000}
	cmd.Dir = filepath.Dir(self)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("测试程序无法运行：%w", err)
	}
	switch text := strings.TrimSpace(string(out)); {
	case text == "BLOCKED":
		return nil
	case text == "CONNECTED":
		return errors.New("带标记的测试程序连上了不在白名单里的本机端口")
	default:
		return errors.New("测试程序的结果无法判断")
	}
}
