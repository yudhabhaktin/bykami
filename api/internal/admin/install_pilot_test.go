package admin_test

import (
	"context"
	"html"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

// With no stable release assigned yet, the install page still has to give the
// first (pilot) booth a way in: it offers the pilot release and a pinned
// installer command that uses -ReleaseDir/-Version.
func TestInstallPageOffersPilotRelease(t *testing.T) {
	f := newFixture(t)
	svc := attendance.New(attendance.Config{DB: f.db})
	c, err := admin.New(f.ident, f.ledger, f.stamps, nil, nil, nil, nil, f.auth, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	c.ConfigureFleet(&booths.Fleet{DB: f.db, Releases: &releases.Poller{DB: f.db}}, svc)
	f.h = c.Handler()
	session := f.signIn(t)
	page := func(path string) string {
		t.Helper()
		w := f.get(t, path, session)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatalf("%s %d", path, w.Code)
		}
		return w.Body.String()
	}
	csrf := csrfFrom(t, page("/booths"))
	post := func(path string, form url.Values, status int) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf", csrf)
		w := f.post(t, path, form, session)
		if w.Code != status {
			t.Fatalf("%s = %d want %d: %.200s", path, w.Code, status, w.Body.String())
		}
		return w
	}
	post("/outlets", url.Values{
		"name": {"Pilot"}, "code": {"pilot-outlet"}, "latitude": {"-8.4"}, "longitude": {"114.1"},
		"timezone": {"Asia/Jakarta"}, "radius_meters": {"75"}, "max_accuracy_meters": {"100"},
		"checkin_open_before_minutes": {"60"},
	}, 303)
	list, err := svc.ListOutlets(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	loc := post("/booths", url.Values{"name": {"Booth Pilot"}, "outlet_id": {list[0].ID}}, 303).Header().Get("Location")
	boothID := strings.TrimPrefix(loc, "/booths/")
	if boothID == "" || boothID == loc {
		t.Fatalf("booth location %q", loc)
	}

	const base = "https://github.com/example/booth/releases/download/booth-v1.0.36/"
	const stem = "bykami-booth-1.0.36"
	digest := strings.Repeat("b", 64)
	if _, err = f.db.Exec(`INSERT INTO booth_releases(version,tag,min_secure_version,manifest,signature,url)
 VALUES('1.0.36','booth-v1.0.36','1.0.0',?,zeroblob(64),?)`, []byte(`{"files":[{"sha256":"`+digest+`"}]}`), base+stem+"-win-x64.zip"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec("INSERT INTO booth_release_channels(channel,version,assigned_by) VALUES('pilot','1.0.36','operator')"); err != nil {
		t.Fatal(err)
	}
	got := page("/booth-install")
	if !strings.Contains(got, "Rilis pilot 1.0.36") || !strings.Contains(got, "Belum ada rilis stabil") || strings.Contains(got, "Rilis stabil") || !strings.Contains(got, digest) {
		t.Fatal("pilot install page")
	}
	if !strings.Contains(got, `href="/booth-install/asset/`+stem+`-setup.exe"`) {
		t.Fatal("missing Setup.exe download link")
	}
	for _, suffix := range []string{"-installer.zip", "-win-x64.zip", ".manifest.json", ".manifest.sig", "-setup.exe"} {
		w := f.get(t, "/booth-install/asset/"+stem+suffix, session)
		if w.Code != 302 || w.Header().Get("Location") != base+stem+suffix {
			t.Fatalf("asset %s: %d %s", suffix, w.Code, w.Header().Get("Location"))
		}
	}
	// Enrollment code and pinned pilot command, still behind the manager
	// password confirmation.
	csrfForm := url.Values{"csrf": {csrf}, "scope_id": {boothID}, "password": {f.password}}
	w := post("/booth-install/code", csrfForm, 200)
	m := regexp.MustCompile(`name="reauth" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(m) != 2 {
		t.Fatal("missing reauth token")
	}
	w = post("/booth-install/code", url.Values{"scope_id": {boothID}, "reauth": {m[1]}}, 200)
	command := html.UnescapeString(w.Body.String())
	for _, want := range []string{base + stem + "-installer.zip", base + stem + "-win-x64.zip", base + stem + ".manifest.json", base + stem + ".manifest.sig", "-TimeZone 'SE Asia Standard Time'"} {
		if !strings.Contains(command, want) {
			t.Fatalf("pilot command missing %q", want)
		}
	}
	if !regexp.MustCompile(`-ReleaseDir \$dir -Version '1\.0\.36' -EnrollCode '[A-Z2-7]{8}'`).MatchString(command) {
		t.Fatal("pilot command shape")
	}
}
