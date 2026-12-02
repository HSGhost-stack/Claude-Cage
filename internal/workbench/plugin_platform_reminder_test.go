package workbench

import (
	"context"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// A value handed out is remembered as such until the user replaces it
// through a window that reminds them; its provider's console opens in the
// user's own browser.
func TestReleasedValuesAreRemindedOf(t *testing.T) {
	f := newPlatformFixture(t, hostbridge.KindGuest, `{"secrets":{"hosts":["example.com"],"release":true}}`)
	for _, bad := range []string{"http://console.example.com/", "https://u:p@console.example.com/", "https://10.0.0.1/", "https://localhost/"} {
		if _, _, body := f.call(t, "POST", "/v1/secrets/request", `{"id":"x","hosts":["example.com"],"inject":{"type":"header","name":"A"},"console_url":"`+bad+`"}`, nil); errorCode(body) != pluginplatform.CodeBadRequest {
			t.Errorf("console %s accepted: %s", bad, body)
		}
	}
	f.addSecret(t, `{"id":"k1","hosts":["example.com"],"inject":{"type":"header","name":"A"},"console_url":"https://console.vendor.com/keys"}`)
	_, _, view := f.call(t, "GET", "/v1/credentials/k1", "", nil)
	if !strings.Contains(view, `"ever_released":false`) || !strings.Contains(view, `"console_url":"https://console.vendor.com/keys"`) {
		t.Fatalf("view %s", view)
	}
	// Never handed out: the rotation window has no reminder.
	f.answer(platformAnswer{Allow: true, Value: "second-value-12345"})
	f.call(t, "POST", "/v1/secrets/request", `{"id":"k1"}`, nil)
	if asked := f.asked[len(f.asked)-1]; asked.EverReleased {
		t.Fatal("a value never handed out was reminded of")
	}
	// Handed out once, and the release withdrawn: still remembered.
	f.answer(platformAnswer{Allow: true})
	f.call(t, "POST", "/v1/secrets/k1/release", "{}", nil)
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "unrelease", Handle: "mesh/k1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, view := f.call(t, "GET", "/v1/credentials/k1", "", nil); !strings.Contains(view, `"ever_released":true`) || !strings.Contains(view, `"released":false`) {
		t.Fatalf("withdrawing the release forgot it was handed out: %s", view)
	}
	// The plugin asks to rotate: the window reminds, with the console.
	f.answer(platformAnswer{Allow: true, Value: "third-value-123456"})
	f.call(t, "POST", "/v1/secrets/request", `{"id":"k1"}`, nil)
	asked := f.asked[len(f.asked)-1]
	if !asked.EverReleased || asked.ConsoleURL != "https://console.vendor.com/keys" || !asked.GuestVisible {
		t.Fatalf("rotation window %+v", asked)
	}
	// The new value starts afresh.
	if _, _, view := f.call(t, "GET", "/v1/credentials/k1", "", nil); !strings.Contains(view, `"ever_released":false`) {
		t.Fatalf("the new value inherited the reminder: %s", view)
	}
	// The user rotates on the page after a release: cleared too.
	f.answer(platformAnswer{Allow: true})
	f.call(t, "POST", "/v1/secrets/k1/release", "{}", nil)
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "rotate", Handle: "mesh/k1", Value: "fourth-value-12345"}); err != nil {
		t.Fatal(err)
	}
	if _, _, view := f.call(t, "GET", "/v1/credentials/k1", "", nil); !strings.Contains(view, `"ever_released":false`) {
		t.Fatalf("a page rotation kept the reminder: %s", view)
	}
	// The console opens in the user's own browser, on the user's word only.
	var opened []string
	f.s.pluginPlatform.testHooks.openURL = func(address string) error { opened = append(opened, address); return nil }
	if _, err := f.s.mutatePluginVault(context.Background(), pluginVaultInput{Action: "open_console", Handle: "mesh/k1"}); err != nil || len(opened) != 1 || opened[0] != "https://console.vendor.com/keys" {
		t.Fatalf("console: %v %q", err, opened)
	}
	if pluginVaultAgentActions["open_console"] {
		t.Fatal("the agent may open the console")
	}
	// A refresh does not count as the user replacing a handed-out token.
	_ = f.s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		data.Credentials = append(data.Credentials, pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth, EverReleased: true, ProfileSalt: "s"})
		return nil
	})
	if err := f.s.storeOAuthTokens(pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth}, oauthTokenReply{AccessToken: "refreshed-token-123"}, "", true); err != nil {
		t.Fatal(err)
	}
	if data := f.s.readPluginCredentials(); !data.find("mesh", "sub").EverReleased {
		t.Fatal("a refresh cleared the reminder")
	}
	if err := f.s.storeOAuthTokens(pluginCredential{Plugin: "mesh", ID: "sub", Kind: credentialOAuth}, oauthTokenReply{AccessToken: "signed-in-again-123"}, "vendor@x", true); err != nil {
		t.Fatal(err)
	}
	if data := f.s.readPluginCredentials(); data.find("mesh", "sub").EverReleased {
		t.Fatal("signing in again kept the reminder")
	}
}
