package attendance

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GoogleIdentity is what a verified Google ID token establishes about a person.
// Only these five facts are kept; the ID token itself is never stored.
type GoogleIdentity struct {
	Sub           string
	Email         string
	Name          string
	Picture       string
	EmailVerified bool
}

// GoogleOAuth is the seam the HTTP layer and tests share: a URL to send the
// browser to, and an exchange that turns the callback's code into a verified
// identity. The production implementation talks to accounts.google.com.
type GoogleOAuth interface {
	AuthURL(state, codeVerifier string) string
	Exchange(ctx context.Context, code, codeVerifier string) (GoogleIdentity, error)
}

// GoogleOAuthClient is the Google OAuth 2.0 / OpenID Connect client. It is a
// confidential web client using the authorization-code flow with PKCE
// (S256). The ID token is verified locally against Google's published JWKS;
// the access token is never used for anything.
type GoogleOAuthClient struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string

	HTTP *http.Client
	Now  func() time.Time

	// Endpoints are fields so the verification tests can point them at an
	// httptest server. Empty means Google's real ones.
	AuthURLBase string
	TokenURL    string
	JWKSURL     string

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	keysExp time.Time
}

const (
	googleAuthEndpoint  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenEndpoint = "https://oauth2.googleapis.com/token"
	googleJWKS          = "https://www.googleapis.com/oauth2/v3/certs"
)

func (g *GoogleOAuthClient) clock() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *GoogleOAuthClient) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return http.DefaultClient
}

