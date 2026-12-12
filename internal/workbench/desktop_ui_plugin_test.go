package workbench

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

func TestDesktopUIPluginSeparateSignedFeedAndFallback(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pc := signedUIRelease(t, key, "1.0.1", "0.2.14", "desktop")
	phone := mobileUIRelease(t, key, "1.1.0", "0.2.14")
	future := signedUIRelease(t, key, "1.1.1", "0.3.0", "desktop")
	feed := testMobileUIFeed(t, key, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			json.NewEncoder(w).Encode(map[string]any{"version": 1, "releases": []mobilelink.UIManifestReply{phone.reply, pc.reply, future.reply}})
		case pc.path:
			_, _ = w.Write(pc.payload)
		default:
			t.Errorf("unexpected fetch %q", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if _, ok := feed.candidate(pc.reply, feed.bundled); ok {
		t.Fatal("phone accepted desktop page")
	}
	feed.desktop = true
	if _, ok := feed.candidate(phone.reply, feed.bundled); ok {
		t.Fatal("desktop accepted phone page")
	}
	bad := pc.reply
	bad.Signature = phone.reply.Signature
	if _, ok := feed.candidate(bad, feed.bundled); ok {
		t.Fatal("accepted wrong signature")
	}
	snapshot, err := feed.update(t.Context(), feed.bundled)
	if err != nil || snapshot == nil || snapshot.reply != pc.reply {
		t.Fatalf("update: %v %v", snapshot, err)
	}
	handler := &desktopUIHandler{
		bundled:  http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "embedded") }),
		lifetime: func() context.Context { return t.Context() }, feed: feed,
	}
	handler.updates.next = time.Now().Add(time.Hour)
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	if html := get("/"); !strings.Contains(html, `<head><script src="/desktop-ui/boot.js" data-release="1.0.1">`) {
		t.Fatal(html)
	}
	if got := get("/desktop-ui/1.0.1/assets/app.js"); got != "assets/app.js1.0.1" {
		t.Fatal(got)
	}
	if get("/?cage-bundled=1") != "embedded" || get("/assets/app.js") != "embedded" || get("/mobile.html") != "embedded" {
		t.Fatal("bundled asset shadowed")
	}
	if !strings.Contains(get("/desktop-ui/boot.js"), "cage-bundled") || !strings.Contains(get("/desktop-ui/1.0.1/index.html"), "404") {
		t.Fatal("unexpected boot resources")
	}
	for _, v := range []string{"1.0.2", "1.0.3"} {
		release := signedUIRelease(t, key, v, "0.2.14", "desktop")
		candidate, ok := feed.candidate(release.reply, feed.bundled)
		if !ok {
			t.Fatal(v)
		}
		next, err := candidate.unpack(release.payload)
		if err != nil {
			t.Fatal(err)
		}
		handler.pin(next)
	}
	if !strings.Contains(get("/"), "/desktop-ui/1.0.2/") || get("/desktop-ui/1.0.1/assets/app.js") != "assets/app.js1.0.1" || get("/desktop-ui/1.0.2/assets/app.js") != "assets/app.js1.0.2" {
		t.Fatal("mixed versions or evicted a live window")
	}
	if err := os.WriteFile(feed.cache, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	handler.updates.loaded = false
	handler.updates.current = nil
	if get("/") != "embedded" {
		t.Fatal("failed to fall back to embedded page")
	}
}
