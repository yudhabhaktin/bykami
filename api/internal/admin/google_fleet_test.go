package admin_test

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

func TestLoginGoogleButtonUsesIcon(t *testing.T) {
	f, _ := loginFixture(t)
	seedAdmins(t, f)
	page := f.get(t, "/", "")
	assertPage(t, page, 200, "Masuk dengan Google")
	for _, want := range []string{`class="google-btn"`, `viewBox="0 0 48 48"`, "#4285F4", "#EA4335", "#FBBC05", "#34A853"} {
		if !strings.Contains(page.Body.String(), want) {
			t.Fatalf("login page missing %s", want)
		}
	}
}

func TestFleetConfirmationWithGoogleReauth(t *testing.T) {
	f, g := loginFixture(t)
	seedAdmins(t, f)
	f.console.ConfigureFleet(&booths.Fleet{DB: f.db, Releases: &releases.Poller{DB: f.db}}, nil)
	f.h = f.console.Handler()
	token := signGoogle(t, f, true)

	// A manager who signed in with Google has no console password, so the
	// catalog form offers the Google confirmation instead of a password field.
	page := f.get(t, "/booth-settings?scope=global", token)
	assertPage(t, page, 200, "Konfirmasi dengan Google")
	if strings.Contains(page.Body.String(), `name="password"`) {
		t.Fatal("Google-only manager shown a password field")
	}
	csrf := csrfFrom(t, page.Body.String())
	body := `{"catalog":{"packages":[{"id":"mini","price_idr":45000}]}}`
	start := url.Values{"csrf": {csrf}, "scope": {"global"}, "scope_id": {""}, "body": {body}, "method": {"google"}}

	w := f.post(t, "/booth-settings", start, token)
	state := cookieNamed(w, stateName)
	if w.Code != 303 || state == "" || !strings.HasSuffix(w.Header().Get("Location"), "state="+state) {
		t.Fatalf("google start %d %q", w.Code, w.Header().Get("Location"))
	}
	// A different Google account cannot confirm the manager's action.
	g.Sub = "someone-else"
	assertPage(t, callback(t, f, state, state), 401, "tidak punya akses")
	g.Sub = "subject"

	w = f.post(t, "/booth-settings", start, token)
	state = cookieNamed(w, stateName)
	handoff := callback(t, f, state, state)
	assertPage(t, handoff, 200, "Identitas terkonfirmasi")
	m := regexp.MustCompile(`href="(/fleet-confirm\?reauth=[^"]+)"`).FindStringSubmatch(html.UnescapeString(handoff.Body.String()))
	if len(m) != 2 {
		t.Fatal("missing fleet confirm handoff")
	}
	confirm := f.get(t, m[1], token)
	assertPage(t, confirm, 200, "Terbitkan katalog dan harga")
	tok := regexp.MustCompile(`name="reauth" value="([^"]+)"`).FindStringSubmatch(confirm.Body.String())
	if len(tok) != 2 {
		t.Fatal("missing reauth token")
	}
	// A changed payload does not match the confirmed grant.
	tampered := url.Values{"csrf": {csrf}, "scope": {"global"}, "scope_id": {""}, "body": {`{"catalog":{"packages":[{"id":"a","price_idr":1}]}}`}, "reauth": {tok[1]}}
	if w := f.post(t, "/booth-settings", tampered, token); w.Code != 403 {
		t.Fatalf("tampered confirmation accepted: %d", w.Code)
	}
	ok := url.Values{"csrf": {csrf}, "scope": {"global"}, "scope_id": {""}, "body": {body}, "reauth": {tok[1]}}
	if w := f.post(t, "/booth-settings", ok, token); w.Code != 303 {
		t.Fatalf("confirmation %d %s", w.Code, w.Body.String())
	}
	if countRows(t, f, `SELECT count(*) FROM booth_configs WHERE scope='global' AND body LIKE '%"mini"%'`) != 1 {
		t.Fatal("catalog not published")
	}
	if f.post(t, "/booth-settings", ok, token).Code != 403 {
		t.Fatal("reauth token reused")
	}
	if f.get(t, m[1], token).Code != 403 {
		t.Fatal("confirm page replayed")
	}
	// Without method=google a Google-only manager is told what is required.
	noMethod := url.Values{"csrf": {csrf}, "scope": {"global"}, "scope_id": {""}, "body": {body}}
	if w := f.post(t, "/booth-settings", noMethod, token); w.Code != 403 || !strings.Contains(w.Body.String(), "Google") {
		t.Fatalf("missing Google confirmation hint: %d %s", w.Code, w.Body.String())
	}
}
