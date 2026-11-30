package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sylvinus/agent-vm/internal/hostbridge"
	"github.com/sylvinus/agent-vm/internal/pluginplatform"
)

// Hosts outside the declaration: listed apart, ticked one by one, kept per
// credential, withdrawable one at a time, and logged.
func TestExtraHostsNeedTheUsersTick(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["api.other.com"]}}`)
	for _, bad := range []string{`["*.co.uk"]`, `["10.0.0.1"]`, `["localhost"]`, `["**.example.com"]`, `["http://example.com"]`} {
		if _, _, body := f.call(t, "POST", "/v1/secrets/request", `{"hosts":`+bad+`,"inject":{"type":"header","name":"Authorization"}}`, nil); errorCode(body) == "" {
			t.Errorf("%s accepted: %s", bad, body)
		}
	}
	body := `{"id":"k1","hosts":["api.other.com","example.com"],"inject":{"type":"header","name":"Authorization","prefix":"Bearer "}}`
	// Allowed without the extra host ticked: not saved.
	f.answer(platformAnswer{Allow: true, Value: testSecret})
	if _, _, reply := f.call(t, "POST", "/v1/secrets/request", body, nil); errorCode(reply) != pluginplatform.CodeHostNotAllowed {
		t.Fatalf("saved without the tick: %s", reply)
	}
	if asked := f.asked[len(f.asked)-1]; strings.Join(asked.ExtraHosts, ",") != "example.com" || strings.Join(asked.Hosts, ",") != "api.other.com,example.com" {
		t.Fatalf("window %+v", asked)
	}
	if data := f.s.readPluginCredentials(); data.find("mesh", "k1") != nil {
		t.Fatal("a credential was kept")
	}
	f.answer(platformAnswer{Allow: true, Value: testSecret, Accepted: []string{"example.com"}})
	if status, _, reply := f.call(t, "POST", "/v1/secrets/request", body, nil); status != 200 {
		t.Fatalf("ticked: %s", reply)
	}
	_, _, view := f.call(t, "GET", "/v1/credentials/k1", "", nil)
	if !strings.Contains(view, `"extra_hosts":["example.com"]`) {
		t.Fatalf("view %s", view)
	}
	if status, _, reply := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); status != 200 || !strings.Contains(reply, "Bearer [secret:mesh/k1]") {
		t.Fatalf("the approved host: %d %s", status, reply)
	}
	if count := f.s.extraHostCount("mesh"); count != 1 {
		t.Fatalf("count %d", count)
	}
	tools, _ := json.Marshal(f.s.hostToolsView())
	if !strings.Contains(string(tools), `"extra_hosts":1`) {
		t.Fatalf("the plugin page has no count: %s", tools)
	}
	// The agent cannot withdraw or approve; the user withdraws one host.
	unhost := pluginVaultInput{Action: "unhost", Handle: "mesh/k1", Host: "example.com"}
	if pluginVaultAgentActions[unhost.Action] {
		t.Fatal("the agent may withdraw hosts")
	}
	if _, err := f.s.mutatePluginVault(context.Background(), unhost); err != nil {
		t.Fatal(err)
	}
	if _, header, _ := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://example.com/", nil)); header.Get(pluginplatform.ErrorHeader) != pluginplatform.CodeHostNotAllowed {
		t.Fatal("a withdrawn host still works")
	}
	// (The test certificate covers example.com only, so the declared host
	// gets as far as connecting, past the host check.)
	if _, header, _ := f.call(t, "POST", "/v1/http", "", sendEnvelope("k1", "GET", "https://api.other.com/", nil)); header.Get(pluginplatform.ErrorHeader) == pluginplatform.CodeHostNotAllowed {
		t.Fatal("the declared host stopped working")
	}
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unhost", Handle: "mesh/k1", Host: "api.other.com"}); err == nil {
		t.Fatal("a declared host was withdrawn as an extra one")
	}
	log, _ := os.ReadFile(filepath.Join(f.s.profile, pluginVaultUsageFile))
	if !strings.Contains(string(log), `"action":"extra_host_approved","host":"example.com"`) || !strings.Contains(string(log), `"action":"extra_host_withdrawn","host":"example.com"`) {
		t.Fatalf("usage log %s", log)
	}
}

// The window keeps waiting until every extra host is ticked.
func TestPageAnswerNeedsEveryExtraHostTicked(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindHost, `{"secrets":{"hosts":["api.other.com"]}}`)
	f.s.pluginPlatform.testHooks.answer = nil
	done := make(chan error, 1)
	go func() {
		_, err := f.s.requestPluginSecret(context.Background(), "mesh", f.manifest, platformSecretInput{Hosts: []string{"example.com", "*.example.net"}, Inject: &pluginplatform.Inject{Type: "header", Name: "X-Key"}})
		done <- err
	}()
	var pending []platformRequest
	for len(pending) == 0 {
		pending = f.s.pendingPlatformRequests()
	}
	answer := pluginVaultInput{Action: "answer", Request: pending[0].ID, Allow: true, Value: "page-entered-value-1234", Accepted: []string{"example.com"}}
	if _, err := f.s.mutatePluginVault(context.Background(), answer); err == nil {
		t.Fatal("saved with one extra host unticked")
	}
	if len(f.s.pendingPlatformRequests()) != 1 {
		t.Fatal("the window closed on a refused answer")
	}
	answer.Accepted = []string{"example.com", "*.example.net"}
	if _, err := f.s.mutatePluginVault(context.Background(), answer); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A recipe sent with the request: its hosts and client id are shown and
// ticked, it refreshes like a declared one, and a changed one asks anew.
func TestInlineOAuthRecipe(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"]},"oauth":[{"id":"declared","title":"D","authorizeUrl":"https://example.com/a","tokenUrl":"https://example.com/t","clientId":"d","redirect":{"host":"localhost","port":0,"path":"/cb"}}]}`)
	refreshes := 0
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path == "/oauth/token" {
			if r.PostForm.Get("grant_type") == "refresh_token" {
				refreshes++
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "inline-access-token", "refresh_token": "inline-refresh-token", "expires_in": 1})
			return
		}
		w.Write([]byte("ok"))
	})
	f.s.pluginPlatform.testHooks.openURL = func(address string) error {
		u, _ := url.Parse(address)
		q := u.Query()
		go http.Get(strings.Replace(q.Get("redirect_uri"), "localhost", "127.0.0.1", 1) + "?code=c&state=" + url.QueryEscape(q.Get("state")))
		return nil
	}
	recipe := `{"id":"vendor","title":"Vendor","authorizeUrl":"https://example.com/oauth/authorize","tokenUrl":"https://example.com/oauth/token","clientId":"inline-client","redirect":{"host":"localhost","port":0,"path":"/cb"}}`
	for name, bad := range map[string]string{
		"declared id": `{"inline_recipe":` + strings.Replace(recipe, `"vendor"`, `"declared"`, 1) + `,"hosts":["example.com"]}`,
		"http token":  `{"inline_recipe":` + strings.Replace(recipe, "https://example.com/oauth/token", "http://example.com/oauth/token", 1) + `,"hosts":["example.com"]}`,
		"id mismatch": `{"recipe":"other","inline_recipe":` + recipe + `,"hosts":["example.com"]}`,
	} {
		if status, _, body := f.call(t, "POST", "/v1/oauth/login", bad, nil); status == 200 {
			t.Errorf("%s accepted: %s", name, body)
		}
	}
	login := `{"id":"sub","inline_recipe":` + recipe + `,"hosts":["example.com"]}`
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", login, nil); errorCode(body) != pluginplatform.CodeHostNotAllowed {
		t.Fatalf("signed in without the vendor hosts ticked: %s", body)
	}
	asked := f.asked[len(f.asked)-1]
	if !asked.VendorOutside || asked.ClientID != "inline-client" || !asked.FirstLogin {
		t.Fatalf("window %+v", asked)
	}
	f.answer(platformAnswer{Allow: true, Accepted: []string{"example.com"}})
	if status, _, body := f.call(t, "POST", "/v1/oauth/login", login, nil); status != 200 {
		t.Fatalf("login: %s", body)
	}
	// Expires within a second: the next use refreshes with the stored recipe.
	if status, _, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("sub", "GET", "https://example.com/v1", nil)); status != 200 || refreshes != 1 {
		t.Fatalf("refresh with the inline recipe: %d %s (%d)", status, body, refreshes)
	}
	// Signing in again with the same recipe: known now; with a changed one:
	// asked as new.
	f.answer(platformAnswer{Allow: true, Accepted: []string{"example.com"}})
	f.call(t, "POST", "/v1/oauth/login", `{"id":"sub","recipe":"vendor"}`, nil)
	if f.asked[len(f.asked)-1].FirstLogin {
		t.Fatal("the same recipe was shown as new")
	}
	f.answer(platformAnswer{Allow: true, Accepted: []string{"example.com"}})
	f.call(t, "POST", "/v1/oauth/login", `{"id":"sub","inline_recipe":`+strings.Replace(recipe, "inline-client", "changed-client", 1)+`}`, nil)
	if last := f.asked[len(f.asked)-1]; !last.FirstLogin || last.ClientID != "changed-client" {
		t.Fatalf("a changed recipe was not asked as new: %+v", last)
	}
}

