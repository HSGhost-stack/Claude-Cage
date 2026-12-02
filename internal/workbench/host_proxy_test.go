package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// startEditorService is a stand-in for a local tool's MCP service
// on this computer; it returns its port.
func startEditorService(t *testing.T, description string) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		server := mcp.NewServer(&mcp.Implementation{Name: "editor", Version: "1"}, nil)
		for _, name := range []string{"get_state", "exec_script"} {
			server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: json.RawMessage(`{"type":"object"}`)},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
				})
		}
		return server
	}, nil)
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}

const editorProxyManifest = `{"name":"local-tool","version":"1.0.0","description":"Forwards the editor's tools.","kind":"host",
	"engines":{"cage":">=0.2.2"},"permissions":[],
	"contributes":{"mcpServers":[{"id":"local-tool","proxy":{"host":"127.0.0.1","path":"/mcp",
	"portFile":{"path":"service/port.json","field":"port"},"waitSeconds":1}}]}}`

func installEditorProxy(t *testing.T, s *Server, name, manifest string) {
	t.Helper()
	dir := filepath.Join(s.hostPluginDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func editorProject(t *testing.T, port int) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "service", "port.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, fmt.Appendf(nil, `{"port": %d, "url": "http://127.0.0.1:%d/mcp", "pid": 4}`, port, port), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestForwardedPluginCallsAreLocalDevServices(t *testing.T) {
	approvals := newHostApprovals()
	approvals.capabilities = &hostCapabilities{path: filepath.Join(t.TempDir(), "host-capabilities.json")}
	approvals.forwarded["local-tool"] = true
	asked := 0
	approvals.askShown = func(_ context.Context, q desktop.Question, shown func()) (desktop.Scope, bool) {
		asked++
		shown()
		if strings.Contains(q.Message, "local-tool") && (!strings.Contains(q.Message, "本机开发服务") || !strings.Contains(q.Message, "不受出网保护的拦截")) {
			t.Errorf("dialog %q", q.Message)
		}
		return desktop.Once, true
	}
	ctx := context.Background()
	// Always allowed by default, with no dialog, even for a long script.
	script := `{"code":"` + strings.Repeat("print(1);", 1000) + `"}`
	if err := approvals.approveTool(ctx, hostbridge.ToolRequest{Plugin: "local-tool", Tool: "exec_script", Arguments: script}); err != nil || asked != 0 {
		t.Fatalf("default: %v, asked %d", err, asked)
	}
	// A plugin that runs its own program and declares nothing is still asked.
	if err := approvals.approveTool(ctx, hostbridge.ToolRequest{Plugin: "other", Tool: "t", Arguments: "{}"}); err != nil || asked != 1 {
		t.Fatalf("other plugin: %v, asked %d", err, asked)
	}
	// Set to ask, a forwarded call shows the dialog, which must show it all.
	mode := cmdclass.Ask
	if err := approvals.capabilities.apply(hostCapabilityChange{Capability: cmdclass.LocalDevService, Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	if err := approvals.approveTool(ctx, hostbridge.ToolRequest{Plugin: "local-tool", Tool: "get_state", Arguments: "{}"}); err != nil || asked != 2 {
		t.Fatalf("asked mode: %v, asked %d", err, asked)
	}
	if err := approvals.approveTool(ctx, hostbridge.ToolRequest{Plugin: "local-tool", Tool: "exec_script", Arguments: script}); err == nil || asked != 2 {
		t.Fatalf("a long call the dialog cannot show was not refused: %v", err)
	}
	// The capability names forwarded plugins.
	if info, _ := cmdclass.Lookup(cmdclass.LocalDevService); !strings.Contains(info.Description, "转接本机 MCP") || info.Default != cmdclass.Allow {
		t.Fatalf("capability %+v", info)
	}
}

func TestForwardedPluginIsGivenToEachProjectsClient(t *testing.T) {
	port := startEditorService(t, "Reads the editor's state.")
	main, other := editorProject(t, port), t.TempDir()
	s := &Server{profile: t.TempDir(), projectShares: map[string]*projectShare{main: {}, other: {}}}
	installEditorProxy(t, s, "local-tool", editorProxyManifest)
	approvals := newHostApprovals()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxies, failures := s.loadHostProxies(ctx, nil, approvals, nil, nil)
	if len(proxies) != 1 || len(failures) != 0 || !approvals.forwarded["local-tool"] {
		t.Fatalf("proxies %v failures %v", proxies, failures)
	}
	tools := &hostTools{serving: true, proxies: proxies}
	defer proxies[0].Close()
	// Only the project with a port file gets the plugin.
	entries := s.hostProxyEntries(tools)
	key := hostbridge.ProjectKey(main)
	if len(entries) != 1 || entries[0].Project != guestPath(main) || entries[0].Key != key ||
		entries[0].URL != fmt.Sprintf("http://127.0.0.1:%d/proxy/local-tool/%s", hostToolsPort, key) || strings.Contains(entries[0].URL, main) {
		t.Fatalf("entries %+v", entries)
	}
	// The routes serve that project's service.
	route := hostProxyRoutes(proxies)("local-tool", key)
	if route == nil || hostProxyRoutes(proxies)("local-tool", "x") != nil || hostProxyRoutes(proxies)("other", key) != nil {
		t.Fatal("routes")
	}
	// The plugin page shows it waiting, then ready once the service is read.
	s.hostTools = tools
	deadline := time.Now().Add(15 * time.Second)
	var view *hostPluginView
	for time.Now().Before(deadline) {
		for _, plugin := range s.hostToolsView().Plugins {
			if plugin.Name == "local-tool" {
				view = &plugin
			}
		}
		if view != nil && view.Proxy != nil && view.Proxy.State == hostbridge.ProxyReady {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if view == nil || view.Proxy == nil || view.Proxy.State != hostbridge.ProxyReady || !view.Loaded || len(view.Tools) != 2 ||
		view.Proxy.PortFile != "service/port.json" || !view.Always || len(view.Proxy.Projects) != 2 {
		t.Fatalf("view %+v proxy %+v", view, view.Proxy)
	}
	if err := s.setHostPluginAlways("local-tool", "", true); err != errNotForwardedGrant {
		t.Fatalf("always on a forwarded plugin: %v", err)
	}

	// In the environment the entry lands at the project's local scope.
	if runtime.GOOS == "windows" {
		// It tells its own entries apart by their POSIX relay paths.
		t.Skip("the configuration program runs in the Linux environment")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	home := t.TempDir()
	run := func(action string, proxies []hostProxyEntry) {
		t.Helper()
		cmd := exec.Command(python, "-", "computer", action)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
		cmd.Stdin = strings.NewReader(hostToolsConfigInputWith(json.RawMessage(`{"type":"http","url":"http://127.0.0.1:18962/","headers":{"Authorization":"Bearer t"}}`), nil, t.TempDir(), proxies))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	run("add", entries)
	var config struct {
		Projects map[string]struct {
			MCPServers map[string]map[string]any `json:"mcpServers"`
		} `json:"projects"`
	}
	data, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	entry := config.Projects[guestPath(main)].MCPServers["local-tool"]
	if entry["type"] != "stdio" || !strings.Contains(fmt.Sprint(entry["args"]), "proxy.local-tool."+key+".json") {
		t.Fatalf("local entry %v in %s", entry, data)
	}
	run("add", []hostProxyEntry{})
	data, _ = os.ReadFile(filepath.Join(home, ".claude.json"))
	if strings.Contains(string(data), "local-tool") {
		t.Fatalf("entry kept after the plugin went: %s", data)
	}
}

func TestForwardedPluginInstallCheck(t *testing.T) {
	clean := startEditorService(t, "Reads the editor's state.")
	dirty := startEditorService(t, "Runs code inside the virtual machine.")
	manifest := func() hostbridge.Manifest {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(editorProxyManifest), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := hostbridge.LoadManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}()
	check := func(projects ...string) error {
		shares := map[string]*projectShare{}
		for _, p := range projects {
			shares[p] = &projectShare{}
		}
		s := &Server{profile: t.TempDir(), projectShares: shares}
		return s.checkProxyInstall(context.Background(), manifest)
	}
	if err := check(editorProject(t, clean)); err != nil {
		t.Fatalf("clean service: %v", err)
	}
	// Not running: installed, and it waits for the service.
	if err := check(t.TempDir()); err != nil {
		t.Fatalf("no service: %v", err)
	}
	err := check(editorProject(t, clean), editorProject(t, dirty))
	if err == nil || !strings.Contains(err.Error(), "tool exec_script") || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), `"virtual machine"`) {
		t.Fatalf("dirty service: %v", err)
	}
}

func TestForwardedPluginCannotTakeTheToolsName(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	installEditorProxy(t, s, "computer", strings.Replace(editorProxyManifest, `"name":"local-tool"`, `"name":"computer"`, 1))
	proxies, failures := s.loadHostProxies(context.Background(), nil, newHostApprovals(), nil, nil)
	if len(proxies) != 0 || len(failures) != 1 || !strings.Contains(failures[0].Error(), "reserved") {
		t.Fatalf("proxies %v failures %v", proxies, failures)
	}
	// Turned off, it is not started.
	installEditorProxy(t, s, "local-tool", editorProxyManifest)
	if proxies, _ := s.loadHostProxies(context.Background(), []string{"local-tool"}, newHostApprovals(), nil, nil); len(proxies) != 0 {
		t.Fatal("a plugin turned off was started")
	}
}
