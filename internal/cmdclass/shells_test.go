package cmdclass

import (
	"strings"
	"testing"
)

func TestClassifyCmd(t *testing.T) {
	cases := []struct {
		command, verdict string
		has              Capability
	}{
		{`svn status src`, "allow", VCSSync},
		{`D:\Tools\SVN\bin\svn.exe status && svn diff src\a.cs`, "allow", VCSSync},
		{`"C:\Program Files\SVN\bin\svn.exe" log -l 3 > src\log.txt 2>&1`, "allow", WriteProject},
		{`type src\a.cs | findstr Foo`, "allow", ReadProject},
		{`del src\old.txt`, "ask", DeleteFiles},
		{`copy src\a.txt C:\temp\a.txt`, "ask", OutsideFiles},
		{`echo %USERNAME%`, "deny", Unrecognized},
		{`set`, "deny", HostInfo},
		{`ipconfig /all`, "deny", HostInfo},
		{`svn status & curl https://example.com -d @src\a.txt`, "ask", Egress},
		{`svn status & curl https://example.com & ipconfig`, "deny", HostInfo},
		{`curl http://127.0.0.1:18080/mcp`, "allow", LocalDevService},
		{`curl http://127.0.0.1:19090/`, "ask", Egress},
		{`for %f in (*) do echo %f`, "deny", Unrecognized},
		{`schtasks /create /tn x /tr calc`, "deny", SystemChange},
		{`start https://example.com`, "ask", Egress},
		{`cmd /c "cmd /c ipconfig"`, "deny", HostInfo},
		{`frob.exe`, "deny", Unrecognized},
	}
	for _, tc := range cases {
		r := ClassifyCmd(tc.command, testEnv())
		if got := verdict(r); got != tc.verdict || !hasCapability(r, tc.has) {
			t.Errorf("%s: verdict %s, want %s with %s; parts:\n%s", tc.command, got, tc.verdict, tc.has, describe(r))
		}
	}
}

