package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

const browserPlatform = `{"secrets":{"hosts":["example.com"]},"egress":true,"oauth":[{"id":"vendor","title":"Vendor","authorizeUrl":"https://example.com/oauth/authorize",
  "tokenUrl":"https://example.com/oauth/token","clientId":"app","redirect":{"host":"localhost","port":0,"path":"/cb"}}]}`

// A node-bound sign-in happens wholly in the credential's namespace: the
// browser, the callback listener and the token exchange use its route.
func TestBoundSignInStaysInTheCredentialsNamespace(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "bound-access-token", "refresh_token": "bound-refresh-token", "expires_in": 3600})
	})
	f.complete = func(address string) (oauthCallback, bool) {
		u, _ := url.Parse(address)
		return oauthCallback{Code: "c", State: u.Query().Get("state")}, true
	}
	f.answer(platformAnswer{Allow: true})
	if status, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub","hosts":["example.com"],"node":"`+testNodeA+`"}`, nil); status != 200 {
		t.Fatalf("login: %s", body)
	}
	route := pluginRouteID("mesh", "sub")
	if last := f.browsers[len(f.browsers)-1]; last["route"] != route || last["key"] != f.profileKey("sub") {
		t.Fatalf("browser %v", last)
	}
	if f.callbackRoutes[len(f.callbackRoutes)-1] != route || !slices.Contains(f.networks, route+"@"+testNodeA) {
		t.Fatalf("callback %q networks %q", f.callbackRoutes, f.networks)
	}
	if !slices.Contains(f.routes, testNodeA) {
		t.Fatalf("the code was exchanged another way: %q", f.routes)
	}
	// Without namespaces a bound credential does not sign in at all.
	f.s.pluginPlatform.testHooks.noNetns = true
	before := len(f.browsers)
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub"}`, nil); errorCode(body) != pluginplatform.CodeNotSupported || len(f.browsers) != before {
		t.Fatalf("signed in without the namespace: %s", body)
	}
	// One that follows the environment still does.
	f.answer(platformAnswer{Allow: true})
	if status, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"open","hosts":["example.com"]}`, nil); status != 200 {
		t.Fatalf("an environment sign-in without namespaces: %s", body)
	}
}

// Official programs open their sign-in pages in the credential's browser:
// declared hosts at once, others once allowed, local pages always.
func TestCredentialBrowserOpensOnlyAllowedPages(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	f.call(t, "PUT", "/v1/credentials/cli", `{"label":"CLI"}`, nil)
	open := func(address string) string {
		_, _, body := f.call(t, "POST", "/v1/credentials/cli/browser", `{"url":"`+address+`"}`, nil)
		return body
	}
	if body := open("https://example.com/login"); !strings.Contains(body, `"opened":true`) {
		t.Fatalf("declared host: %s", body)
	}
	asks := len(f.asked)
	// Following the environment, a local page would be the environment's own
	// services: refused.
	if body := open("http://localhost:54545/start"); errorCode(body) != pluginplatform.CodeURLNotAllowed {
		t.Fatalf("an environment credential opened a local page: %s", body)
	}
	for _, bad := range []string{"http://example.com/", "file:///etc/passwd", "https://10.0.0.1/", "http://localhost/", "https://u:p@example.com/"} {
		if body := open(bad); errorCode(body) == "" {
			t.Errorf("%s opened: %s", bad, body)
		}
	}
	// An undeclared host: ticked in the window, then remembered for the plugin.
	f.answer(platformAnswer{Allow: true})
	if body := open("https://claude.ai/oauth/authorize"); errorCode(body) != pluginplatform.CodeHostNotAllowed {
		t.Fatalf("opened without the tick: %s", body)
	}
	if asked := f.asked[len(f.asked)-1]; asked.Kind != platformRequestWeb || strings.Join(asked.ExtraHosts, ",") != "claude.ai" {
		t.Fatalf("window %+v", asked)
	}
	f.answer(platformAnswer{Allow: true, Accepted: []string{"claude.ai"}})
	if body := open("https://claude.ai/oauth/authorize"); !strings.Contains(body, `"opened":true`) {
		t.Fatalf("ticked: %s", body)
	}
	asks = len(f.asked)
	if body := open("https://claude.ai/other"); !strings.Contains(body, `"opened":true`) || len(f.asked) != asks {
		t.Fatalf("an allowed host asked again: %s", body)
	}
	// Another port of the same host is another approval.
	f.answer(platformAnswer{Allow: true})
	if body := open("https://claude.ai:8443/"); errorCode(body) != pluginplatform.CodeHostNotAllowed || strings.Join(f.asked[len(f.asked)-1].ExtraHosts, ",") != "claude.ai:8443" {
		t.Fatalf("another port was taken as allowed: %s", body)
	}
	// Bound to a node: opened through its route; without namespaces, not at all.
	f.answer(platformAnswer{Allow: true})
	f.call(t, "PUT", "/v1/credentials/cli/node", `{"node":"`+testNodeA+`"}`, nil)
	open("https://example.com/login")
	if last := f.browsers[len(f.browsers)-1]; last["route"] != pluginRouteID("mesh", "cli") {
		t.Fatalf("bound browser %v", last)
	}
	// Bound, a local page is the program's own inside the namespace.
	asks = len(f.asked)
	if body := open("http://localhost:54545/start"); !strings.Contains(body, `"opened":true`) || len(f.asked) != asks {
		t.Fatalf("a bound credential's local page: %s", body)
	}
	f.s.pluginPlatform.testHooks.noNetns = true
	before := len(f.browsers)
	if body := open("https://example.com/login"); errorCode(body) != pluginplatform.CodeNotSupported || len(f.browsers) != before {
		t.Fatalf("a bound credential's page opened another way: %s", body)
	}
	// The user withdraws the host.
	f.s.pluginPlatform.testHooks.noNetns = false
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unbrowse", Plugin: "mesh", Host: "claude.ai"}); err != nil {
		t.Fatal(err)
	}
	f.answer(platformAnswer{Allow: false})
	if body := open("https://claude.ai/oauth/authorize"); errorCode(body) != pluginplatform.CodeUserDenied {
		t.Fatalf("a withdrawn host opened: %s", body)
	}
}

// Revoking or uninstalling forgets the credential's browser profile; one
// that cannot be forgotten now is before the next page opens.
func TestCredentialProfilesAreForgotten(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	f.call(t, "PUT", "/v1/credentials/a", `{}`, nil)
	f.call(t, "PUT", "/v1/credentials/b", `{}`, nil)
	f.call(t, "PUT", "/v1/credentials/c", `{}`, nil)
	keyA, keyB, keyC := f.profileKey("a"), f.profileKey("b"), f.profileKey("c")
	if keyA == keyB || keyA == "" {
		t.Fatal("profiles are not per credential")
	}
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "revoke", Handle: "mesh/a"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.forgotten, keyA) {
		t.Fatalf("forgotten %q", f.forgotten)
	}
	failing := true
	f.s.pluginPlatform.testHooks.forget = func(key string) error {
		if failing {
			return errors.New("not running")
		}
		f.forgotten = append(f.forgotten, key)
		return nil
	}
	f.call(t, "DELETE", "/v1/credentials/b", "", nil)
	if data := f.s.readPluginCredentials(); !slices.Contains(data.StaleProfiles, keyB) {
		t.Fatal("a profile that could not be forgotten was not noted")
	}
	failing = false
	f.call(t, "POST", "/v1/credentials/c/browser", `{"url":"https://example.com/"}`, nil)
	if data := f.s.readPluginCredentials(); len(data.StaleProfiles) != 0 || !slices.Contains(f.forgotten, keyB) {
		t.Fatalf("the noted profile was not forgotten before the next page: %q", data.StaleProfiles)
	}
	f.s.forgetPluginCredentials("mesh")
	if !slices.Contains(f.forgotten, keyC) {
		t.Fatal("uninstall kept a profile")
	}
	// The same ids made again get new profiles.
	f2 := newPlatformFixture(t, hostbridge.KindGuest, browserPlatform)
	f2.call(t, "PUT", "/v1/credentials/c", `{}`, nil)
	if f2.profileKey("c") == keyC {
		t.Fatal("a credential made again under the same id reuses the old profile")
	}
}