// AuthURL builds the URL the browser is redirected to. PKCE means the code
// alone is not enough to exchange it; the verifier stays in an HttpOnly cookie.
func (g *GoogleOAuthClient) AuthURL(state, codeVerifier string) string {
	base := g.AuthURLBase
	if base == "" {
		base = googleAuthEndpoint
	}
	sum := sha256.Sum256([]byte(codeVerifier))
	q := url.Values{}
	q.Set("client_id", g.ClientID)
	q.Set("redirect_uri", g.RedirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")
	return base + "?" + q.Encode()
}

// Exchange swaps the authorization code for tokens and verifies the ID token.
func (g *GoogleOAuthClient) Exchange(ctx context.Context, code, codeVerifier string) (GoogleIdentity, error) {
	tokenURL := g.TokenURL
	if tokenURL == "" {
		tokenURL = googleTokenEndpoint
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", g.ClientID)
	form.Set("client_secret", g.ClientSecret)
	form.Set("redirect_uri", g.RedirectURI)
	form.Set("grant_type", "authorization_code")
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("google oauth: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := g.client().Do(req)
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("google oauth: token request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("google oauth: read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return GoogleIdentity{}, fmt.Errorf("google oauth: token endpoint answered %s", resp.Status)
	}
	var payload struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return GoogleIdentity{}, fmt.Errorf("google oauth: decode token response: %w", err)
	}
	if payload.IDToken == "" {
		return GoogleIdentity{}, errors.New("google oauth: no id_token in response")
	}
	return g.VerifyIDToken(ctx, payload.IDToken)
}

// VerifyIDToken checks the signature (RS256, against Google's JWKS) and the
// standard claims of an OpenID Connect ID token: issuer, audience, expiry,
// issued-at, and a verified email address.
func (g *GoogleOAuthClient) VerifyIDToken(ctx context.Context, raw string) (GoogleIdentity, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return GoogleIdentity{}, errors.New("google oauth: malformed id_token")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return GoogleIdentity{}, errors.New("google oauth: bad id_token header")
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return GoogleIdentity{}, errors.New("google oauth: bad id_token payload")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return GoogleIdentity{}, errors.New("google oauth: bad id_token signature")
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return GoogleIdentity{}, errors.New("google oauth: bad id_token header json")
	}
	if header.Alg != "RS256" || header.Kid == "" {
		return GoogleIdentity{}, errors.New("google oauth: unsupported id_token algorithm")
	}

	key, err := g.signingKey(ctx, header.Kid)
	if err != nil {
		return GoogleIdentity{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return GoogleIdentity{}, errors.New("google oauth: id_token signature does not verify")
	}

	var claims struct {
		Iss           string          `json:"iss"`
		Aud           json.RawMessage `json:"aud"`
		Sub           string          `json:"sub"`
		Email         string          `json:"email"`
		EmailVerified bool            `json:"email_verified"`
		Name          string          `json:"name"`
		Picture       string          `json:"picture"`
		Exp           json.Number     `json:"exp"`
		Iat           json.Number     `json:"iat"`
	}
	dec := json.NewDecoder(strings.NewReader(string(payloadJSON)))
	dec.UseNumber()
	if err := dec.Decode(&claims); err != nil {
		return GoogleIdentity{}, errors.New("google oauth: bad id_token claims")
	}
	if claims.Iss != "accounts.google.com" && claims.Iss != "https://accounts.google.com" {
		return GoogleIdentity{}, errors.New("google oauth: unexpected issuer")
	}
	if !audienceMatches(claims.Aud, g.ClientID) {
		return GoogleIdentity{}, errors.New("google oauth: unexpected audience")
	}
	now := g.clock()
	exp, err := int64Claim(claims.Exp)
	if err != nil || now.Unix() >= exp {
		return GoogleIdentity{}, errors.New("google oauth: id_token expired")
	}
	if iat, err := int64Claim(claims.Iat); err == nil && iat > now.Unix()+120 {
		return GoogleIdentity{}, errors.New("google oauth: id_token issued in the future")
	}
	if claims.Sub == "" || claims.Email == "" || !claims.EmailVerified {
		return GoogleIdentity{}, errors.New("google oauth: no verified email on id_token")
	}
	return GoogleIdentity{
		Sub:           claims.Sub,
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		Name:          strings.TrimSpace(claims.Name),
		Picture:       claims.Picture,
		EmailVerified: true,
	}, nil
}

func int64Claim(n json.Number) (int64, error) {
	if n == "" {
		return 0, errors.New("missing numeric claim")
	}
	return strconv.ParseInt(n.String(), 10, 64)
}

func audienceMatches(raw json.RawMessage, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == want
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, a := range list {
			if a == want {
				return true
			}
		}
	}
	return false
}

func (g *GoogleOAuthClient) signingKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if k, ok := g.keys[kid]; ok && now.Before(g.keysExp) {
		return k, nil
	}
	if err := g.fetchKeysLocked(ctx); err != nil {
		// If the cache is stale but has the key, keep trusting it rather than
		// turning a JWKS fetch hiccup into a login outage.
		if k, ok := g.keys[kid]; ok {
			return k, nil
		}
		return nil, err
	}
	if k, ok := g.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("google oauth: unknown id_token signing key")
}

func (g *GoogleOAuthClient) fetchKeysLocked(ctx context.Context) error {
	url := g.JWKSURL
	if url == "" {
		url = googleJWKS
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("google oauth: jwks request: %w", err)
	}
	resp, err := g.client().Do(req)
	if err != nil {
		return fmt.Errorf("google oauth: jwks fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("google oauth: jwks endpoint answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return fmt.Errorf("google oauth: read jwks: %w", err)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("google oauth: decode jwks: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		e := 0
		for _, b := range eBytes {
			e = e<<8 | int(b)
		}
		if e == 0 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
	}
	g.keys = keys
	// Respect Cache-Control: max-age, bounded so a broken header cannot pin
	// the cache forever or force a fetch on every login.
	ttl := time.Hour
	if cc := resp.Header.Get("Cache-Control"); cc != "" {
		for _, part := range strings.Split(cc, ",") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "max-age=") {
				if secs, err := strconv.Atoi(strings.TrimPrefix(part, "max-age=")); err == nil && secs > 0 {
					ttl = time.Duration(secs) * time.Second
				}
			}
		}
	}
	if ttl < 5*time.Minute {
		ttl = 5 * time.Minute
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	g.keysExp = g.clock().Add(ttl)
	return nil
}

// RandomURLToken returns n random bytes as unpadded base64url.
func RandomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hexSHA256 is the session-token hash stored in attendance_sessions.
func hexSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum[:])
}
