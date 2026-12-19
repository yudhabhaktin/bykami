package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"
)

func TestBoothPublicKey(t *testing.T) {
	curve := elliptic.P256()
	want := &ecdsa.PublicKey{Curve: curve, X: curve.Params().Gx, Y: curve.Params().Gy}
	der, err := x509.MarshalPKIXPublicKey(want)
	if err != nil {
		t.Fatal(err)
	}
	raw := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	for _, value := range []string{string(raw), base64.StdEncoding.EncodeToString(raw)} {
		if got, err := boothPublicKey(value); err != nil || got == nil || !got.Equal(want) {
			t.Fatal("key mismatch", err)
		}
	}
	if got, err := boothPublicKey(""); got != nil || err != nil {
		t.Fatal("missing key")
	}
	for _, bad := range []string{"!", "YWJj"} {
		if _, err := boothPublicKey(bad); err == nil {
			t.Fatal("invalid key accepted")
		}
	}
}
