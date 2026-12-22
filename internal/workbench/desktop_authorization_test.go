package workbench

import (
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestDesktopImportOwner(t *testing.T) {
	id, instance, code := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	a := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: instance, ProfileID: code}
	if desktopImportOwner(instance, a, "start", false) != id {
		t.Fatal("managed display lost its account")
	}
	for _, tc := range []struct {
		instance, action string
		standalone       bool
	}{{instance, "browser", false}, {instance, "start", true}, {instance, "delete", false}, {id, "start", false}, {"default", "start", false}} {
		if desktopImportOwner(tc.instance, a, tc.action, tc.standalone) != "none" {
			t.Fatalf("unexpected import permission for %+v", tc)
		}
	}
	for _, alter := range []func(*claudeAccount){
		func(a *claudeAccount) { a.Source = "default" },
		func(a *claudeAccount) { a.ID = "default" },
		func(a *claudeAccount) { a.ProfileID = "default" },
		func(a *claudeAccount) { a.BrowserProfile = false },
		func(a *claudeAccount) { a.CodeUnlinked = true; a.ProfileID = "" },
		func(a *claudeAccount) { a.DesktopStatus = "identity_conflict" },
		func(a *claudeAccount) { a.DesktopDedicatedNetwork = true },
		func(a *claudeAccount) { a.ProxyNodeID = strings.Repeat("d", 24) },
	} {
		other := a
		alter(&other)
		if desktopImportOwner(instance, other, "start", false) != "none" {
			t.Fatal("invalid profile could consume an import")
		}
	}
	if strings.Contains(cage.AccountBrowserSupportScript(), "desktop-auth-import.py") {
		t.Fatal("browser provisioning should not install Desktop authorization support")
	}
}
