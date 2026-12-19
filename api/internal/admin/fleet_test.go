package admin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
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
	if !strings.Contains(page("/booth-settings"), "Konfigurasi JSON") {
		t.Fatal("missing global editor")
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
		if form.Get("scope_id") != "" && !strings.Contains(w.Body.String(), `name="scope_id" value="`+form.Get("scope_id")+`"`) {
			t.Fatal("missing booth in confirmation")
		}
		if form.Get("body") != "" && !strings.Contains(w.Body.String(), `name="body"`) {
			t.Fatal("missing body in confirmation")
		}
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
	install := "/booth-install"
	code := install + "/code"
	assets := install + "/asset/"
	if !strings.Contains(page(install), "Belum ada rilis booth.") || f.get(t, install, "").Code != 303 || f.get(t, assets+"x", "").Code != 303 {
		t.Fatal("empty or anonymous install")
	}
	const base = "https://github.com/example/booth/releases/download/booth-v1.2.3/"
	const stem = "bykami-booth-1.2.3"
	digest := strings.Repeat("a", 64)
	_, err = f.db.Exec(`INSERT INTO booth_releases(version,tag,min_secure_version,manifest,signature,url)
 VALUES('1.2.3','booth-v1.2.3','1.1.0',?,zeroblob(64),?)`, []byte(`{"files":[{"sha256":"`+digest+`"}]}`), base+stem+"-win-x64.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec("INSERT INTO booth_release_channels(channel,version,assigned_by) VALUES('stable','1.2.3','operator')"); err != nil {
		t.Fatal(err)
	}
	if got := page(install); !strings.Contains(got, digest) || !strings.Contains(got, "1.1.0") || !strings.Contains(got, "Desk") {
		t.Fatal("stable release")
	}
	for _, suffix := range []string{"-installer.zip", "-win-x64.zip", ".manifest.json", ".manifest.sig"} {
		w := f.get(t, assets+stem+suffix, session)
		if w.Code != 302 || w.Header().Get("Location") != base+stem+suffix {
			t.Fatal(suffix)
		}
	}
	for _, bad := range []string{"..%2Ffile", stem + ".zip", "bykami-booth-1.2.4-installer.zip", "https:%2F%2Fexample.org"} {
		if f.get(t, assets+bad, session).Code != 404 {
			t.Fatal(bad)
		}
	}
	selectBooth := url.Values{"scope_id": {strings.TrimPrefix(path, "/booths/")}}
	if f.post(t, code, selectBooth, session).Code != 403 {
		t.Fatal("code without CSRF")
	}
	post(code, selectBooth, 403)
	selectBooth.Set("reauth", confirm(code, selectBooth))
	post(code, url.Values{"scope_id": {"different"}, "reauth": {selectBooth.Get("reauth")}}, 403)
	result := post(code, selectBooth, 200)
	command := html.UnescapeString(result.Body.String())
	if result.Header().Get("Cache-Control") != "no-store" || !strings.Contains(command, base+stem+"-installer.zip") || !strings.Contains(command, "Expand-Archive") || !regexp.MustCompile(`install-booth.ps1'\) -EnrollCode '[A-Z2-7]{8}' -TimeZone 'SE Asia Standard Time'`).MatchString(command) {
		t.Fatal("install command")
	}
	post(code, selectBooth, 403)
	if strings.Contains(page(install), "Invoke-WebRequest") {
		t.Fatal("code repeated")
	}
	wa := "/whatsapp"
	if !strings.Contains(page(wa), "belum dikonfigurasi") {
		t.Fatal("missing setup hint")
	}
	var state atomic.Int32
	const qr = "data:image/png;base64,YQ=="
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /session/status":
			fmt.Fprintf(w, `{"data":{"connected":%t,"loggedIn":%t,"jid":"demo"}}`, state.Load() > 0, state.Load() == 2)
		case "GET /session/qr":
			if state.Load() == 3 {
				fmt.Fprint(w, `{"data":{"qrcode":""}}`)
				return
			}
			if state.Load() != 1 {
				t.Error("unexpected QR")
			}
			fmt.Fprintf(w, `{"data":{"QRCode":%q}}`, qr)
		case "POST /session/connect":
			state.Store(1)
		case "POST /session/logout":
			state.Store(0)
		case "POST /chat/send/text":
			var msg struct{ Phone, Body string }
			if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Phone != "6281234567890" || msg.Body != "Lihat https://gallery.bykami.id/g/contoh" {
				t.Error("test payload")
			}
			if state.Load() != 2 {
				http.Error(w, "upstream", 503)
			}
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	fleet.Sender = booths.NewWuzAPI(server.URL, "fixture", server.Client())
	waPosts := []string{wa + "/connect", wa + "/logout", wa + "/template", wa + "/test"}
	for _, target := range waPosts {
		if f.post(t, target, url.Values{}, session).Code != 403 {
			t.Fatal("missing CSRF check", target)
		}
	}
	if !strings.Contains(page(wa), "Mulai sesi") {
		t.Fatal("start")
	}
	post(wa+"/connect", url.Values{}, 303)
	pairing := f.get(t, wa, session)
	if pairing.Header().Get("Cache-Control") != "no-store" || pairing.Header().Get("Refresh") == "" || !strings.Contains(pairing.Body.String(), qr) || strings.Contains(pairing.Body.String(), server.URL) {
		t.Fatal("pairing")
	}
	status := f.get(t, wa+"/status", session)
	if status.Code != 200 || status.Header().Get("Cache-Control") != "no-store" || strings.TrimSpace(status.Body.String()) != `{"configured":true,"connected":true,"loggedIn":false,"jid":"demo"}` {
		t.Fatal("status")
	}
	if f.get(t, wa+"?edit=1", session).Header().Get("Refresh") != "" {
		t.Fatal("editing refresh")
	}
	state.Store(3)
	if !strings.Contains(page(wa), "Mencoba menyiapkan QR") {
		t.Fatal("QR pending")
	}
	state.Store(2)
	if got := page(wa); strings.Contains(got, qr) || !strings.Contains(got, "WhatsApp terhubung") {
		t.Fatal("logged in")
	}
	checkFlash := func(target string, form url.Values, want string) {
		t.Helper()
		loc := post(wa+target, form, 303).Header().Get("Location")
		if !strings.Contains(page(loc), want) {
			t.Fatal("flash", target)
		}
	}
	checkFlash("/template", url.Values{"body": {"bad"}}, "Sertakan")
	save := url.Values{"body": {"Lihat {link}"}}
	post(wa+"/template", save, 403)
	save.Set("reauth", confirm(wa+"/template", save))
	post(wa+"/template", url.Values{"body": {"modified {link}"}, "reauth": {save.Get("reauth")}}, 403)
	checkFlash("/template", save, "Pesan disimpan")
	checkFlash("/test", url.Values{"phone": {"bad"}}, "tidak valid")
	number := url.Values{"phone": {"081234567890"}}
	checkFlash("/test", number, "Pesan uji dikirim")
	post(wa+"/logout", url.Values{}, 403)
	post(wa+"/logout", url.Values{"reauth": {confirm(wa+"/logout", url.Values{})}}, 303)
	if state.Load() != 0 {
		t.Fatal("logout")
	}
	checkFlash("/test", number, "Permintaan gagal")
	if _, err = f.db.Exec("UPDATE admin_credentials SET can_manage=0"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page(install), code) || f.get(t, assets+stem+"-installer.zip", session).Code != 302 {
		t.Fatal("staff install")
	}
	post(code, selectBooth, 403)
	for _, target := range waPosts {
		post(target, url.Values{}, 403)
	}
	if f.get(t, wa, session).Code != 403 || f.get(t, wa+"/status", session).Code != 403 || strings.Contains(page("/booths"), wa) {
		t.Fatal("staff WhatsApp access")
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
