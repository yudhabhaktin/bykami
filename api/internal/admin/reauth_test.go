package admin

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
)

func TestReauthScopeAndLifetime(t *testing.T) {
	c := Console{reauthTokens: make(map[string]reauthGrant)}
	req := func(token, key, path string) *http.Request {
		r := httptest.NewRequest("POST", "/operators/"+path, strings.NewReader(url.Values{"label": {"staff"}, "reauth": {key}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		return r
	}
	before := time.Now()
	u, _ := url.Parse(c.confirmURL(sessionDigest(req("one", "", "email")), "email", "staff", ""))
	key := u.Query().Get("reauth")
	grant := c.reauthTokens[key]
	if grant.expires.Before(before.Add(120*time.Second)) || grant.expires.After(time.Now().Add(120*time.Second)) {
		t.Fatal("TTL")
	}
	if c.consumeReauthToken(req("two", key, "email")) || c.consumeReauthToken(req("one", key, "enable")) {
		t.Fatal("wrong scope")
	}
	grant.expires = before
	c.reauthTokens[key] = grant
	if c.consumeReauthToken(req("one", key, "email")) {
		t.Fatal("expired grant")
	}
	if actorFor(adminauth.Credential{Label: "operator"}) != "admin:operator" || actorFor(adminauth.Credential{AttendanceUserID: "linked"}) != "linked" {
		t.Fatal("actor attribution")
	}
}
