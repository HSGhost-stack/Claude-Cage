package mobilelink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeUIHost struct {
	files     map[string][]byte
	manifest  []byte
	signature []byte
	missing   bool
	fetched   []string
}

func (h *fakeUIHost) Do(_ context.Context, method, path string, _ []byte) (*Reply, error) {
	if method != http.MethodGet {
		return nil, errors.New("unexpected method")
	}
	if path == uiManifestPath {
		if h.missing {
			return &Reply{Status: 404}, nil
		}
		body, _ := json.Marshal(UIManifestReply{Manifest: base64.StdEncoding.EncodeToString(h.manifest), Signature: base64.StdEncoding.EncodeToString(h.signature)})
		return &Reply{Status: 200, ContentType: "application/json", Body: body}, nil
	}
	name, ok := strings.CutPrefix(path, uiFilesPath)
	if !ok {
		return &Reply{Status: 404}, nil
	}
	h.fetched = append(h.fetched, name)
	data, ok := h.files[name]
	if !ok {
		return &Reply{Status: 404}, nil
	}
	return &Reply{Status: 200, Body: data}, nil
}

func signedUIHost(t *testing.T, files map[string][]byte) (*fakeUIHost, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeUIHost{files: files}
	h.sign(t, key)
	previous := verifyUISignature
	verifyUISignature = func(list, signature []byte) error {
		digest := sha256.Sum256(list)
		if !ecdsa.VerifyASN1(&key.PublicKey, digest[:], signature) {
			return errors.New("bad signature")
		}
		return nil
	}
	t.Cleanup(func() { verifyUISignature = previous })
	return h, key
}

func (h *fakeUIHost) sign(t *testing.T, key *ecdsa.PrivateKey) {
	t.Helper()
	m := UIManifest{Version: 1, App: "0.2.13"}
	for name, data := range h.files {
		sum := sha256.Sum256(data)
		m.Files = append(m.Files, UIFile{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
	}
	h.manifest, _ = json.Marshal(m)
	digest := sha256.Sum256(h.manifest)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	h.signature = signature
}

func TestPrepareHostUIFetchesVerifiesAndCaches(t *testing.T) {
	h, key := signedUIHost(t, map[string][]byte{"mobile.html": []byte("<html>v1</html>"), "assets/app.js": []byte("console.log(1)")})
	cache := t.TempDir()
	dir, reason := PrepareHostUI(context.Background(), h, cache)
	if dir == "" || reason != "" {
		t.Fatalf("host interface refused: %q", reason)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "assets", "app.js")); err != nil || string(data) != "console.log(1)" {
		t.Fatalf("asset not kept: %q %v", data, err)
	}
	// The same interface again comes from the cache.
	h.fetched = nil
	if again, _ := PrepareHostUI(context.Background(), h, cache); again != dir || len(h.fetched) != 0 {
		t.Fatalf("cached interface fetched again: %v", h.fetched)
	}
	// A new interface fetches only what changed and drops the old one.
	h.files["mobile.html"] = []byte("<html>v2</html>")
	h.sign(t, key)
	h.fetched = nil
	next, reason := PrepareHostUI(context.Background(), h, cache)
	if next == "" || next == dir || reason != "" || len(h.fetched) != 1 || h.fetched[0] != "mobile.html" {
		t.Fatalf("update: %q %q fetched %v", next, reason, h.fetched)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("previous interface kept")
	}
}

func TestPrepareHostUIFallsBack(t *testing.T) {
	files := map[string][]byte{"mobile.html": []byte("<html></html>")}
	cases := map[string]func(h *fakeUIHost){
		UIReasonHostOld:      func(h *fakeUIHost) { h.missing = true },
		UIReasonUnsigned:     func(h *fakeUIHost) { h.signature = nil },
		UIReasonBadSignature: func(h *fakeUIHost) { h.signature[len(h.signature)-1] ^= 1 },
		UIReasonDownload:     func(h *fakeUIHost) { h.files["mobile.html"] = []byte("<html>changed</html>") },
	}
	for want, change := range cases {
		copied := map[string][]byte{}
		for k, v := range files {
			copied[k] = v
		}
		h, _ := signedUIHost(t, copied)
		change(h)
		if dir, reason := PrepareHostUI(context.Background(), h, t.TempDir()); dir != "" || reason != want {
			t.Errorf("%s: got %q %q", want, dir, reason)
		}
	}
	if dir, reason := PrepareHostUI(context.Background(), &fakeUIHost{}, ""); dir != "" || reason != UIReasonNotConfigured {
		t.Fatalf("no cache: %q %q", dir, reason)
	}
}

func TestParseUIManifestRejectsUnsafePaths(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, path := range []string{"../mobile.html", "assets/../x", "/mobile.html", "assets/a/b.js", "other.html"} {
		raw, _ := json.Marshal(UIManifest{Version: 1, Files: []UIFile{{Path: "mobile.html", Size: 1, SHA256: digest}, {Path: path, Size: 1, SHA256: digest}}})
		if _, err := ParseUIManifest(raw); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	raw, _ := json.Marshal(UIManifest{Version: 1, Files: []UIFile{{Path: "assets/x.js", Size: 1, SHA256: digest}}})
	if _, err := ParseUIManifest(raw); err == nil {
		t.Fatal("accepted a manifest without the page")
	}
}

func TestPhoneAllowedPassesPlainMobileRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, path, query string
		want                bool
	}{
		{"GET", "/api/mobile/agents", "", true},
		{"GET", "/api/mobile/conversations", "workspace=%2Fe%2Fx", true},
		{"POST", "/api/mobile/conversations/codex/default/abc/messages", "", true},
		{"GET", "/api/mobile/ui/files/assets/app-1.js", "", true},
		{"DELETE", "/api/mobile/agents", "", false},
		{"GET", "/api/account", "", false},
		{"GET", "/api/mobile/../account", "", false},
		{"GET", "/api/mobile/a/./b", "", false},
		{"GET", "/api/mobile/a b", "", false},
		{"GET", "/api/mobile/agents", "x=<script>", false},
	} {
		u := &url.URL{Path: tc.path, RawQuery: tc.query}
		if got := phoneAllowed(tc.method, u); got != tc.want {
			t.Errorf("%s %s?%s = %v", tc.method, tc.path, tc.query, got)
		}
	}
	// The host keeps its exact list.
	if !allowed("GET", &url.URL{Path: "/api/mobile/ui/manifest"}) || !allowed("GET", &url.URL{Path: "/api/mobile/ui/files/assets/app.js"}) ||
		allowed("POST", &url.URL{Path: "/api/mobile/ui/manifest"}) || allowed("GET", &url.URL{Path: "/api/mobile/ui/files/other.html"}) ||
		allowed("GET", &url.URL{Path: "/api/mobile/not-a-route"}) {
		t.Fatal("host list of interface routes")
	}
}

