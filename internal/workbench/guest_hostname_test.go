package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuestHostnameScriptIsNeutral(t *testing.T) {
	lower := strings.ToLower(guestHostnameScript)
	for _, forbidden := range []string{"claude-cage", "cage", "guest", "vm"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("guest_hostname.py must not contain %q", forbidden)
		}
	}
	for _, want := range []string{"/var/lib/misc/hostname-change.json", "/run/lock/hostname-change.lock"} {
		if !strings.Contains(guestHostnameScript, want) {
			t.Fatalf("guest_hostname.py missing neutral path %q", want)
		}
	}
}

func TestCanManageGuestHostnameCrossPlatform(t *testing.T) {
	s := testServer(t)
	localReq := httptest.NewRequest(http.MethodPost, "/api/environment/device-reset/hostname", nil)
	localReq.Header.Set(connectionHeader, "local")
	if !s.canManageGuestHostname(localReq) {
		t.Fatal("expected local Lima VM storage to allow hostname management on all host platforms")
	}

	proxiedReq := httptest.NewRequest(http.MethodPost, "/api/environment/device-reset/hostname", nil)
	if s.canManageGuestHostname(proxiedReq) {
		t.Fatal("expected request without local connection header to be rejected")
	}

	remoteReq := httptest.NewRequest(http.MethodPost, "/api/environment/device-reset/hostname", nil)
	remoteReq.Header.Set(connectionHeader, "remote-1")
	if s.canManageGuestHostname(remoteReq) {
		t.Fatal("expected remote connection to be rejected")
	}

	s.clientOnly = true
	if s.canManageGuestHostname(localReq) {
		t.Fatal("expected client-only server without local VM storage to be rejected")
	}
}

func TestGuestHostnameHandlerValidation(t *testing.T) {
	s := testServer(t)

	// Requests without the local connection header must be forbidden.
	w := desktopRequestForTest(s, http.MethodPost, "/api/environment/device-reset/hostname", []byte(`{"hostname":"my-pc","expected_hostname":"old-pc"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing local header status=%d want=%d", w.Code, http.StatusForbidden)
	}

	localDesktopPost := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, s.origin+"/api/environment/device-reset/hostname", strings.NewReader(body))
		req.Header.Set("Origin", s.origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(connectionHeader, "local")
		req.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		req.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
		rec := httptest.NewRecorder()
		s.handler().ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		name string
		body string
		want int
	}{
		{"empty body", `{}`, http.StatusBadRequest},
		{"recover with hostname", `{"recover":true,"hostname":"my-pc","expected_hostname":"old-pc"}`, http.StatusBadRequest},
		{"missing expected", `{"hostname":"my-pc"}`, http.StatusBadRequest},
		{"invalid hostname", `{"hostname":"123-bad","expected_hostname":"old-pc"}`, http.StatusBadRequest},
		{"unknown field", `{"hostname":"my-pc","expected_hostname":"old-pc","extra":1}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := localDesktopPost(tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
