package admin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

func outletForm() url.Values {
	return url.Values{"code": {"QA-1"}, "name": {"Outlet <QA>"}, "maps_url": {"https://www.google.com/maps/@-8.21,114.37,17z"}, "radius_meters": {"75"}, "max_accuracy_meters": {"100"}, "checkin_open_before_minutes": {"60"}, "timezone": {"Asia/Jakarta"}}
}

func TestOutletAccess(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(t)
	if f.get(t, "/outlets", cookie).Code != 404 || strings.Contains(f.get(t, "/customers", cookie).Body.String(), `href="/outlets"`) {
		t.Fatal("nil service enabled")
	}
	f, _ = loginFixture(t)
	seedAdmins(t, f)
	kasir := signInNonManager(t, f)
	if strings.Contains(f.get(t, "/customers", kasir).Body.String(), `href="/outlets"`) {
		t.Fatal("staff navigation")
	}
	manager := signGoogle(t, f, true)
	for _, path := range []string{"/outlets", "/outlets/id"} {
		if w := f.get(t, path, ""); w.Code != 303 || w.Header().Get("Location") != "/" {
			t.Fatal("anonymous", w.Code)
		}
		if f.get(t, path, kasir).Code != 403 {
			t.Fatal("staff", path)
		}
	}
	for _, path := range []string{"/outlets", "/outlets/id", "/outlets/id/active", "/outlets/id/delete", "/outlets/id/shifts", "/outlets/id/shifts/s", "/outlets/id/shifts/s/delete"} {
		if f.post(t, path, nil, manager).Code != 403 {
			t.Fatal("missing CSRF", path)
		}
		if f.post(t, path, nil, kasir).Code != 403 {
			t.Fatal("staff post", path)
		}
	}
	w := f.get(t, "/outlets", manager)
	assertPage(t, w, 200, ">Outlet</a>")
	form := outletForm()
	form.Set("csrf", csrfFrom(t, w.Body.String()))
	if f.post(t, "/outlets", form, manager).Code != 303 || countRows(t, f, `SELECT count(*) FROM attendance_audit_logs WHERE actor_user_id='person' AND action='outlet.create'`) != 1 {
		t.Fatal("linked actor")
	}
}

