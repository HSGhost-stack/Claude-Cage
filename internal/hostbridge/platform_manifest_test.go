package hostbridge

import (
	"slices"
	"strings"
	"testing"
)

func platformManifest(engine, platform string) string {
	return `{"name":"mesh","version":"1.0.0","description":"Calls models.","engines":{"cage":"` + engine + `"},"kind":"guest","permissions":[],
  "contributes":{"mcpServers":[{"id":"mesh","command":["python3","server.py"]}],"platform":` + platform + `}}`
}

func TestPlatformDeclaration(t *testing.T) {
	m, err := parseManifest([]byte(platformManifest(">=0.2.5", `{"secrets":{"hosts":["fal.run","*.fal.run"],"release":true},"egress":true}`)))
	if err != nil {
		t.Fatal(err)
	}
	p := m.PlatformOf()
	if p == nil || !p.Egress || !p.Secrets.Release || len(p.SecretHosts()) != 2 {
		t.Fatalf("%+v", p)
	}
	if !slices.Equal(m.PlatformShape(), []string{"egress=true", "release=true", "host=fal.run", "host=*.fal.run"}) {
		t.Fatalf("shape %q", m.PlatformShape())
	}
	if m.requiredEngineFloor() != platformSince {
		t.Fatal("platform does not raise the engine floor")
	}
	for name, c := range map[string][2]string{
		"old engine":     {">=0.2.4", `{"egress":true}`},
		"empty":          {">=0.2.5", `{}`},
		"no hosts":       {">=0.2.5", `{"secrets":{"hosts":[]}}`},
		"ip host":        {">=0.2.5", `{"secrets":{"hosts":["10.0.0.1"]}}`},
		"localhost":      {">=0.2.5", `{"secrets":{"hosts":["localhost"]}}`},
		"unknown field":  {">=0.2.5", `{"egress":true,"nodes":true}`},
		"repeated hosts": {">=0.2.5", `{"secrets":{"hosts":["a.com","a.com"]}}`},
	} {
		if _, err := parseManifest([]byte(platformManifest(c[0], c[1]))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	proxy := `{"name":"local-tool","version":"1.0.0","description":"Forwards.","engines":{"cage":">=0.2.5"},"kind":"host","permissions":[],
  "contributes":{"mcpServers":[{"id":"local-tool","proxy":{"host":"127.0.0.1","port":8080}}],"platform":{"egress":true}}}`
	if _, err := parseManifest([]byte(proxy)); err == nil || !strings.Contains(err.Error(), "platform") {
		t.Fatalf("a proxy plugin may declare platform: %v", err)
	}
}

func TestPlatformOAuthRecipes(t *testing.T) {
	recipe := `{"id":"vendor","title":"Vendor","authorizeUrl":"https://auth.vendor.com/oauth/authorize","tokenUrl":"https://auth.vendor.com/oauth/token",
	  "clientId":"app_123","scopes":["openid","offline_access"],"redirect":{"host":"localhost","port":1455,"path":"/auth/callback"},"authorizeParams":{"prompt":"login"}}`
	m, err := parseManifest([]byte(platformManifest(">=0.2.5", `{"secrets":{"hosts":["api.vendor.com"]},"oauth":[`+recipe+`]}`)))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := m.PlatformOf().OAuthRecipe("vendor")
	if !ok || !got.UsesPKCE() || got.Redirect.Port != 1455 {
		t.Fatalf("%+v", got)
	}
	if len(m.PlatformShape()) != 4 || !strings.HasPrefix(m.PlatformShape()[1], "oauth=") {
		t.Fatalf("a recipe is not part of the reviewed shape: %q", m.PlatformShape())
	}
	bad := map[string]string{
		"no secrets":      `{"egress":true,"oauth":[` + recipe + `]}`,
		"http token url":  `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, "https://auth.vendor.com/oauth/token", "http://auth.vendor.com/oauth/token", 1) + `]}`,
		"remote redirect": `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, `"host":"localhost"`, `"host":"evil.com"`, 1) + `]}`,
		"low port":        `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, "1455", "80", 1) + `]}`,
		"reserved param":  `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, `"prompt":"login"`, `"redirect_uri":"https://evil.com/"`, 1) + `]}`,
		"repeated id":     `{"secrets":{"hosts":["a.com"]},"oauth":[` + recipe + `,` + recipe + `]}`,
		"spaced scope":    `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, `"openid"`, `"a b"`, 1) + `]}`,
		"pkce off":        `{"secrets":{"hosts":["a.com"]},"oauth":[` + strings.Replace(recipe, `"clientId":"app_123"`, `"clientId":"app_123","pkce":false`, 1) + `]}`,
	}
	for name, platform := range bad {
		if _, err := parseManifest([]byte(platformManifest(">=0.2.5", platform))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
