package attendance

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// signedToken builds an RS256 ID token for tests.
func signedToken(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payload, _ := json.Marshal(claims)
	signingInput := b64url(header) + "." + b64url(payload)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + b64url(sig)
}

func TestGoogleIDTokenVerification(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-key-1"
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=600")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "kid": kid,
				"n": b64url(key.PublicKey.N.Bytes()),
				"e": b64url(big.NewInt(int64(key.PublicKey.E)).Bytes()),
			}},
		})
	}))
	defer jwks.Close()

	now := time.Date(2026, 12, 18, 4, 30, 0, 0, time.UTC)
	client := &GoogleOAuthClient{
		ClientID:    "client-id.apps.googleusercontent.com",
		JWKSURL:     jwks.URL,
		Now:         func() time.Time { return now },
		HTTP:        jwks.Client(),
		AuthURLBase: "https://accounts.google.com/o/oauth2/v2/auth",
	}

	validClaims := map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            "client-id.apps.googleusercontent.com",
		"sub":            "109876543210",
		"email":          "Staff@Example.com",
		"email_verified": true,
		"name":           "Staff Member",
		"exp":            now.Add(time.Hour).Unix(),
		"iat":            now.Unix(),
	}
	token := signedToken(t, key, kid, validClaims)
	ident, err := client.VerifyIDToken(t.Context(), token)
	if err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if ident.Sub != "109876543210" || ident.Email != "staff@example.com" || !ident.EmailVerified {
		t.Fatalf("identity = %+v", ident)
	}

	t.Run("tampered signature", func(t *testing.T) {
		bad := token[:len(token)-4] + "AAAA"
		if _, err := client.VerifyIDToken(t.Context(), bad); err == nil {
			t.Fatal("tampered token accepted")
		}
	})
	t.Run("wrong audience", func(t *testing.T) {
		claims := copyClaims(validClaims)
		claims["aud"] = "someone-else.apps.googleusercontent.com"
		if _, err := client.VerifyIDToken(t.Context(), signedToken(t, key, kid, claims)); err == nil {
			t.Fatal("wrong audience accepted")
		}
	})
	t.Run("expired", func(t *testing.T) {
		claims := copyClaims(validClaims)
		claims["exp"] = now.Add(-time.Minute).Unix()
		if _, err := client.VerifyIDToken(t.Context(), signedToken(t, key, kid, claims)); err == nil {
			t.Fatal("expired token accepted")
		}
	})
	t.Run("unverified email", func(t *testing.T) {
		claims := copyClaims(validClaims)
		claims["email_verified"] = false
		if _, err := client.VerifyIDToken(t.Context(), signedToken(t, key, kid, claims)); err == nil {
			t.Fatal("unverified email accepted")
		}
	})
}

func copyClaims(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestAuthURLContainsPKCEAndState(t *testing.T) {
	c := &GoogleOAuthClient{ClientID: "cid", RedirectURI: "https://absensi.bykami.id/api/v1/auth/google/callback"}
	u := c.AuthURL("state123", "verifier456")
	if u == "" {
		t.Fatal("empty auth url")
	}
	for _, want := range []string{"client_id=cid", "state=state123", "code_challenge_method=S256", "redirect_uri="} {
		if !contains(u, want) {
			t.Errorf("auth URL missing %q: %s", want, u)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
