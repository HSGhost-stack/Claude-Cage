package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

const oauthPlatform = `{"secrets":{"hosts":["example.com"],"release":true},"oauth":[{"id":"vendor","title":"Vendor","authorizeUrl":"https://example.com/oauth/authorize",
  "tokenUrl":"https://example.com/oauth/token","clientId":"app_123","scopes":["openid","offline_access"],"redirect":{"host":"localhost","port":1455,"path":"/auth/callback"},"authorizeParams":{"prompt":"login"}}]}`

func TestOAuthSignInRefreshAndRelogin(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, oauthPlatform)
	var mu sync.Mutex
	access, refresh, refuseRefresh := "access-token-0001", "refresh-token-0001", false
	var grants []url.Values
	f.custom = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oauth/token":
			r.ParseForm()
			grants = append(grants, r.PostForm)
			switch r.PostForm.Get("grant_type") {
			case "authorization_code":
				if r.PostForm.Get("code") != "the-code" || r.PostForm.Get("code_verifier") == "" || r.PostForm.Get("client_id") != "app_123" {
					http.Error(w, `{"error":"invalid_grant"}`, 400)
					return
				}
			case "refresh_token":
				if refuseRefresh || r.PostForm.Get("refresh_token") != refresh {
					http.Error(w, `{"error":"invalid_grant"}`, 400)
					return
				}
				access, refresh = "access-token-0002", "refresh-token-0002"
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 3600, "token_type": "Bearer"})
		default:
			if r.Header.Get("Authorization") != "Bearer access-token-0002" {
				http.Error(w, "expired "+r.Header.Get("Authorization"), 401)
				return
			}
			body, _ := io.ReadAll(r.Body)
			io.WriteString(w, "ok body="+string(body)+" auth="+r.Header.Get("Authorization"))
		}
	})
	var opened []string
	forge := true
	f.complete = func(address string) (oauthCallback, bool) {
		opened = append(opened, address)
		u, _ := url.Parse(address)
		q := u.Query()
		if q.Get("client_id") != "app_123" || q.Get("code_challenge_method") != "S256" || q.Get("prompt") != "login" || q.Get("scope") != "openid offline_access" {
			t.Errorf("authorize url %s", address)
		}
		if redirect := q.Get("redirect_uri"); redirect != "http://localhost:1455/auth/callback" {
			t.Errorf("redirect %s", redirect)
		}
		// A callback with another state is refused on this computer too.
		if forge {
			return oauthCallback{Code: "forged", State: "wrong"}, true
		}
		return oauthCallback{Code: "the-code", State: q.Get("state")}, true
	}
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub-1","label":"Subscription","hosts":["example.com"]}`, nil); errorCode(body) != pluginplatform.CodeUserDenied {
		t.Fatalf("a callback with another state was used: %s", body)
	}
	forge = false
	f.answer(platformAnswer{Allow: true})
	status, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub-1","label":"Subscription","hosts":["example.com"]}`, nil)
	if status != 200 || !strings.Contains(body, `"handle":"mesh/sub-1"`) || len(opened) != 2 {
		t.Fatalf("login: %d %s", status, body)
	}
	// In the credential's own profile, without a route: it follows the
	// environment egress.
	last := f.browsers[len(f.browsers)-1]
	if last["key"] != f.profileKey("sub-1") || last["key"] == pluginRouteID("mesh", "sub-1") || last["route"] != nil || f.callbackRoutes[len(f.callbackRoutes)-1] != "" {
		t.Fatalf("browser %v routes %q", last, f.callbackRoutes)
	}
	asked := f.asked[len(f.asked)-1]
	if asked.Kind != platformRequestOAuth || !asked.FirstLogin || asked.Recipe != "Vendor" || strings.Join(asked.VendorHosts, ",") != "example.com" {
		t.Fatalf("window %+v", asked)
	}
	_, _, view := f.call(t, "GET", "/v1/credentials/sub-1", "", nil)
	if !strings.Contains(view, `"kind":"oauth"`) || !strings.Contains(view, `"recipe":"vendor"`) || !strings.Contains(view, `"expires":`) || strings.Contains(view, "token-0001") {
		t.Fatalf("view %s", view)
	}
	meta, _ := os.ReadFile(filepath.Join(f.s.profile, pluginCredentialsFile))
	if strings.Contains(string(meta), "refresh-token") || strings.Contains(string(meta), "access-token") {
		t.Fatal("tokens in the metadata")
	}
	// The provider refuses the first token: refreshed and sent again, body
	// and all.
	status, header, body := f.call(t, "POST", "/v1/http", `{"q":1}`, sendEnvelope("sub-1", "POST", "https://example.com/v1/run", map[string]string{"Content-Type": "application/json"}))
	if status != 200 || header.Get(pluginplatform.UpstreamHeader) != "1" || body != `ok body={"q":1} auth=Bearer [secret:mesh/sub-1]` {
		t.Fatalf("retry: %d %s", status, body)
	}
	if last := grants[len(grants)-1]; last.Get("grant_type") != "refresh_token" || last.Get("refresh_token") != "refresh-token-0001" {
		t.Fatalf("refresh grant %v", last)
	}
	// Release gives the access token, never the refresh token, which is
	// redacted from plugin output too.
	f.answer(platformAnswer{Allow: true})
	if _, _, body := f.call(t, "POST", "/v1/secrets/sub-1/release", "{}", nil); !strings.Contains(body, "access-token-0002") || strings.Contains(body, "refresh") {
		t.Fatalf("release %s", body)
	}
	if got := f.s.redactPluginOutput("leaked refresh-token-0002"); got != "leaked [secret:mesh/sub-1#refresh]" {
		t.Fatalf("redaction %q", got)
	}
	// Refreshing fails: the plugin is told to sign in again.
	mu.Lock()
	access, refuseRefresh = "access-token-0003", true
	mu.Unlock()
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		_ = f.s.account.withPluginVault(true, func(values *pluginVaultValues) error { values.Secrets["mesh/sub-1"] = "stale-access-token"; return nil })
		return nil
	})
	if _, header, body := f.call(t, "POST", "/v1/http", "", sendEnvelope("sub-1", "GET", "https://example.com/v1/run", nil)); header.Get(pluginplatform.ErrorHeader) != codeReloginRequired {
		t.Fatalf("failed refresh: %s", body)
	}
	if _, _, view := f.call(t, "GET", "/v1/credentials/sub-1", "", nil); !strings.Contains(view, `"relogin":true`) {
		t.Fatalf("not marked: %s", view)
	}
	// Signing in again keeps hosts and rule, and asks without first_login.
	mu.Lock()
	access, refresh, refuseRefresh = "access-token-0002", "refresh-token-0009", false
	mu.Unlock()
	f.answer(platformAnswer{Allow: true})
	if status, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub-1","hosts":["other.example.com"]}`, nil); status == 200 {
		t.Fatalf("re-login changed hosts: %s", body)
	}
	if status, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","id":"sub-1"}`, nil); status != 200 || !strings.Contains(body, `"created":false`) {
		t.Fatalf("re-login: %d %s", status, body)
	}
	if f.asked[len(f.asked)-1].FirstLogin {
		t.Fatal("an approved recipe was shown as new")
	}
	if _, _, view := f.call(t, "GET", "/v1/credentials/sub-1", "", nil); strings.Contains(view, `"relogin":true`) {
		t.Fatalf("still marked after re-login: %s", view)
	}
	// Cancelled in the window: nothing opens.
	before := len(opened)
	f.answer(platformAnswer{Allow: false})
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"vendor","hosts":["example.com"]}`, nil); errorCode(body) != pluginplatform.CodeUserCancelled || len(opened) != before {
		t.Fatalf("cancel: %s", body)
	}
	if _, _, body := f.call(t, "POST", "/v1/oauth/login", `{"recipe":"nope"}`, nil); errorCode(body) != pluginplatform.CodeNotFound {
		t.Fatalf("unknown recipe: %s", body)
	}
}
