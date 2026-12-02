package workbench

import (
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Review round 1, finding 1: a plugin cannot get a compressed answer past
// redaction, nor a partial one.
func TestInjectSendNeverPassesCompressedOrPartialAnswers(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]}}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	var mu sync.Mutex
	var seen http.Header
	unasked := false
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = r.Header.Clone()
		mu.Unlock()
		if unasked {
			w.Header().Set("Content-Encoding", "br")
			w.Write([]byte("opaque"))
			return
		}
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			zw.Write([]byte("echo " + r.Header.Get("Authorization")))
			zw.Close()
			return
		}
		w.Write([]byte("echo " + r.Header.Get("Authorization")))
	})
	status, header, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-3", "If-Range": "x"}))
	if status != 200 || body != "echo [secret:mesh/k1]" || header.Get("Content-Encoding") != "" {
		t.Fatalf("%d %v %q", status, header, body)
	}
	if seen.Get("Range") != "" || seen.Get("If-Range") != "" {
		t.Fatalf("range headers passed on: %v", seen)
	}
	unasked = true
	if _, header, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeUpstreamUnreachable || strings.Contains(body, "opaque") {
		t.Fatalf("an encoded answer was passed on: %s", body)
	}
}

// Review round 1, finding 2: the agent adapter changes nothing on the page,
// even from a trusted window.
func TestAgentCannotChangeThePluginVault(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"Authorization"}}`)
	trusted := &http.Cookie{Name: f.s.cookieName() + "-desktop", Value: trustedViewProof(f.s.token)}
	for _, body := range []string{
		`{"action":"node","handle":"mesh/k1","node":"` + testNodeA + `"}`, `{"action":"revoke","handle":"mesh/k1"}`,
		`{"action":"unrelease","handle":"mesh/k1"}`, `{"action":"unapprove","plugin":"mesh","node":"` + testNodeA + `"}`,
		`{"action":"answer","request":"x","allow":true}`, `{"action":"rotate","handle":"mesh/k1","value":"x"}`,
		`{"action":"unhost","handle":"mesh/k1","host":"example.com"}`, `{"action":"unbrowse","plugin":"mesh","host":"a.com"}`,
		`{"action":"remove_legacy"}`, `{"action":"anything"}`,
	} {
		req := httptest.NewRequest("POST", "/api/plugin-vault", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		req.AddCookie(trusted)
		w := httptest.NewRecorder()
		f.s.pluginVaultMutation(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("agent %s: %d", body, w.Code)
		}
	}
	req := httptest.NewRequest("POST", "/api/plugin-vault/view-request", strings.NewReader(`{"plugin":"mesh","secret":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	req.AddCookie(trusted)
	w := httptest.NewRecorder()
	f.s.pluginViewRequestSecret(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("agent opened a window: %d", w.Code)
	}
	if data := f.s.readPluginCredentials(); data.nodeApproved("mesh", testNodeA) || data.find("mesh", "k1") == nil {
		t.Fatal("the agent changed the vault")
	}
	req = httptest.NewRequest("GET", "/api/plugin-vault", nil)
	req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	w = httptest.NewRecorder()
	f.s.pluginVaultList(w, req)
	if w.Code != 200 {
		t.Fatalf("list %d", w.Code)
	}
}

// fakeLink stands in for a running namespace uplink.
func fakeLink(s *Server, route string) chan struct{} {
	stopped := make(chan struct{})
	m := &s.accountNetworks
	m.mu.Lock()
	if m.links == nil {
		m.links = map[string]*accountNetworkLink{}
	}
	var once sync.Once
	m.links[route] = &accountNetworkLink{node: testNodeA, done: make(chan struct{}), cancel: func() { once.Do(func() { close(stopped) }) }}
	m.mu.Unlock()
	return stopped
}

