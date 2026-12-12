package mobilelink

import (
	"net/url"
	"testing"
)

func TestConversationWireRoute(t *testing.T) {
	const path = "/api/mobile/conversations/sample/default/thread~1~2"
	for _, suffix := range []string{"", "?known=token%3A1", "/send", "/stop", "/respond", "/terminal", "/handoff", "/metadata", "/archive", "/restore"} {
		method := "POST"
		if suffix == "" || suffix[0] == '?' {
			method = "GET"
		}
		u, err := url.Parse(path + suffix)
		if err != nil || !phoneAllowed(method, u) || !allowed(method, u) {
			t.Errorf("invalid mobile conversation route %q", u)
		}
	}
	for _, suffix := range []string{"%3A1", "/other", "/../send", "%2Fsend"} {
		u, _ := url.Parse(path + suffix)
		if allowed("GET", u) || allowed("POST", u) {
			t.Errorf("unexpected conversation route %q", u)
		}
	}
}