func TestOutletLifecycle(t *testing.T) {
	f := newFixture(t)
	svc := attendance.New(attendance.Config{DB: f.db})
	f.console.Attendance = svc
	f.h = f.console.Handler()
	seedAdmins(t, f)
	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/outlets", cookie).Body.String())
	post := func(path string, v url.Values, want string) {
		t.Helper()
		v.Set("csrf", csrf)
		w := f.post(t, path, v, cookie)
		loc, err := w.Result().Location()
		if err != nil || w.Code != 303 {
			t.Fatalf("%s status %d", path, w.Code)
		}
		if want == "" && loc.Query().Get("ok") != "1" || want != "" && !strings.Contains(loc.Query().Get("err"), want) {
			t.Fatalf("%s: %v", path, loc)
		}
	}
	form := outletForm()
	form.Set("code", "BAD_CODE")
	post("/outlets", form, "Gunakan huruf")
	form.Set("code", "QA-1")
	form.Set("radius_meters", "0")
	post("/outlets", form, "Radius")
	form.Set("radius_meters", "10000")
	shift := url.Values{"shift_name": {"Pagi"}, "start_time": {"08:00"}, "end_time": {"13:00"}, "grace_minutes": {"10"}, "days[]": {"1", "7"}}
	for k, v := range shift {
		form[k] = v
	}
	post("/outlets", form, "")
	ctx := t.Context()
	token, _, err := svc.CreateSession(ctx, attendance.User{ID: "person", Role: attendance.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/admin/outlets", nil)
	req.AddCookie(&http.Cookie{Name: "bykami-attendance", Value: token})
	resp := httptest.NewRecorder()
	svc.Handler().ServeHTTP(resp, req)
	var result struct{ Items []attendance.Outlet }
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &result) != nil || len(result.Items) != 1 {
		t.Fatal("PWA", resp.Code)
	}
	o := result.Items[0]
	if len(o.Shifts) != 1 || o.Shifts[0].Name != "Pagi" || len(o.Shifts[0].Days) != 2 || o.Latitude != -8.21 || o.RadiusMeters != 10000 {
		t.Fatalf("PWA data: %+v", o)
	}
	base := "/outlets/" + o.ID
	for _, path := range []string{"/outlets", base} {
		w := f.get(t, path, cookie)
		body := w.Body.String()
		for _, s := range []string{"Outlet &lt;QA&gt;", "www.google.com/maps?q=-8.21,114.37", "www.openstreetmap.org/", "</html>"} {
			if !strings.Contains(body, s) {
				t.Errorf("%s missing %s", path, s)
			}
		}
		if strings.Contains(body, "<script") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Fatal("CSP")
		}
	}
	if countRows(t, f, `SELECT COUNT(*) FROM attendance_audit_logs WHERE actor_user_id='admin:`+operatorLabel+`' AND action='outlet.create'`) != 1 {
		t.Fatal("audit")
	}
	form.Set("latitude", "-1")
	form.Set("longitude", "120")
	form.Set("name", "Baru")
	post(base, form, "")
	post(base+"/active", url.Values{"active": {"0"}}, "")
	updated, err := svc.OutletByID(ctx, o.ID)
	if err != nil || updated.IsActive || updated.Name != "Baru" || updated.Latitude != -1 {
		t.Fatal("edit or toggle")
	}
	confirm := url.Values{"confirm": {"yes"}}
	shifts := base + "/shifts"
	first := shifts + "/" + o.Shifts[0].ID
	post(first+"/delete", confirm, "satu shift aktif")
	shift.Set("shift_name", "Siang")
	shift.Set("start_time", "12:00")
	post(shifts, shift, "")
	list, err := svc.ListShifts(ctx, o.ID)
	if err != nil || len(list) != 2 {
		t.Fatal("add")
	}
	second := shifts + "/" + list[1].ID
	shift.Set("shift_name", "Sore")
	post(second, shift, "")
	list, err = svc.ListShifts(ctx, o.ID)
	if err != nil || list[1].Name != "Sore" {
		t.Fatal("edit")
	}
	post(second+"/delete", confirm, "")
	post(base+"/delete", url.Values{}, "Centang")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO attendance_shift_staff(shift_id,user_id) VALUES(?,'person')`, o.Shifts[0].ID)
	post(base+"/delete", confirm, "staf")
	exec("DELETE FROM attendance_shift_staff")
	exec(`INSERT INTO attendance_outlet_assignments(outlet_id,user_id) VALUES(?,'person')`, o.ID)
	post(base+"/delete", confirm, "staf")
	exec("DELETE FROM attendance_outlet_assignments")
	exec(`INSERT INTO attendance_logs(id,user_id,outlet_id,attendance_date,server_timestamp_utc,latitude,longitude,gps_accuracy_meters,distance_meters,scheduled_shift_start,grace_minutes_snapshot,photo_expires_at,coverage_shift_ids)
 VALUES('log','person',?,'2026-12-19',1,0,0,1,0,'08:00',0,2,?)`, o.ID, o.Shifts[0].ID)
	post(first+"/delete", confirm, "riwayat")
	post(base+"/delete", confirm, "riwayat")
	exec("DELETE FROM attendance_logs")
	exec("CREATE TABLE used_outlets(id TEXT REFERENCES outlets(id))")
	exec("INSERT INTO used_outlets VALUES(?)", o.ID)
	post(base+"/delete", confirm, "booth/ruangan")
	exec("DELETE FROM used_outlets")
	post(base+"/delete", confirm, "")
	if countRows(t, f, "SELECT count(*) FROM outlets") != 0 || countRows(t, f, "SELECT count(*) FROM attendance_audit_logs WHERE action='outlet.delete'") != 1 {
		t.Fatal("delete")
	}
}

func TestOutletLegacyCodeAndStaffVisibility(t *testing.T) {
	f, _ := loginFixture(t)
	svc := f.console.Attendance
	ctx := t.Context()
	o, err := svc.CreateOutlet(ctx, "", attendance.OutletInput{Code: new("QA_OLD"), Name: new("Old")})
	if err != nil {
		t.Fatal(err)
	}
	actor := "admin:" + operatorLabel
	user, err := svc.CreateUser(ctx, actor, attendance.UserInput{Email: new("qa@example.org"), ShiftIDs: &[]string{o.Shifts[0].ID}})
	if err != nil || user.ApprovedBy != "" {
		t.Fatal("console approval", err)
	}
	user, err = svc.UpdateUser(ctx, actor, user.ID, attendance.UserInput{FullName: new("QA")})
	if err != nil || user.ApprovedBy != "" {
		t.Fatal("console update", err)
	}
	token, _, err := svc.CreateSession(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	today := func() []attendance.TodayOutlet {
		req := httptest.NewRequest("GET", "/api/v1/staff/today", nil)
		req.AddCookie(&http.Cookie{Name: "bykami-attendance", Value: token})
		resp := httptest.NewRecorder()
		svc.Handler().ServeHTTP(resp, req)
		var result attendance.StaffToday
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &result) != nil {
			t.Fatal("staff response", resp.Code)
		}
		return result.Outlets
	}
	cookie := f.signIn(t)
	base := "/outlets/" + o.ID
	w := f.get(t, base, cookie)
	assertPage(t, w, 200, "Kode lama")
	form := outletForm()
	form.Set("csrf", csrfFrom(t, w.Body.String()))
	form.Set("code", "QA_OLD")
	form.Set("name", "New")
	if f.post(t, base, form, cookie).Header().Get("Location") != base+"?ok=1" {
		t.Fatal("edit legacy")
	}
	if len(today()) != 1 {
		t.Fatal("active outlet missing")
	}
	form.Set("active", "0")
	if f.post(t, base+"/active", form, cookie).Code != 303 || len(today()) != 0 {
		t.Fatal("inactive outlet visible")
	}
}

func TestOutletApps(t *testing.T) {
	f, _ := staffFixture(t)
	manager := f.signIn(t)
	o := seedStaffOutlet(t, f)
	path := "/outlets/" + o.ID
	w := f.get(t, path, manager)
	for _, part := range []string{"Profil outlet", "<h2>Absensi</h2>", "Belum ada aplikasi lain yang terpasang di outlet ini."} {
		assertPage(t, w, 200, part)
	}
	if _, err := f.db.Exec(`INSERT INTO outlet_apps(outlet_id,app,enabled,settings,updated_at,updated_by) VALUES(?, 'booth',0,'{"privateSetting":1}',1,'a<b'),(?, 'other',1,'{}',1,'test')`, o.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	w = f.get(t, path, manager)
	assertPage(t, w, 200, "booth · nonaktif · diubah 1970-01-01 00:00 UTC oleh a&lt;b")
	assertPage(t, w, 200, "other · aktif")
	if strings.Contains(w.Body.String(), "privateSetting") {
		t.Fatal("exposed settings")
	}
	err := f.console.Attendance.DeleteOutlet(t.Context(), "test", o.ID)
	if e, ok := err.(*attendance.APIError); !ok || e.Code != "OUTLET_HAS_APPS" {
		t.Fatal(err)
	}
	w = f.post(t, path+"/delete", url.Values{"confirm": {"yes"}, "csrf": {csrfFrom(t, w.Body.String())}}, manager)
	if _, q := redirectQuery(t, w); !strings.Contains(q.Get("err"), "aplikasi terpasang") {
		t.Error("missing app warning")
	}
}
