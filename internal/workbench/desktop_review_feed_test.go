package workbench

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopreview"
)

func TestDesktopReviewSignedRefreshAndOfflineFallback(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	old := catalog.UpdateKey
	t.Cleanup(func() { catalog.UpdateKey = old })
	catalog.UpdateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	var body atomic.Value
	serve := func(doc desktopreview.Document, tamper bool) {
		t.Helper()
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		if tamper {
			raw = append(raw, ' ')
		}
		env, err := json.Marshal(desktopreview.Envelope{Manifest: raw, Signature: sig})
		if err != nil {
			t.Fatal(err)
		}
		body.Store(env)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body.Load().([]byte))
	}))
	defer server.Close()
	cache := filepath.Join(t.TempDir(), "review", "index.json")
	check := func(revision uint64, wantError bool) desktopreview.Document {
		t.Helper()
		d, err := refreshDesktopReview(t.Context(), server.Client(), server.URL, cache)
		if d.Revision != revision || (err != nil) != wantError {
			t.Fatalf("wanted revision %d (error %v), got %d: %v", revision, wantError, d.Revision, err)
		}
		return d
	}
	builtin := desktopreview.Builtin()
	grant := desktopreview.Grant{Plugin: "sample", App: "app", Digest: strings.Repeat("a", 64), Hosts: []string{"dl.example.org"}}
	newDoc := desktopreview.Document{Kind: desktopreview.Kind, Revision: builtin.Revision + 1, Grants: []desktopreview.Grant{grant}}
	serve(newDoc, true)
	check(builtin.Revision, true)
	serve(newDoc, false)
	updated := check(newDoc.Revision, false)
	if !slices.Equal(updated.Hosts("sample", "app", grant.Digest), grant.Hosts) || len(updated.Grants) != 1 {
		t.Fatal("did not replace whole snapshot")
	}
	removed := desktopreview.Document{Kind: desktopreview.Kind, Revision: newDoc.Revision + 1, Grants: []desktopreview.Grant{}}
	serve(removed, false)
	if got := check(removed.Revision, false); len(got.Grants) != 0 {
		t.Fatal("revoked grant retained")
	}
	serve(newDoc, false)
	check(removed.Revision, false)
	newDoc.Revision = removed.Revision + 1
	serve(newDoc, true)
	check(removed.Revision, true)
	newDoc.Grants[0].Hosts = []string{"*.example.org"}
	serve(newDoc, false)
	check(removed.Revision, true)
	body.Store(make([]byte, desktopreview.MaxSize+1))
	check(removed.Revision, true)
	server.Close()
	check(removed.Revision, true)
	if err := os.WriteFile(cache, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	check(builtin.Revision, true)
}
