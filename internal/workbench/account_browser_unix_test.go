//go:build !windows

package workbench

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the controller's real launch arguments and guest reuse checks.
// Only the socket and per-service files exist. No guest or systemd is used.
func TestManagedBrowserReusesLiveEngine(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("guest launcher uses Linux flock")
	}
	h := newFakeSSHHost(t)
	s := testServer(t)
	s.ready = true
	_, gate := grantedToolUpdateServer(t)
	s.publishGate(gate.Status())
	id, instance := strings.Repeat("a", 24), strings.Repeat("b", 24)
	a := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: instance}
	dir := h.dir(t, "run/desktop-"+instance)
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir) // Keep the Unix socket path under the kernel limit.
	listener, err := net.Listen("unix", "account-browser.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	write(filepath.Join(dir, "browser-engine"), "firefox\n")
	write(filepath.Join(dir, "browser-scope"), "shared\n")
	// Run the embedded script only up to the point where a cold launch
	// would change the service. Feed it the arguments sent over fake SSH.
	launcher, _, found := strings.Cut(linuxAccountDesktop, "\nsudo systemctl reset-failed \"$unit.service\"")
	if !found {
		t.Fatal("missing cold launch")
	}
	launcher = strings.Replace(launcher, `runtime="/run/$unit"`, `runtime="$HOME/run/$unit"`, 1)
	launcher = strings.ReplaceAll(launcher, "/usr/bin/firefox-esr", "/bin/bash")
	write(h.path("launch"), launcher+"\nprintf '%s' \"$engine\" > \"$HOME/started\"\n")
	write(h.client(t, "usr/bin/ssh"), "#!/bin/bash\nexport HOME='"+h.root+"'\n"+`
command=${!#}
case "$command" in
  "sudo systemd-run "*) cat >/dev/null ;;
  "exec env "*)
    read -ra args <<< "${command##* -- }"
    systemctl() {
      case "$1" in
        is-active) [[ ! -f $HOME/inactive ]] ;;
        show) cat "$HOME/inactive" ;;
      esac
    }
    sudo() { exit 91; }
    source "$HOME/launch" "${args[@]}" ;;
  "exec /usr/local/lib/desktop-auth-browser.py --account-id `+instance+` --stdin") cat > "$HOME/address" ;;
  *) exit 92 ;;
esac
`)
	s.preferences.BrowserEngine = "chromium"
	open := func() error { return s.openAccountBrowserPage(t.Context(), a, accountBrowserIPPage) }
	if err := open(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(h.path("address")); err != nil || string(got) != accountBrowserIPPage || s.preferredBrowserEngine() != "chromium" {
		t.Fatalf("wrong navigation or preference: %s %v", got, err)
	}
	if err := s.runAccountDisplay(t.Context(), s.jobs.execution(), instance, a, "browser", false, "chromium"); err == nil || !strings.Contains(err.Error(), "另一内核") {
		t.Fatalf("explicit engine mismatch accepted: %v", err)
	}
	write(filepath.Join(dir, "browser-scope"), "node-"+id)
	if err := open(); err == nil {
		t.Fatal("accepted another network binding")
	}
	write(filepath.Join(dir, "browser-scope"), "shared")
	write(filepath.Join(dir, "browser-engine"), "invalid")
	if err := open(); err == nil {
		t.Fatal("unknown engine accepted")
	}
	write(filepath.Join(dir, "browser-engine"), "chromium")
	s.preferences.BrowserEngine = "firefox"
	if err := open(); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	if err := open(); err == nil {
		t.Fatal("accepted a missing socket")
	}
	write(h.path("inactive"), "activating")
	if err := open(); err == nil {
		t.Fatal("started a second service during a transition")
	}
	if _, err := os.Stat(h.path("started")); !os.IsNotExist(err) {
		t.Fatal("replaced an existing service")
	}
	write(h.path("inactive"), "inactive")
	if err := open(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(h.path("started")); err != nil || string(got) != "firefox" {
		t.Fatalf("cold start did not use the saved browser: %s %v", got, err)
	}
}

func TestAccountBrowserManualLoginUsesLiveGuestKey(t *testing.T) {
	h := newFakeSSHHost(t)
	s := testServer(t)
	s.ready = true
	_, gate := grantedToolUpdateServer(t)
	s.publishGate(gate.Status())
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return nil }
	owner := claudeAccount{ID: strings.Repeat("a", 24), Source: "managed", BrowserProfile: true, DesktopInstanceID: strings.Repeat("b", 24)}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{owner}}); err != nil {
		t.Fatal(err)
	}
	login := newTerminalSession(nil)
	login.id, login.kind = "1234567890abcdef", "claude-login"
	login.claudeAccountID, login.loginGuestID = owner.ID, strings.Repeat("c", 24)
	ordinary := newTerminalSession(nil)
	ordinary.id, ordinary.kind, ordinary.claudeAccountID = "fedcba0987654321", "claude", owner.ID
	s.terminals.sessions = map[string]*terminalSession{login.id: login, ordinary.id: ordinary}
	// Accept only the exact argument list. Never log the address or arguments.
	prefix := "exec " + accountBrowserOpener + " --account-id " + owner.DesktopInstanceID
	keyed := prefix + " --login-id " + login.loginGuestID
	script := "#!" + h.bash + "\n" + `
case "${!#}" in
  "` + keyed + ` --stdin") action=manual ;;
  "` + keyed + ` --resume-login") action=resume ;;
  "` + prefix + ` --stdin") action=plain ;;
  *) exit 1 ;;
esac
if [[ $action == resume ]]; then [[ -z $(cat) ]] || exit 2
else [[ $(cat) == 'https://claude.ai/oauth/authorize?state=fixture' ]] || exit 3; fi
echo "$action" >> '` + h.log + `'
`
	if err := os.WriteFile(h.client(t, "usr/bin/ssh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	click := func(session *terminalSession) bool {
		w := request(s, "POST", "/api/terminals/"+session.id+"/login-link", s.origin,
			`{"url":"https://claude.ai/oauth/authorize?state=fixture"}`, true)
		if strings.Contains(w.Body.String(), "fixture") || strings.Contains(w.Body.String(), login.loginGuestID) {
			t.Fatal("login data leaked in response")
		}
		return w.Code == 200
	}
	if !click(login) || !click(login) || !click(ordinary) || s.resumeAccountBrowserLogin(t.Context(), owner) != nil {
		t.Fatal("manual navigation or resume failed")
	}
	ordinary.kind, ordinary.agent, ordinary.loginGuestID = "claude-login", "other", strings.Repeat("d", 24)
	login.dismissed = true
	if click(login) || s.resumeAccountBrowserLogin(t.Context(), owner) == nil {
		t.Fatal("accepted dismissed login or another agent's key")
	}
	login.dismissed = false
	s.desktopAction = func(context.Context, string, claudeAccount, string) error {
		login.closed = true
		return nil
	}
	if click(login) {
		t.Fatal("manual click outlived the login")
	}
	if got, err := os.ReadFile(h.log); err != nil || string(got) != "manual\nmanual\nplain\nresume\n" {
		t.Fatal("wrong login binding or unexpected navigation")
	}
}

