package workbench

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

func TestMobileUIRoutesServeListedFiles(t *testing.T) {
	page := []byte("<html>phone</html>")
	sum := sha256.Sum256(page)
	manifest, _ := json.Marshal(mobilelink.UIManifest{Version: 1, Files: []mobilelink.UIFile{{Path: "mobile.html", Size: int64(len(page)), SHA256: hex.EncodeToString(sum[:])}}})
	previous := mobileUIAssets
	mobileUIAssets = fstest.MapFS{
		"web/mobile-ui.json":  {Data: manifest},
		"web/mobile-ui.sig":   {Data: []byte("sig")},
		"web/mobile.html":     {Data: page},
		"web/assets/other.js": {Data: []byte("not listed")},
	}
	defer func() { mobileUIAssets = previous }()
	s := &Server{}
	mux := http.NewServeMux()
	s.mobileUIRoutes(mux)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	w := get("/api/mobile/ui/manifest")
	var reply mobilelink.UIManifestReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Manifest != base64.StdEncoding.EncodeToString(manifest) || reply.Signature != base64.StdEncoding.EncodeToString([]byte("sig")) {
		t.Fatalf("manifest: %d %s", w.Code, w.Body)
	}
	if w := get("/api/mobile/ui/files/mobile.html"); w.Code != 200 || w.Body.String() != string(page) {
		t.Fatalf("page: %d", w.Code)
	}
	if w := get("/api/mobile/ui/files/assets/other.js"); w.Code != 404 {
		t.Fatalf("unlisted file served: %d", w.Code)
	}
	mobileUIAssets = fstest.MapFS{}
	if w := get("/api/mobile/ui/manifest"); w.Code != 404 {
		t.Fatalf("build without a manifest: %d", w.Code)
	}
}
