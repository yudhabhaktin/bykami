package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/http"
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

func TestWuzapiEnvironment(t *testing.T) {
	for _, env := range [][2]string{{"http://127.0.0.1:8080", ""}, {"", "token"}, {"bad", "token"}, {"http://127.0.0.1:8080", "bad token"}} {
		t.Setenv("WUZAPI_URL", env[0])
		t.Setenv("WUZAPI_TOKEN", env[1])
		if _, err := wuzapiFromEnv(http.DefaultClient); err == nil {
			t.Fatalf("accepted invalid WUZAPI env: %q", env)
		}
	}
	t.Setenv("WUZAPI_URL", "")
	t.Setenv("WUZAPI_TOKEN", "")
	sender, err := wuzapiFromEnv(http.DefaultClient)
	if err != nil || sender.Configured() {
		t.Fatalf("empty WUZAPI env: %v", err)
	}
	t.Setenv("WUZAPI_URL", "http://127.0.0.1:8080")
	t.Setenv("WUZAPI_TOKEN", "fixture")
	sender, err = wuzapiFromEnv(http.DefaultClient)
	if err != nil || !sender.Configured() {
		t.Fatalf("configured WUZAPI env: %v", err)
	}
}
