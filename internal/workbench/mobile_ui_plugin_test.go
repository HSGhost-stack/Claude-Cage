package workbench

import (
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

type mobileUIFixture struct {
	reply   mobilelink.UIManifestReply
	path    string
	payload []byte
}

func mobileUIRelease(t *testing.T, key *ecdsa.PrivateKey, release, minimum string) mobileUIFixture {
	t.Helper()
	return signedUIRelease(t, key, release, minimum, "")
}

func signedUIRelease(t *testing.T, key *ecdsa.PrivateKey, release, minimum, target string) mobileUIFixture {
	t.Helper()
	list := mobilelink.UIManifest{Version: 1, Target: target, App: "0.2.14", PluginVersion: release, MinCage: minimum}
	entry := "mobile.html"
	if target == "desktop" {
		entry = "index.html"
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	for _, name := range []string{entry, "assets/app.js"} {
		body := []byte(name + release)
		if name == "index.html" {
			body = []byte(`<head><script src="/desktop-ui/` + release + `/assets/app.js"></script></head>`)
		}
		sum := sha256.Sum256(body)
		list.Files = append(list.Files, mobilelink.UIFile{Path: name, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return mobileUIFixture{
		reply: mobilelink.UIManifestReply{Manifest: base64.StdEncoding.EncodeToString(raw), Signature: base64.StdEncoding.EncodeToString(sig)},
		path:  "/" + hex.EncodeToString(sum[:]) + ".gz", payload: b.Bytes(),
	}
}

func testMobileUIFeed(t *testing.T, key *ecdsa.PrivateKey, handler http.HandlerFunc) workbenchUIFeedClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return workbenchUIFeedClient{
		base: server.URL + "/", host: "0.2.14", bundled: "1.0.0", cache: filepath.Join(t.TempDir(), "workbench.pack"),
		client: server.Client(),
		verify: func(raw, sig []byte) error {
			sum := sha256.Sum256(raw)
			if !ecdsa.VerifyASN1(&key.PublicKey, sum[:], sig) {
				return errors.New("bad signature")
			}
			return nil
		},
	}
}

func TestMobileUIPluginChoosesNewestCompatibleVerifiedRelease(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	good := mobileUIRelease(t, key, "1.0.11", "0.2.14")
	old := mobileUIRelease(t, key, "1.0.9", "0.2.14")
	future := mobileUIRelease(t, key, "2.0.0", "0.3.0")
	bad := mobileUIRelease(t, key, "1.1.0", "0.2.14")
	bad.reply.Signature = old.reply.Signature
	var downloads atomic.Int32
	feed := testMobileUIFeed(t, key, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			json.NewEncoder(w).Encode(map[string]any{"version": 1, "releases": []mobilelink.UIManifestReply{bad.reply, future.reply, good.reply, old.reply}})
		case good.path:
			downloads.Add(1)
			_, _ = w.Write(good.payload)
		default:
			t.Errorf("unexpected fetch %q", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	got, err := feed.update(t.Context(), feed.bundled)
	if err != nil || got == nil || got.reply != good.reply || string(got.files["assets/app.js"]) != "assets/app.js1.0.11" {
		t.Fatalf("update: %v %v", got, err)
	}
	for _, installed := range []string{"1.0.11", "1.9.0"} {
		if next, err := feed.update(t.Context(), installed); err != nil || next != nil {
			t.Fatalf("reinstall or downgrade: %v %v", next, err)
		}
	}
	if downloads.Load() != 1 {
		t.Fatal("downloaded unchanged package")
	}
	if cached := feed.cached(); cached == nil || cached.reply != good.reply {
		t.Fatal("lost verified update on restart")
	}
	feed.host = "0.2.13"
	if feed.cached() != nil {
		t.Fatal("kept incompatible cache")
	}
	feed.host = "0.2.14"
	feed.bundled = "1.0.12"
	if feed.cached() != nil {
		t.Fatal("cache shadowed newer bundled UI")
	}
	feed.bundled = "1.0.0"
	data, err := os.ReadFile(feed.cache)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(feed.cache, data, 0600); err != nil {
		t.Fatal(err)
	}
	if feed.cached() != nil {
		t.Fatal("accepted damaged cache")
	}
}

func TestMobileUIPluginFailedUpdateKeepsLastVerifiedPackage(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	old := mobileUIRelease(t, key, "1.0.1", "0.2.14")
	next := mobileUIRelease(t, key, "1.0.2", "0.2.14")
	var newer atomic.Bool
	feed := testMobileUIFeed(t, key, func(w http.ResponseWriter, r *http.Request) {
		release := old
		if newer.Load() {
			release = next
		}
		if r.URL.Path == "/index.json" {
			json.NewEncoder(w).Encode(map[string]any{"version": 1, "releases": []mobilelink.UIManifestReply{release.reply}})
			return
		}
		// The new manifest is correctly signed, its package is not the one it lists.
		_, _ = w.Write(old.payload)
	})
	if got, err := feed.update(t.Context(), feed.bundled); err != nil || got == nil {
		t.Fatal(err)
	}
	newer.Store(true)
	if got, err := feed.update(t.Context(), "1.0.1"); err == nil || got != nil {
		t.Fatal("accepted mismatched files")
	}
	if cached := feed.cached(); cached == nil || cached.reply != old.reply {
		t.Fatal("failed update destroyed previous version")
	}
}

func TestMobileUIPluginSlowFeedAndConcurrentPhones(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	release := mobileUIRelease(t, key, "1.0.1", "0.2.14")
	var checks atomic.Int32
	allow := make(chan struct{})
	feed := testMobileUIFeed(t, key, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.json" {
			checks.Add(1)
			select {
			case <-r.Context().Done():
				return
			case <-allow:
			}
			json.NewEncoder(w).Encode(map[string]any{"version": 1, "releases": []mobilelink.UIManifestReply{release.reply}})
			return
		}
		_, _ = w.Write(release.payload)
	})
	var u workbenchUIUpdates
	early := u.selectPlugin(t.Context(), t.Context(), feed, time.Millisecond)
	close(allow)
	if early != nil {
		t.Fatal("did not fall back to bundled UI")
	}
	for range 3 {
		got := u.selectPlugin(t.Context(), t.Context(), feed, 5*time.Second)
		if got == nil || got.reply != release.reply {
			t.Fatal("later connection did not receive background update")
		}
	}
	if checks.Load() != 1 {
		t.Fatal("duplicate check")
	}
}

func TestMobileUIPluginRoutesPinFilesPerPhone(t *testing.T) {
	prev := mobileUIAssets
	t.Cleanup(func() { mobileUIAssets = prev })
	html := []byte("embedded")
	sum := sha256.Sum256(html)
	raw, _ := json.Marshal(mobilelink.UIManifest{Version: 1, PluginVersion: "1.0.0", Files: []mobilelink.UIFile{{Path: "mobile.html", Size: int64(len(html)), SHA256: hex.EncodeToString(sum[:])}}})
	mobileUIAssets = fstest.MapFS{"web/mobile-ui.json": {Data: raw}, "web/mobile.html": {Data: html}}
	s := &Server{profile: t.TempDir()}
	s.phones.slots = []*phoneSlot{{roomCtx: t.Context(), roomProof: "first"}, {roomCtx: t.Context(), roomProof: "second"}}
	u := &s.phones.uiUpdates
	u.loaded = true
	u.next = time.Now().Add(time.Hour)
	mux := http.NewServeMux()
	s.mobileUIRoutes(mux)
	get := func(room, name string) string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/mobile/ui/"+name, nil)
		r.Header.Set(mobilelink.PhoneRoomHeader, room)
		mux.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s %s %d", room, name, w.Code)
		}
		return w.Body.String()
	}
	get("first", "manifest")
	u.current = &workbenchUIPlugin{workbenchUICandidate: workbenchUICandidate{reply: mobilelink.UIManifestReply{Manifest: "updated"}}, files: map[string][]byte{"mobile.html": []byte("plugin")}}
	var reply mobilelink.UIManifestReply
	if json.Unmarshal([]byte(get("second", "manifest")), &reply) != nil || reply.Manifest != "updated" {
		t.Fatal("wrong manifest")
	}
	if get("first", "files/mobile.html") != "embedded" || get("second", "files/mobile.html") != "plugin" {
		t.Fatal("mixed UI releases")
	}
	get("first", "manifest")
	if get("first", "files/mobile.html") != "plugin" {
		t.Fatal("did not upgrade on reconnect")
	}
}