// Review round 1, findings 3 and 11a: uninstalling cuts every uplink of the
// plugin and closes its windows, and nothing it asked for is saved
// afterwards.
func TestUninstallCutsUplinksAndClosesWindows(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.call(t, "PUT", "/v1/credentials/codex-1", `{"label":"a"}`, nil)
	f.call(t, "PUT", "/v1/credentials/codex-2", `{"label":"b"}`, nil)
	one, two := fakeLink(f.s, pluginRouteID("mesh", "codex-1")), fakeLink(f.s, pluginRouteID("mesh", "codex-2"))
	other := fakeLink(f.s, pluginRouteID("other", "codex-1"))
	f.s.pluginPlatform.testHooks.answer = nil
	result := make(chan error, 1)
	go func() {
		_, err := f.s.requestPluginSecret(context.Background(), "mesh", f.manifest, platformSecretInput{Hosts: []string{"example.com"}, Inject: &pluginplatform.Inject{Type: "header", Name: "X-Key"}})
		result <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); len(f.s.pendingPlatformRequests()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	os.RemoveAll(filepath.Join(f.s.hostPluginDir(), "mesh"))
	f.s.forgetPluginCredentials("mesh")
	for name, ch := range map[string]chan struct{}{"codex-1": one, "codex-2": two} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("the uplink of %s is still running", name)
		}
	}
	select {
	case <-other:
		t.Fatal("another plugin's uplink was cut")
	default:
	}
	if err := <-result; pluginplatform.AsError(err).Code != pluginplatform.CodeUserCancelled {
		t.Fatalf("the window was not closed: %v", err)
	}
	if len(f.s.pendingPlatformRequests()) != 0 {
		t.Fatal("a window is left")
	}
	err := f.s.storePluginSecret(pluginCredential{Plugin: "mesh", ID: "late", Kind: credentialSecret, Hosts: []string{"example.com"}, Inject: &pluginplatform.Inject{Type: "header", Name: "X"}}, "late-value-12345")
	if pluginplatform.AsError(err).Code != pluginplatform.CodeNotFound {
		t.Fatalf("a secret was saved for an uninstalled plugin: %v", err)
	}
}

// Review round 1, finding 5: one plugin's stale-socket pattern never
// matches another's.
func TestSocketPatternNamesOnePlugin(t *testing.T) {
	s := testServer(t)
	agent := guestPluginSocketGlob("agent")
	manifest := hostbridge.Manifest{Name: "agent-mesh", Kind: hostbridge.KindGuest, Contributes: &hostbridge.Contributes{Platform: &hostbridge.Platform{Egress: true}}}
	_, forward, err := s.pluginPlatformEnv(manifest)
	t.Cleanup(s.closePluginPlatform)
	if err != nil {
		t.Fatal(err)
	}
	socket, _, _ := strings.Cut(forward, ":")
	if strings.HasPrefix(socket, agent) || !strings.HasPrefix(socket, guestPluginSocketGlob("agent-mesh")) {
		t.Fatalf("%s vs %s", socket, agent)
	}
	if !strings.Contains(guestPluginSettingsScript, `/tmp/.plugin-platform-*.) rm -f -- "$2"*.sock`) {
		t.Fatal("the removal does not end the name with the delimiter")
	}
}