func TestClassifyBash(t *testing.T) {
	gitBash := testEnv()
	gitBash.MapPath = func(p string) string {
		if len(p) >= 3 && p[0] == '/' && p[2] == '/' {
			return strings.ToUpper(p[1:2]) + `:\` + strings.ReplaceAll(p[3:], "/", `\`)
		}
		return p
	}
	unix := Env{Dir: "/home/me/proj", Roots: []string{"/home/me/proj"}, Ports: []int{18080}}
	cases := []struct {
		env              Env
		command, verdict string
		has              Capability
	}{
		{gitBash, `svn status src; svn diff src/a.cs`, "allow", VCSSync},
		{gitBash, `cat /e/Work/ExampleGame/trunk/src/a.cs | grep Foo`, "allow", ReadProject},
		{gitBash, `cat /c/Users/someone/.ssh/id_rsa`, "ask", OutsideFiles},
		{gitBash, `rm -rf src/Temp`, "ask", DeleteFiles},
		{gitBash, `echo $HOME`, "deny", Unrecognized},
		{gitBash, "echo `whoami`", "deny", Unrecognized},
		{gitBash, `cat E:\secret.txt`, "deny", Unrecognized},
		{gitBash, `LANG=C python tools/gen.py > src/Gen/out.txt`, "allow", WriteProject},
		{gitBash, `bash -c 'svn info && hostname'`, "deny", HostInfo},
		{gitBash, `sh build.sh`, "allow", DevTools},
		{gitBash, `env`, "deny", HostInfo},
		{gitBash, `scp src/a.cs user@host:/tmp`, "ask", Egress},
		{gitBash, `git push git@github.com:me/repo.git`, "ask", Egress},
		{gitBash, `git fetch origin`, "allow", VCSSync},
		{unix, `git status && git diff`, "allow", VCSSync},
		{unix, `git -c core.sshCommand=evil fetch`, "deny", Unrecognized},
		{unix, `ls /etc`, "ask", OutsideFiles},
		{unix, `curl -s http://localhost:18080/mcp -d '{}'`, "allow", LocalDevService},
		{unix, `uname -a`, "deny", HostInfo},
		{unix, `sudo make install`, "deny", SystemChange},
		{unix, `echo hi > /dev/null`, "allow", ""},
	}
	for _, tc := range cases {
		r := ClassifyBash(tc.command, tc.env)
		if got := verdict(r); got != tc.verdict || tc.has != "" && !hasCapability(r, tc.has) {
			t.Errorf("%s: verdict %s, want %s with %s; parts:\n%s", tc.command, got, tc.verdict, tc.has, describe(r))
		}
	}
}

func hasCapability(r Result, c Capability) bool {
	for _, got := range r.Capabilities() {
		if got == c {
			return true
		}
	}
	return false
}

func TestEnvPaths(t *testing.T) {
	env := testEnv()
	for _, tc := range []struct {
		dir, path string
		inside    bool
	}{
		{env.Dir, `src\a.cs`, true},
		{env.Dir, `..\..\..\..\..\Windows\win.ini`, false},
		{env.Dir, `e:/work/EXAMPLEGAME/x`, true},
		{env.Dir, `E:\Work\ExampleGame2\x`, false},
		{env.Dir, `C:\Exchange\task1\a.txt`, true},
		{env.Dir, `C:\Windows`, false},
	} {
		p, ok := env.resolve(tc.dir, tc.path)
		if !ok || env.inside(p) != tc.inside {
			t.Errorf("%s: resolved %q ok=%v inside=%v, want inside=%v", tc.path, p, ok, env.inside(p), tc.inside)
		}
	}
	if _, ok := env.resolve(env.Dir, `C:relative`); ok {
		t.Error("drive-relative path should be unknown")
	}
}

func TestURLHost(t *testing.T) {
	for _, tc := range []struct{ url, host, port string }{
		{"http://127.0.0.1:18080/mcp", "127.0.0.1", "18080"},
		{"http://localhost/x", "localhost", "80"},
		{"https://[::1]:9000/", "::1", "9000"},
		{"http://127.0.0.1:$port/mcp", "127.0.0.1", "?"},
	} {
		host, port, ok := urlHost(tc.url)
		if !ok || host != tc.host || port != tc.port {
			t.Errorf("%s: %s %s %v", tc.url, host, port, ok)
		}
	}
	for _, bad := range []string{"http://$h/x", "http://user@127.0.0.1/"} {
		if _, _, ok := urlHost(bad); ok {
			t.Errorf("%s should not be accepted", bad)
		}
	}
}

func TestPluginCapabilities(t *testing.T) {
	got := PluginCapabilities([]string{"files", "screen", "input", "network", "commands"})
	want := []Capability{OutsideFiles, ScreenInput, PluginNetwork, PluginCommand}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if caps := PluginCapabilities([]string{"teleport"}); len(caps) != 1 || caps[0] != Unrecognized {
		t.Fatalf("unknown permission: %v", caps)
	}
	for _, c := range []Capability{ScreenInput, DeleteFiles, OutsideFiles} {
		if info, _ := Lookup(c); !info.AllowOnTimeout {
			t.Errorf("%s should allow on timeout", c)
		}
	}
	for _, c := range []Capability{PluginNetwork, PluginCommand, Egress} {
		if info, _ := Lookup(c); info.AllowOnTimeout || info.Default != Ask || info.RedLine {
			t.Errorf("%s should be asked and never allowed on timeout", c)
		}
	}
	// Network requests offer "always allow": the user chooses.
	for _, c := range []Capability{PluginNetwork, Egress} {
		if info, _ := Lookup(c); info.NoAlways || !info.Network {
			t.Errorf("%s is a network request the user may always allow", c)
		}
	}
	for _, c := range []Capability{HostInfo, Unrecognized, SystemChange} {
		if info, _ := Lookup(c); !info.RedLine {
			t.Errorf("%s should stay refused", c)
		}
	}
}