func TestStandaloneBrowserCredentialsConfirmExit(t *testing.T) {
	h := newFakeSSHHost(t)
	s := testServer(t)
	markTestVMRunning(t, s)
	s.ready = true
	standalone := independentBrowser("", "shared", "default", "").instance
	managed := strings.Repeat("a", 24)
	owner := claudeAccount{ID: managed, Source: "managed", BrowserProfile: true, DesktopInstanceID: managed}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{owner}}); err != nil {
		t.Fatal(err)
	}
	script := "#!" + h.bash + "\n" + `
case "${!#}" in
  *"systemctl is-active --quiet desktop-"*) exit 1 ;;
  *"systemctl show --property=ActiveState --value desktop-` + standalone + `.service"*)
    cat '` + h.path("state") + `'
    [[ ! -f '` + h.path("error") + `' ]] ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(h.client(t, "usr/bin/ssh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state string
		want  int
	}{{"activating", 409}, {"active", 409}, {"deactivating", 409}, {"", 409}, {"failed", 410}, {"inactive", 410}} {
		if err := os.WriteFile(h.path("state"), []byte(tc.state+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		w := request(s, "GET", "/api/agent-browsers/shared/default/vnc-credentials", "", "", true)
		if w.Code != tc.want || w.Code == 410 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("state %q: got %d, want %d", tc.state, w.Code, tc.want)
		}
	}
	if err := os.WriteFile(h.path("error"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"agent-browsers/shared/default", "agent-browsers/claude/" + managed, "desktop-instances/" + managed} {
		if w := request(s, "GET", "/api/"+path+"/vnc-credentials", "", "", true); w.Code != 409 {
			t.Fatalf("expected retry for %s, got %d", path, w.Code)
		}
	}
}
