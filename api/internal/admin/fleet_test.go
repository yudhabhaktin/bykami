package admin_test

import (
	"context"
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

func TestFleetConsole(t *testing.T) {
	f := newFixture(t)
	svc := attendance.New(attendance.Config{DB: f.db})
	c, err := admin.New(f.ident, f.ledger, f.stamps, nil, nil, nil, nil, f.auth, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	fleet := &booths.Fleet{DB: f.db, Releases: &releases.Poller{DB: f.db}}
	c.ConfigureFleet(fleet, svc)
	f.h = c.Handler()
	session := f.signIn(t)
	page := func(path string) string {
		t.Helper()
		w := f.get(t, path, session)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatalf("%s %d incomplete page", path, w.Code)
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
	for _, path := range []string{"/outlets", "/booth-releases", "/booth-vendor", "/booth-settings"} {
		page(path)
	}
	in := url.Values{"name": {"Test"}, "code": {"test-id"}, "latitude": {"-7"}, "longitude": {"112"}, "timezone": {"Asia/Jakarta"}, "active": {"yes"}}
	post("/outlets", in, 303)
	ctx := context.Background()
	list, err := svc.ListOutlets(ctx)
	if err != nil || len(list) != 1 || len(list[0].Shifts) != 1 {
		t.Fatal(list, err)
	}
	id := list[0].ID
	in.Set("name", "Edited")
	post("/outlets/"+id, in, 303)
	if !strings.Contains(page("/outlets"), "Edited") {
		t.Fatal("missing edit")
	}
	post("/outlets/"+id+"/delete", url.Values{"confirm": {"yes"}}, 303)
	post("/outlets", in, 303)
	list, err = svc.ListOutlets(ctx)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	path := post("/booths", url.Values{"name": {"Desk"}, "outlet_id": {list[0].ID}}, 303).Header().Get("Location")
	badCode := "NEW_CODE"
	if _, err = svc.UpdateOutlet(ctx, "", list[0].ID, attendance.OutletInput{Code: &badCode}); err == nil {
		t.Fatal("linked outlet accepted incompatible code")
	}
	if !strings.Contains(page(path), "Desk") {
		t.Fatal("detail")
	}
	post("/outlets/"+list[0].ID+"/delete", url.Values{"confirm": {"yes"}}, 409)
	confirm := func(target string, form url.Values) string {
		t.Helper()
		form.Set("password", f.password)
		w := post(target, form, 200)
		match := regexp.MustCompile(`name="reauth" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
		if len(match) != 2 {
			t.Fatal("missing reauth token")
		}
		return match[1]
	}
	post(path+"/enroll", url.Values{}, 403)
	token := confirm(path+"/enroll", url.Values{})
	post(path+"/revoke", url.Values{"reauth": {token}}, 403)
	post(path+"/enroll", url.Values{"reauth": {token}}, 200)
	post(path+"/enroll", url.Values{"reauth": {token}}, 403)
	prices := url.Values{"scope": {"global"}, "body": {`{"catalog":{"packages":[{"id":"a","price_idr":10000}]}}`}}
	post("/booth-settings", prices, 403)
	prices.Set("reauth", confirm("/booth-settings", prices))
	post("/booth-settings", prices, 303)
	post(path+"/commands", url.Values{"kind": {"collect_diagnostics"}}, 303)
	var cmd string
	if err = f.db.QueryRow("SELECT id FROM booth_commands").Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec(`INSERT INTO booth_diagnostics(command_id,booth_id,blob) SELECT id,booth_id,x'616263' FROM booth_commands`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page(path), cmd) {
		t.Fatal("missing download link")
	}
	if _, err = f.db.Exec("UPDATE admin_credentials SET can_manage=0"); err != nil {
		t.Fatal(err)
	}
	if f.get(t, "/outlets", session).Code != 403 {
		t.Fatal("staff opened outlets")
	}
	if got := f.get(t, "/booth-diagnostics/"+cmd, session); got.Code != 200 || got.Body.String() != "abc" {
		t.Fatal("download")
	}
	post(path+"/enroll", url.Values{}, 403)
	post(path+"/commands", url.Values{"kind": {"reboot"}}, 403)
	post(path+"/commands", url.Values{"kind": {"doctor"}, "force": {"yes"}}, 403)
	post(path+"/commands", url.Values{"kind": {"doctor"}}, 303)
	post("/booth-settings", prices, 403)
	post("/booth-settings", url.Values{"scope": {"global"}, "body": {`{"features":null}`}}, 403)
	post("/booth-settings", url.Values{"scope": {"global"}, "body": {`{"texts":{"welcome":"Hello"}}`}}, 303)
	if strings.Contains(page("/booth-settings"), "pin_hash") {
		t.Fatal("staff can see PIN hashes")
	}
}
