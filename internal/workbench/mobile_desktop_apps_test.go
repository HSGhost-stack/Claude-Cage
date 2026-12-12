package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/relay"
	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
	"github.com/google/uuid"
)

func TestPhoneDesktopAppInputValidation(t *testing.T) {
	open := phoneSurfaceInput{Width: 390, Height: 640}
	for _, c := range []struct {
		app, account string
		surface      phoneSurface
		op           string
		want         bool
	}{
		{"", "", phoneDesktop, "open", true},
		{"codex", "", phoneDesktop, "open", true},
		{"antigravity", "0123456789abcdef01234567", phoneDesktop, "open", true},
		{"claude", "", phoneDesktop, "open", true},
		// An account alone names no application.
		{"", "0123456789abcdef01234567", phoneDesktop, "open", false},
		{"Codex", "", phoneDesktop, "open", false},
		{"../codex", "", phoneDesktop, "open", false},
		{"codex", "default", phoneDesktop, "open", false},
		{strings.Repeat("a", 65), "", phoneDesktop, "open", false},
		// Only a desktop open chooses the window.
		{"codex", "", phoneBrowser, "open", false},
		{"codex", "", phoneDesktop, "frame", false},
		{"codex", "", phoneDesktop, "close", false},
	} {
		in := open
		in.App, in.Account = c.app, c.account
		if got := in.valid(c.surface, c.op); got != c.want {
			t.Errorf("valid(%q, %q, %s %s) = %v, want %v", c.app, c.account, c.surface, c.op, got, c.want)
		}
	}
	action := phoneSurfaceInput{Type: "tap", Document: "d", X: new(float64), Y: new(float64), App: "codex"}
	if action.valid(phoneDesktop, "action") {
		t.Fatal("an action may not change the application")
	}
}

func TestResolvePhoneDesktopApp(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex 桌面版")
	app, status, message := s.resolvePhoneDesktopApp("codex", "")
	if status != 0 || app.instance != desktopAppInstance("codex-app", "codex") || app.title != "Codex 桌面版" {
		t.Fatalf("codex: %+v %d %q", app, status, message)
	}
	for _, name := range []string{"", "claude"} {
		if app, status, _ := s.resolvePhoneDesktopApp(name, ""); status != 0 || app != (phoneDesktopApp{}) {
			t.Fatalf("%q must keep Claude Desktop: %+v %d", name, app, status)
		}
	}
	if _, status, _ := s.resolvePhoneDesktopApp("claude", "0123456789abcdef01234567"); status != http.StatusBadRequest {
		t.Fatalf("Claude account desktop: %d", status)
	}
	if _, status, _ := s.resolvePhoneDesktopApp("nobody", ""); status != http.StatusNotFound {
		t.Fatalf("unknown app: %d", status)
	}
	// Antigravity is declared by Cage, but its desktop plugin is not installed.
	if _, status, message := s.resolvePhoneDesktopApp("antigravity", ""); status != http.StatusNotFound || !strings.Contains(message, "antigravity-app") {
		t.Fatalf("app without its plugin: %d %q", status, message)
	}
	// A declared application has no accounts of its own.
	if _, status, _ := s.resolvePhoneDesktopApp("codex", "0123456789abcdef01234567"); status != http.StatusBadRequest {
		t.Fatalf("account of an accountless app: %d", status)
	}
	if got := (phoneDesktopApp{}).label(); got != "Claude Desktop" {
		t.Fatalf("default label %q", got)
	}
}

func TestPhoneDesktopAppConfirmed(t *testing.T) {
	codex := phoneDesktopApp{instance: "0123456789abcdef01234567", title: "Codex"}
	if !phoneDesktopAppConfirmed([]byte(`{"id":"x"}`), phoneDesktopApp{}) {
		t.Fatal("Claude Desktop needs no confirmation")
	}
	if phoneDesktopAppConfirmed([]byte(`{"id":"x"}`), codex) {
		t.Fatal("a helper that ignored the application was accepted")
	}
	if phoneDesktopAppConfirmed([]byte(`{"id":"x","app":"aaaaaaaaaaaaaaaaaaaaaaaa"}`), codex) {
		t.Fatal("another application was accepted")
	}
	if !phoneDesktopAppConfirmed([]byte(`{"id":"x","app":"0123456789abcdef01234567"}`), codex) {
		t.Fatal("the named application was refused")
	}
}