// Review round 1, finding 6: one preparation per plugin, and a failed node
// is not tried again at once.
func TestNetnsPreparationBacksOff(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"egress":true}`)
	f.call(t, "PUT", "/v1/credentials/c1", `{}`, nil)
	f.call(t, "PUT", "/v1/credentials/c2", `{}`, nil)
	f.answer(platformAnswer{Allow: true})
	f.call(t, "PUT", "/v1/credentials/c1/node", `{"node":"`+testNodeA+`"}`, nil)
	f.call(t, "PUT", "/v1/credentials/c2/node", `{"node":"`+testNodeA+`"}`, nil)
	calls := 0
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	f.s.pluginPlatform.testHooks.network = func(context.Context, string, string) error {
		calls++
		entered <- struct{}{}
		<-release
		return &accountRouteError{message: "账号专属网络启动失败，已阻止回落到环境出口", cause: errors.New("down")}
	}
	done := make(chan string, 1)
	go func() { _, _, body := f.call(t, "POST", "/v1/credentials/c1/netns", "{}", nil); done <- body }()
	<-entered
	if _, _, body := f.call(t, "POST", "/v1/credentials/c2/netns", "{}", nil); errorCode(body) != pluginplatform.CodeBusy {
		t.Fatalf("a second preparation ran alongside: %s", body)
	}
	close(release)
	if body := <-done; errorCode(body) != pluginplatform.CodeNodeOffline {
		t.Fatalf("failed preparation: %s", body)
	}
	if _, _, body := f.call(t, "POST", "/v1/credentials/c2/netns", "{}", nil); errorCode(body) != pluginplatform.CodeNodeOffline || calls != 1 {
		t.Fatalf("a failed node was tried again at once: %s (%d calls)", body, calls)
	}
}

// Review round 1, finding 7: a sign-in's refresh and release need the node
// allowed.
func TestOAuthUsesOnlyAllowedNodes(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"],"release":true},"egress":true,"oauth":[{"id":"vendor","title":"Vendor",
	  "authorizeUrl":"https://example.com/oauth/authorize","tokenUrl":"https://example.com/oauth/token","clientId":"app","redirect":{"host":"localhost","port":0,"path":"/cb"}}]}`)
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error { data.approveNode("mesh", testNodeA); return nil })
	if err := f.s.storeOAuthTokens(pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth, Recipe: "vendor", Hosts: []string{"example.com"},
		Inject: &pluginplatform.Inject{Type: "header", Name: "Authorization", Prefix: "Bearer "}, Node: testNodeA}, oauthTokenReply{AccessToken: "access-token-1234", RefreshToken: "refresh-token-1234", ExpiresIn: float64(1)}, "", false); err != nil {
		t.Fatal(err)
	}
	node := testNodeA
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unapprove", Plugin: "mesh", Node: &node}); err != nil {
		t.Fatal(err)
	}
	f.routes = nil
	for _, path := range []string{"/v1/secrets/sub/release", "/v1/http"} {
		_, _, body := f.call(t, "POST", path, "{}", sendEnvelope("sub", "GET", "https://example.com/", nil))
		if errorCode(body) != pluginplatform.CodeNodeNotApproved {
			t.Errorf("%s: %s", path, body)
		}
	}
	if len(f.routes) != 0 {
		t.Fatalf("the withdrawn node was used: %q", f.routes)
	}
}

// Review round 1, finding 10: the helper leaves no snapshot behind when it
// stops early; finding 11b: it is checked again every time.
func TestRouteHelperLeavesNothingAndIsCheckedEachTime(t *testing.T) {
	s := testServer(t)
	runs := 0
	s.pluginPlatform.testHooks = &platformTestHooks{guest: func(context.Context, string) error { runs++; return nil }}
	for range 2 {
		if err := s.installPluginRouteHelper(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if runs != 2 {
		t.Fatalf("the helper was checked %d times", runs)
	}
	for _, script := range []string{pluginRouteEnter, pluginRouteInside} {
		if !strings.Contains(script, `trap 'rm -f -- "$state" "$state.cwd"' EXIT`) {
			t.Fatal("a root-side step does not remove the snapshot on failure")
		}
	}
	if !strings.Contains(pluginRouteRun, "-name 'plugin-route.*' -user") || !strings.Contains(pluginRouteRun, "sudo -n true") {
		t.Fatal("run does not sweep stale snapshots or check sudo first")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	os.WriteFile(run, []byte(pluginRouteRun), 0o700)
	before, _ := filepath.Glob("/tmp/plugin-route.*")
	cmd := exec.Command("bash", run, "0123456789abcdef01234567", "--", "true")
	cmd.Env = append(os.Environ(), "PLUGIN_PLATFORM_TOKEN=must-not-stay")
	_ = cmd.Run()
	after, _ := filepath.Glob("/tmp/plugin-route.*")
	if len(after) > len(before) {
		t.Fatalf("a snapshot was left: %q", after)
	}
}
