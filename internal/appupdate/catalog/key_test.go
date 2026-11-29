package catalog

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

func TestBuiltInUpdateKeyParses(t *testing.T) {
	block, _ := pem.Decode([]byte(UpdateKey))
	if block == nil || block.Type != "PUBLIC KEY" {
		t.Fatal("no PEM public key")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if _, ok := k.(*ecdsa.PublicKey); err != nil || !ok {
		t.Fatalf("not an ECDSA key: %v", err)
	}
}