// pairPhoneForTest pairs a phone with s through a real relay tunnel.
func pairPhoneForTest(t *testing.T, s *Server) (*mobilelink.Client, context.Context) {
	t.Helper()
	edge, err := relay.New(relay.Config{PublicRooms: true, AdminToken: strings.Repeat("x", 32)})
	if err != nil {
		t.Fatal(err)
	}
	relayHTTP := httptest.NewServer(edge)
	t.Cleanup(func() { edge.Close(); relayHTTP.Close() })
	origin := relayHTTP.URL
	s.preferences.MobileRelay = origin
	server := httptest.NewUnstartedServer(s.handler())
	s.origin = "http://" + server.Listener.Addr().String()
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(s.stopPhone)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	phone, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pairReq := httptest.NewRequest(http.MethodPost, s.origin+"/api/mobile-pair", strings.NewReader("{}"))
	pairReq.Header.Set("Origin", s.origin)
	pairReq.Header.Set("Content-Type", "application/json")
	pairReq.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
	pairReq.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	pairW := httptest.NewRecorder()
	s.handler().ServeHTTP(pairW, pairReq)
	var code struct{ Manual string }
	if pairW.Code != 200 || json.Unmarshal(pairW.Body.Bytes(), &code) != nil {
		t.Fatalf("pair code failed: %d", pairW.Code)
	}
	creds, err := mobilelink.RedeemPair(ctx, code.Manual, origin, phone.Pin)
	if err != nil {
		t.Fatal(err)
	}
	var record mobilelink.PairedHost
	if err := json.Unmarshal([]byte(creds), &record); err != nil {
		t.Fatal(err)
	}
	for {
		room, err := mobilelink.LookupRoom(ctx, origin, record.Lookup)
		if err == nil {
			client, err := mobilelink.ConnectClient(ctx, origin, room.ID, room.ClientToken, phone, record.HostPin)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { client.Close() })
			return client, ctx
		}
		if !errors.Is(err, mobilelink.ErrNoInvitation) || ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPhoneDesktopOpensPluginApplicationWindow(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex 桌面版")
	instance := desktopAppInstance("codex-app", "codex")
	var displayUpdates atomic.Int32
	s.desktopDisplayUpdate = func(bool) error { displayUpdates.Add(1); return nil }
	s.mobileDesktopGuestFiles = func(context.Context, string, string, io.Reader, string) (map[string]any, error) {
		t.Error("a plugin application's session reached Claude Desktop's file broker")
		return nil, errors.New("unexpected")
	}

	var mu sync.Mutex
	var opened []phoneSurfaceInput
	var closes int
	var openStatus atomic.Int32
	var legacyGuest atomic.Bool
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var input phoneSurfaceInput
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Error(err)
		}
		if strings.Contains(string(raw), `"account"`) {
			t.Error("the guest was told the account")
		}
		reply := func(status int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		switch r.URL.Path {
		case "/phone-desktop/open":
			mu.Lock()
			opened = append(opened, input)
			mu.Unlock()
			if status := openStatus.Load(); status != 0 {
				return reply(int(status), "{}")
			}
			if input.App == "" || legacyGuest.Load() {
				return reply(200, fmt.Sprintf(`{"id":%q}`, input.ID))
			}
			return reply(200, fmt.Sprintf(`{"id":%q,"app":%q}`, input.ID, input.App))
		case "/phone-desktop/frame":
			return reply(200, fmt.Sprintf(`{"id":%q,"document":"doc","width":390,"height":640,"image":"Y29kZXg=","window":"desktop","title":"","shared":true}`, input.ID))
		case "/phone-desktop/close":
			mu.Lock()
			closes++
			mu.Unlock()
			return reply(200, fmt.Sprintf(`{"id":%q}`, input.ID))
		}
		t.Errorf("unexpected guest route %s", r.URL.Path)
		return reply(404, "{}")
	}))
	phone, ctx := pairPhoneForTest(t, s)
	do := func(method, path, body string, want int) string {
		t.Helper()
		reply, err := phone.Do(ctx, method, "/api/mobile/desktop/"+path, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if reply.Status != want {
			t.Fatalf("%s %s: HTTP %d, want %d (%s)", method, path, reply.Status, want, reply.Body)
		}
		return string(reply.Body)
	}
	id := uuid.NewString()
	openBody := func(extra string) string {
		return fmt.Sprintf(`{"id":%q,"width":390,"height":640%s}`, id, extra)
	}

	do("POST", "open", openBody(`,"app":"nobody"`), http.StatusNotFound)
	do("POST", "open", openBody(`,"app":"codex","account":"0123456789abcdef01234567"`), http.StatusBadRequest)
	mu.Lock()
	if len(opened) != 0 {
		t.Fatal("an unresolved application reached the guest")
	}
	mu.Unlock()

	// Not running on the computer: a clear error, and no session left behind.
	openStatus.Store(http.StatusPreconditionFailed)
	if body := do("POST", "open", openBody(`,"app":"codex"`), http.StatusConflict); !strings.Contains(body, "Codex 桌面版 没有在运行") {
		t.Fatalf("not running: %s", body)
	}
	if s.phones.desktop.session != nil {
		t.Fatal("a failed open kept its session")
	}
	openStatus.Store(0)

	// A guest helper that ignores the application would show Claude Desktop.
	legacyGuest.Store(true)
	do("POST", "open", openBody(`,"app":"codex"`), http.StatusUpgradeRequired)
	legacyGuest.Store(false)

	do("POST", "open", openBody(`,"app":"codex"`), http.StatusOK)
	mu.Lock()
	last := opened[len(opened)-1]
	mu.Unlock()
	if last.App != instance || last.Width != 390 {
		t.Fatalf("guest open: %+v", last)
	}
	frame := do("GET", id+"/frame", "", http.StatusOK)
	if !strings.Contains(frame, `"title":"Codex 桌面版"`) || strings.Contains(frame, "photo_upload_supported") {
		t.Fatalf("application frame: %s", frame)
	}
	if displayUpdates.Load() != 0 {
		t.Fatal("a plugin application's view changed Claude Desktop's window visibility")
	}
	do("POST", id+"/upload", `{"op":"start","size":10}`, http.StatusConflict)
	do("POST", id+"/action", `{"type":"tap","document":"doc","x":1,"y":1,"app":"codex"}`, http.StatusBadRequest)

	// The same phone session switching to Claude Desktop is a new view.
	mu.Lock()
	before := closes
	mu.Unlock()
	do("POST", "open", openBody(""), http.StatusOK)
	mu.Lock()
	last, after := opened[len(opened)-1], closes
	mu.Unlock()
	if last.App != "" || after != before+1 {
		t.Fatalf("switch to Claude Desktop: app %q, closes %d -> %d", last.App, before, after)
	}
	if displayUpdates.Load() == 0 {
		t.Fatal("Claude Desktop's view did not restore its windows")
	}
	if frame := do("GET", id+"/frame", "", http.StatusOK); !strings.Contains(frame, "photo_upload_supported") {
		t.Fatalf("Claude Desktop frame lost photo upload: %s", frame)
	}
}
