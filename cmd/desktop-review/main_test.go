package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopreview"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func TestReviewMarketArchiveAndSign(t *testing.T) {
	repo := t.TempDir()
	plugin := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"name":"example-app","version":"1.2.3","description":"fixture","engines":{"cage":">=0.2.1"},"kind":"guest","permissions":[],"contributes":{"desktopApps":[{"id":"app","title":"App","source":{"type":"archive","resolve":["resolve.py"],"hosts":["dl.example.org"]},"command":["app"]}]}}`
	must(os.WriteFile(filepath.Join(plugin, "plugin.json"), []byte(manifest), 0600))
	must(os.WriteFile(filepath.Join(plugin, "resolve.py"), []byte("# review fixture"), 0600))
	data, digest, err := hostbridge.ArchivePlugin(plugin, "example-app")
	must(err)
	name := "example-app-1.2.3.tar.gz"
	sum := sha256.Sum256(data)
	entry := hostbridge.MarketEntry{Name: "example-app", Version: "1.2.3", Archive: hostbridge.CommunityMarket.ArchivePrefix + name, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}
	index, err := json.Marshal(map[string]any{"plugins": []hostbridge.MarketEntry{entry}})
	must(err)
	must(os.WriteFile(filepath.Join(repo, "index.json"), index, 0600))
	must(os.Mkdir(filepath.Join(repo, "dist"), 0700))
	archive := filepath.Join(repo, "dist", name)
	must(os.WriteFile(archive, data, 0600))
	hosts := []string{"dl.example.org"}
	g, err := reviewGrant(repo, "example-app", "app", hosts)
	must(err)
	if g.Digest != digest || g.Digest == entry.SHA256 {
		t.Fatal("incorrect unpacked digest")
	}
	if _, err := reviewGrant(repo, "example-app", "other", hosts); err == nil {
		t.Fatal("accepted a different app")
	}
	data[0] ^= 1
	must(os.WriteFile(archive, data, 0600))
	if _, err := reviewGrant(repo, "example-app", "app", hosts); err == nil {
		t.Fatal("accepted changed archive")
	}
	doc := desktopreview.Builtin()
	doc.Revision++
	doc.Grants = append(doc.Grants, g)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	priv, err := x509.MarshalECPrivateKey(key)
	must(err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv})
	if _, err := signed(doc, keyPEM); err == nil {
		t.Fatal("accepted non-release key")
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	must(err)
	old := catalog.UpdateKey
	t.Cleanup(func() { catalog.UpdateKey = old })
	catalog.UpdateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}))
	folded := bytes.ReplaceAll(keyPEM, []byte("\n"), []byte(" "))
	wide := []byte{0xff, 0xfe}
	for _, c := range folded {
		wide = append(wide, c, 0)
	}
	for _, data := range [][]byte{append([]byte("\ufeff"), keyPEM...), folded, wide} {
		_, err := signed(doc, data)
		must(err)
	}
	for _, data := range [][]byte{wide[:len(wide)-1], []byte("-----BEGIN PRIVATE KEY----- !!! -----END PRIVATE KEY-----"), folded[:len(folded)-5]} {
		if _, err := signed(doc, data); err == nil {
			t.Fatal("accepted malformed key")
		}
	}
	env, err := signed(doc, keyPEM)
	must(err)
	checked, err := desktopreview.Verify(env)
	must(err)
	if checked.Revision != doc.Revision || len(checked.Hosts("example-app", "app", digest)) != 1 {
		t.Fatal("signed revision did not round trip")
	}
}