// The migration leaves plugin-secrets.json byte for byte, readable the way
// 0.2.4 reads it; the page removes it on the user's word only.
func TestMigrationKeepsTheOldFileForADowngrade(t *testing.T) {
	s := testServer(t)
	legacy := filepath.Join(s.profile, pluginSecretsFile)
	aead, _ := s.account.pluginAEAD(pluginSecretsDomain)
	plain, _ := json.Marshal(map[string]map[string]string{"notes": {"token": "legacy-token-value"}})
	nonce := make([]byte, aead.NonceSize())
	if err := writePrivate(legacy, vaultEnvelope{1, nonce, aead.Seal(nil, nonce, plain, []byte(pluginSecretsDomain))}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(legacy)
	if err := s.removeLegacyPluginSecrets(); err == nil {
		t.Fatal("the old file could be removed before the vault took it over")
	}
	if err := s.account.withPluginSecrets(true, func(all map[string]map[string]string) error {
		all["notes"]["token"] = "rotated-after-upgrade"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(legacy)
	if err != nil || string(after) != string(before) {
		t.Fatal("the migration changed the old file")
	}
	// What 0.2.4 reads: the value from before the upgrade.
	if old, err := openLegacyPluginSecrets(legacy, aead); err != nil || old["notes"]["token"] != "legacy-token-value" {
		t.Fatalf("the old file no longer opens as 0.2.4 opens it: %v %v", old, err)
	}
	// The vault keeps the new value and never goes back to the old file.
	var got string
	_ = s.account.withPluginSecrets(false, func(all map[string]map[string]string) error { got = all["notes"]["token"]; return nil })
	if got != "rotated-after-upgrade" {
		t.Fatalf("the vault reads %q", got)
	}
	req := httptest.NewRequest("POST", "/api/plugin-vault", strings.NewReader(`{"action":"remove_legacy"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	w := httptest.NewRecorder()
	s.pluginVaultMutation(w, req)
	if w.Code != http.StatusForbidden || !s.legacyPluginSecretsExist() {
		t.Fatal("the agent removed the old file")
	}
	w = httptest.NewRecorder()
	s.pluginVaultList(w, httptest.NewRequest("GET", "/api/plugin-vault", nil))
	if !strings.Contains(w.Body.String(), `"legacy_file":true`) {
		t.Fatal("the page does not offer the cleanup")
	}
	if _, err := s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "remove_legacy"}); err != nil {
		t.Fatal(err)
	}
	if s.legacyPluginSecretsExist() {
		t.Fatal("the old file is still there")
	}
}