func TestHostAllowsForkRoutesExactly(t *testing.T) {
	for _, tc := range []struct {
		method, path, query string
		want                bool
	}{
		{"GET", "/api/mobile/agents", "", true},
		{"GET", "/api/mobile/agents", "x=1", false},
		{"GET", "/api/mobile/conversations", "workspace=E%3A%2FProject%2Fx", true},
		{"GET", "/api/mobile/conversations", "", false},
		{"GET", "/api/mobile/conversations", "workspace=a&other=b", false},
		{"GET", "/api/mobile/conversations/codex/default/019a-b2c3", "", true},
		{"GET", "/api/mobile/conversations/codex/default/019a-b2c3", "known=abc.1", true},
		{"GET", "/api/mobile/conversations/codex/default/019a-b2c3", "after=1", false},
		{"POST", "/api/mobile/conversations/codex/acc1/new/send", "", true},
		{"POST", "/api/mobile/conversations/codex/acc1/x/delete", "", false},
		{"POST", "/api/mobile/conversations/codex/acc1/x/handoff", "", true},
		{"POST", "/api/mobile/conversations/codex/acc1/x/metadata", "", true},
		{"POST", "/api/mobile/conversations/codex/acc1/x/archive", "", true},
		{"POST", "/api/mobile/conversations/codex/acc1/x/restore", "", true},
		{"POST", "/api/mobile/conversations/codex/acc1/x/purge", "", false},
		{"GET", "/api/mobile/conversations/codex/acc1/x/archive", "", false},
		{"POST", "/api/mobile/conversations/codex/default/x/terminal", "", true},
		{"POST", "/api/mobile/conversations/demo/default/x/action", "", true},
		{"GET", "/api/mobile/conversations/demo/default/x/action", "", false},
		{"POST", "/api/mobile/conversations/demo/default/x/action/other", "", false},
		{"GET", "/api/mobile/conversations/codex/acc1/x/send", "", false},
		{"GET", "/api/mobile/views", "", true},
		{"GET", "/api/mobile/apps", "", true},
		{"POST", "/api/mobile/agents/hidden", "", true},
		{"GET", "/api/mobile/agents/hidden", "", false},
		{"POST", "/api/mobile/apps", "", false},
		{"GET", "/api/mobile/views/icon/system-status/cpu", "", true},
		{"GET", "/api/mobile/views/files/system-status/cpu/index.html", "", true},
		{"GET", "/api/mobile/views/files/system-status/cpu/assets/app.js", "", true},
		{"GET", "/api/mobile/views/files/system-status/cpu/../secret", "", false},
		{"POST", "/api/mobile/views/call", "", true},
		{"POST", "/api/mobile/views/action", "", true},
		{"GET", "/api/mobile/views/call", "", false},
	} {
		if got := allowed(tc.method, &url.URL{Path: tc.path, RawQuery: tc.query}); got != tc.want {
			t.Errorf("%s %s?%s = %v", tc.method, tc.path, tc.query, got)
		}
	}
}
