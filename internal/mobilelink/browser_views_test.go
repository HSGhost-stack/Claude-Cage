package mobilelink

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type viewFiles struct{ asked []string }

func (v *viewFiles) Do(_ context.Context, method, path string, _ []byte) (*Reply, error) {
	v.asked = append(v.asked, path)
	if path == "/api/mobile/views/files/status/cpu/card.html" {
		return &Reply{Status: 200, Body: []byte("<p>card</p>")}, nil
	}
	return &Reply{Status: 404}, nil
}

func TestPluginViewFilesNeedTheKeyAndStaySandboxed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mobile.html"), []byte("page"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := &viewFiles{}
	b, _, err := NewBrowser("http://127.0.0.1:4321", dir, files)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321"+path, nil)
		b.ServeHTTP(w, r)
		return w
	}
	ok := get("/plugin-views/" + b.viewKey + "/status/cpu/card.html")
	policy := ok.Header().Get("Content-Security-Policy")
	if ok.Code != 200 || ok.Body.String() != "<p>card</p>" || !strings.Contains(policy, "sandbox allow-scripts") ||
		!strings.Contains(policy, "connect-src 'none'") || !strings.Contains(policy, "script-src http://127.0.0.1:4321/plugin-views/"+b.viewKey+"/status/;") {
		t.Fatalf("page: %d %q %s", ok.Code, ok.Body, policy)
	}
	for _, path := range []string{
		"/plugin-views/" + strings.Repeat("A", len(b.viewKey)) + "/status/cpu/card.html",
		"/plugin-views/" + b.viewKey + "/status/cpu/../x.html",
		"/plugin-views/" + b.viewKey + "/Status/cpu/card.html",
		"/plugin-views/" + b.viewKey + "/status/cpu/missing.js",
	} {
		if w := get(path); w.Code != 404 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	for _, asked := range files.asked {
		if !strings.HasPrefix(asked, "/api/mobile/views/files/status/cpu/") {
			t.Errorf("asked the computer for %s", asked)
		}
	}
}
