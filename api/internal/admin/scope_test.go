package admin_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

type scopedFixture struct {
	fixture
	a, b                      attendance.Outlet
	manager, operator, scoped string
	person                    attendance.User
}

func newScoped(t *testing.T) scopedFixture {
	t.Helper()
	f, _ := staffFixture(t)
	f.console.ConfigureFleet(&booths.Fleet{DB: f.db, Releases: &releases.Poller{DB: f.db}}, f.console.Attendance)
	f.h = f.console.Handler()
	a := seedStaffOutlet(t, f)
	b, err := f.console.Attendance.CreateOutlet(t.Context(), "admin:setup", attendance.OutletInput{Code: new("BBB"), Name: new("Outside Outlet")})
	if err != nil {
		t.Fatal(err)
	}
	u := createStaff(t, f, "shop@example.org", "Scoped Person", "STAFF", "ACTIVE", a.Shifts[0].ID)
	manager := f.signIn(t)
	path := "/staff/" + u.ID
	w := f.get(t, path, manager)
	assertPage(t, w, 200, "Akses outlet (konsol)")
	expectStaffRedirect(t, f.post(t, path+"/grants", url.Values{"csrf": {csrfFrom(t, w.Body.String())}, "outlets[]": {a.ID}}, manager), path, "1", "")
	return scopedFixture{f, a, b, manager, signInNonManager(t, f), signGoogle(t, f, true), u}
}

func response(w *httptest.ResponseRecorder) string {
	if w.Code == 303 {
		loc, _ := url.Parse(w.Header().Get("Location"))
		return "303:" + loc.Path
	}
	return fmt.Sprint(w.Code)
}
func TestConsoleRouteMatrix(t *testing.T) {
	f := newScoped(t)
	csrf := staffCSRF(t, f.fixture, f.scoped, "/staff")
	patterns := f.console.RoutePatterns()
	for _, want := range []string{
		"GET /customers", "GET /stamps", "GET /bookings", "GET /frames", "GET /master-data",
		"GET /settings", "GET /outlets", "POST /outlets/{id}/rooms", "GET /staff",
		"POST /staff/{id}/grants", "GET /attendance", "GET /operators", "GET /operators/reauth",
		"GET /akun", "POST /logout", "GET /password/set",
		"GET /booth-install", "GET /whatsapp", "GET /booths", "GET /booth-releases", "GET /booth-vendor",
	} {
		if !slices.Contains(patterns, want) {
			t.Errorf("route matrix missing %s", want)
		}
	}
	var actual strings.Builder
	for _, pattern := range patterns {
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.ReplaceAll(path, "{$}", "")
		if strings.HasPrefix(path, "/outlets/") {
			path = strings.ReplaceAll(path, "{id}", f.a.ID)
		}
		if strings.HasPrefix(path, "/staff/") {
			path = strings.ReplaceAll(path, "{id}", f.person.ID)
		}
		path = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "missing")
		if path == "/operators/reauth" {
			path += "?action=add"
		}
		fmt.Fprint(&actual, pattern)
		if method == "POST" {
			switch pattern {
			case "POST /login", "POST /auth/google/start", "POST /logout", "POST /bookings/{id}/cancel", "POST /outlets/{id}", "POST /outlets/{id}/shifts", "POST /outlets/{id}/shifts/{shift}", "POST /outlets/{id}/shifts/{shift}/delete", "POST /staff", "POST /staff/{id}", "POST /staff/{id}/revoke":
			default:
				if w := f.post(t, path, url.Values{"csrf": {csrf}}, f.scoped); w.Code != 403 || strings.TrimSpace(w.Body.String()) != "forbidden" {
					t.Errorf("%s reached handler with scoped CSRF", pattern)
				}
			}
		}
		for _, token := range []string{f.manager, f.operator, f.scoped, ""} {
			var w *httptest.ResponseRecorder
			if method == "POST" {
				// A role denial happens before form parsing. An authorized
				// principal reaches the handler and fails its CSRF check.
				body := strings.NewReader("probe=1")
				r := httptest.NewRequest(method, path, body)
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				if token != "" {
					r.AddCookie(&http.Cookie{Name: cookieName, Value: token})
				}
				w = httptest.NewRecorder()
				f.h.ServeHTTP(w, r)
				if token != "" && pattern != "POST /login" && pattern != "POST /auth/google/start" && w.Code != http.StatusForbidden {
					t.Errorf("%s accepted a tokenless POST as an authenticated principal: %d", pattern, w.Code)
				}
				if w.Code == 403 && body.Len() > 0 {
					fmt.Fprint(&actual, " 403:role")
					continue
				}
			} else {
				w = f.get(t, path, token)
			}
			if strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") && w.Code == 200 {
				const csp = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; font-src 'self'; form-action 'self' https://accounts.google.com; base-uri 'none'; frame-ancestors 'none'"
				if strings.Contains(strings.ToLower(w.Body.String()), "<script") || w.Header().Get("Content-Security-Policy") != csp {
					t.Errorf("unsafe page %s", pattern)
				}
			}
			fmt.Fprint(&actual, " ", response(w))
		}
		fmt.Fprintln(&actual)
	}
	// Columns are manager, operator, scoped and anonymous. POST probes omit
	// CSRF so every protected handler must refuse before changing data.
	want, err := os.ReadFile("testdata/routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != actual.String() {
		expected := strings.Split(string(want), "\n")
		for i, line := range strings.Split(actual.String(), "\n") {
			if i >= len(expected) || expected[i] != line {
				t.Errorf("unexpected route or response at line %d: %s", i+1, line)
			}
		}
		if len(expected) != strings.Count(actual.String(), "\n")+1 {
			t.Error("route count changed")
		}
	}
}

func TestScopedAccess(t *testing.T) {
	f := newScoped(t)
	for _, tc := range []struct{ token, nav string }{{f.scoped, "Booking Outlet Staf"}, {f.manager, "Pelanggan Stempel Booking Booth Instalasi WhatsApp Frame Master data Outlet Staf Kehadiran Pengaturan"}, {f.operator, "Pelanggan Stempel Booking Booth Instalasi Frame Master data Pengaturan"}} {
		w := f.get(t, "/bookings", tc.token)
		assertPage(t, w, 200, "Booking")
		_, nav, _ := strings.Cut(w.Body.String(), `aria-label="Navigasi utama">`)
		nav, _, _ = strings.Cut(nav, "</nav>")
		got := strings.Join(strings.Fields(regexp.MustCompile("<[^>]+>").ReplaceAllString(nav, " ")), " ")
		if got != tc.nav {
			t.Errorf("nav = %s", got)
		}
	}
	assertPage(t, f.get(t, "/akun", f.scoped), 200, f.a.Name)
	assertPage(t, f.get(t, "/operators", f.manager), 200, "Manajer outlet")
	assertPage(t, f.get(t, "/staff", f.manager), 200, "Manajer outlet · "+f.a.Code)
	csrf := staffCSRF(t, f.fixture, f.scoped, "/staff")
	post := func(path string, v url.Values, want int) {
		t.Helper()
		v.Set("csrf", csrf)
		w := f.post(t, path, v, f.scoped)
		if w.Code != want || want == 303 && !strings.Contains(w.Header().Get("Location"), "ok=1") {
			t.Fatalf("%s status %d", path, w.Code)
		}
	}
	a, b := f.a, f.b
	path := "/outlets/" + a.ID
	for _, p := range []string{"/outlets", "/staff", path, "/staff/" + f.person.ID} {
		w := f.get(t, p, f.scoped)
		assertPage(t, w, 200, "Manajer outlet")
		for _, bad := range []string{b.Name, "/operators", "Akses outlet (konsol)", "/rooms", "/grants", "/active", "Hapus outlet", "Tambah outlet"} {
			if strings.Contains(w.Body.String(), bad) {
				t.Errorf("%s leaked %s", p, bad)
			}
		}
	}
	if f.get(t, "/outlets/"+b.ID, f.scoped).Code != 404 {
		t.Fatal("outside outlet")
	}
	form := outletForm()
	form.Set("code", "ZZ")
	form.Set("is_active", "0")
	post(path, form, 303)
	saved, err := f.console.Attendance.OutletByID(t.Context(), a.ID)
	if err != nil || saved.Code != a.Code || !saved.IsActive || saved.Name != form.Get("name") {
		t.Fatal("profile", err)
	}
	post(path+"/shifts/"+b.Shifts[0].ID, url.Values{}, 403)
	post(path+"/rooms", url.Values{}, 403)
	post("/staff/"+f.person.ID+"/grants", url.Values{}, 403)
	post("/staff/"+f.person.ID, url.Values{"full_name": {"X"}}, 403)
	one, two, out := a.Shifts[0].ID, a.Shifts[1].ID, b.Shifts[0].ID
	both := createStaff(t, f.fixture, "both@example.org", "Both", "STAFF", "ACTIVE", one, out)
	outside := createStaff(t, f.fixture, "outside@example.org", "Hidden", "STAFF", "ACTIVE", out)
	pending := createStaff(t, f.fixture, "pending@example.org", "Pending hidden", "STAFF", "PENDING", one)
	for _, u := range []attendance.User{outside, pending} {
		if strings.Contains(f.get(t, "/staff", f.scoped).Body.String(), u.Email) || f.get(t, "/staff/"+u.ID, f.scoped).Code != 404 {
			t.Fatal("visible hidden user")
		}
	}
	staffList := f.get(t, "/staff", f.scoped).Body.String()
	for _, want := range []string{"Aktif (2)", "Nonaktif (0)", "Semua (2)"} {
		if !strings.Contains(staffList, want) {
			t.Fatalf("scoped staff tabs missing %q", want)
		}
	}
	if strings.Contains(staffList, "Menunggu (") || strings.Contains(staffList, "Akses konsol") {
		t.Fatal("scoped staff list leaked pending tab or console subnav")
	}
	p := "/staff/" + both.ID
	sharedBody := f.get(t, p, f.scoped).Body.String()
	if strings.Contains(sharedBody, `name="status"`) || strings.Contains(sharedBody, "Hapus akses") {
		t.Fatal("shared staff exposed status or revoke controls")
	}
	for _, field := range []string{"role", "email", "shift_ids[]"} {
		post(p, url.Values{field: {out}}, 403)
	}
	post(p, url.Values{"status": {"DISABLED"}}, 403)
	post(p+"/revoke", url.Values{"confirm": {"yes"}}, 403)
	post(p, url.Values{"shift_ids[]": {two}, "full_name": {"Renamed"}}, 303)
	u := staffByEmail(t, f.fixture, both.Email)
	if u.FullName != "Renamed" || len(u.ShiftIDs) != 2 || !slices.Contains(u.ShiftIDs, out) || !slices.Contains(u.ShiftIDs, two) {
		t.Fatal("merge")
	}
	post("/staff", url.Values{"role": {"ADMIN"}, "shift_ids[]": {one}}, 403)
	post("/staff", url.Values{"shift_ids[]": {out}}, 403)
	post("/staff", url.Values{"email": {"new@example.org"}, "shift_ids[]": {one}, "status": {"DISABLED"}}, 303)
	u = staffByEmail(t, f.fixture, "new@example.org")
	if u.Role != "STAFF" || u.Status != "ACTIVE" {
		t.Fatal("registration")
	}
	post("/staff/"+u.ID+"/revoke", url.Values{"confirm": {"yes"}}, 303)
}

func TestScopedBookingsAndGuards(t *testing.T) {
	f := newScoped(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(14)
	b := bookOne(t, f.db, "Private Customer", at)
	day := "/bookings?day=" + at.Format("2006-01-02")
	assertPage(t, f.get(t, day, f.scoped), 200, "Belum ada ruang booking yang ditautkan ke outlet Anda. Minta manajer menautkan ruang di halaman Outlet.")
	csrf := staffCSRF(t, f.fixture, f.manager, "/outlets")
	mapRooms := func(id string, rooms ...string) {
		t.Helper()
		p := "/outlets/" + id
		expectStaffRedirect(t, f.post(t, p+"/rooms", url.Values{"csrf": {csrf}, "rooms[]": rooms}, f.manager), p, "1", "")
	}
	mapRooms(f.a.ID, "self-photo")
	for _, other := range []bool{false, true} {
		if other {
			mapRooms(f.b.ID, "photobox")
		}
		if other {
			body := f.get(t, day+"&view=daftar", f.scoped).Body.String()
			for _, want := range []string{"Self photo", "0/1 kalender Google terhubung · 1 ruang"} {
				if !strings.Contains(body, want) {
					t.Fatalf("scoped calendar missing %q", want)
				}
			}
			global := f.get(t, day, f.manager).Body.String()
			if !strings.Contains(global, "Photobox") || !strings.Contains(global, "Self photo") {
				t.Fatal("global manager lost a room")
			}
		}
		for _, view := range []string{"", "&view=daftar", "&view=daftar&room=photobox"} {
			w := f.get(t, day+view, f.scoped)
			assertPage(t, w, 200, "Self photo")
			for _, bad := range []string{"Private Customer", "Photobox", "pb@group.calendar.google.com", b.ID} {
				if strings.Contains(w.Body.String(), bad) {
					t.Fatalf("room leaked in %s", view)
				}
			}
		}
	}
	guard := func(id, code string) {
		t.Helper()
		err := f.console.Attendance.DeleteOutlet(t.Context(), "admin:setup", id)
		e, ok := err.(*attendance.APIError)
		if !ok || e.Code != code {
			t.Fatal(code, err)
		}
	}
	guard(f.a.ID, "OUTLET_HAS_GRANTS")
	guard(f.b.ID, "OUTLET_HAS_ROOMS")
	csrf = staffCSRF(t, f.fixture, f.manager, "/outlets")
	for _, tc := range []struct{ id, msg string }{{f.a.ID, "hak akses"}, {f.b.ID, "ruang booking"}} {
		path := "/outlets/" + tc.id
		expectStaffRedirect(t, f.post(t, path+"/delete", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, f.manager), path, "", tc.msg)
	}
	cancel := func() url.Values {
		t.Helper()
		w := f.post(t, "/bookings/"+b.ID+"/cancel", url.Values{"csrf": {staffCSRF(t, f.fixture, f.scoped, "/bookings")}}, f.scoped)
		if w.Code != 303 {
			t.Fatal(w.Code)
		}
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return u.Query()
	}
	if cancel().Get("err") != "Booking tidak ditemukan." || countRows(t, f.fixture, "SELECT COUNT(*) FROM bookings WHERE status='confirmed'") != 1 {
		t.Fatal("cross-outlet cancellation")
	}
	mapRooms(f.a.ID, "photobox")
	assertPage(t, f.get(t, day+"&view=daftar", f.scoped), 200, "Private Customer")
	if cancel().Get("ok") == "" || countRows(t, f.fixture, "SELECT COUNT(*) FROM bookings WHERE status='cancelled'") != 1 {
		t.Fatal("local cancellation")
	}
	path := "/staff/" + f.person.ID
	expectStaffRedirect(t, f.post(t, path+"/grants", url.Values{"csrf": {csrf}}, f.manager), path, "1", "")
	if n := countRows(t, f.fixture, "SELECT COUNT(*) FROM attendance_audit_logs WHERE action='console_grant.remove' AND actor_user_id='admin:"+operatorLabel+"' AND entity_id='"+f.person.ID+"' AND json_extract(metadata,'$.outlet_id')='"+f.a.ID+"'"); n != 1 {
		t.Fatalf("grant removal audit rows = %d", n)
	}
	if response(f.get(t, "/bookings", f.scoped)) != "303:/" {
		t.Fatal("revoked session retained access")
	}
}

func TestScopedProtectedStaffAndLegacy(t *testing.T) {
	f := newScoped(t)
	csrf := staffCSRF(t, f.fixture, f.scoped, "/staff")
	one := f.a.Shifts[0].ID
	admin := createStaff(t, f.fixture, "admin@example.org", "Admin", "ADMIN", "ACTIVE", one)
	operator := createStaff(t, f.fixture, "operator@example.org", "Operator", "STAFF", "ACTIVE", one)
	if err := f.auth.InviteGoogle(t.Context(), "counter", operator.Email, "test"); err != nil {
		t.Fatal(err)
	}
	other := createStaff(t, f.fixture, "other@example.org", "Other", "STAFF", "ACTIVE", one)
	if _, err := f.db.Exec("INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by) VALUES(?,?,'booth','viewer','test')", other.ID, f.b.ID); err != nil {
		t.Fatal(err)
	}
	for _, u := range []attendance.User{admin, operator, other} {
		path := "/staff/" + u.ID
		if strings.Contains(f.get(t, path, f.scoped).Body.String(), "name=\"full_name\"") {
			t.Fatal("protected form")
		}
		if f.post(t, path, url.Values{"csrf": {csrf}, "full_name": {"Changed"}}, f.scoped).Code != 403 {
			t.Fatal("protected edit")
		}
	}
	u := createStaff(t, f.fixture, "legacy@example.org", "Legacy", "STAFF", "ACTIVE")
	if _, err := f.db.Exec("INSERT INTO attendance_outlet_assignments(user_id,outlet_id) VALUES(?,?),(?,?)", u.ID, f.a.ID, u.ID, f.b.ID); err != nil {
		t.Fatal(err)
	}
	p := "/staff/" + u.ID
	assertPage(t, f.get(t, p, f.scoped), 200, "Legacy")
	expectStaffRedirect(t, f.post(t, p, url.Values{"csrf": {csrf}, "shift_ids[]": {one}}, f.scoped), p, "1", "")
	if countRows(t, f.fixture, "SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='"+u.ID+"'") != 2 {
		t.Fatal("lost legacy assignment")
	}
	if w := f.post(t, "/staff", url.Values{"csrf": {csrf}, "email": {"empty@example.org"}}, f.scoped); w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatal("accepted empty shifts")
	}
}

func TestScopedAllowedMutationsAccountAndLogout(t *testing.T) {
	f := newScoped(t)
	root := f.get(t, "/", f.scoped)
	if root.Code != http.StatusSeeOther || root.Header().Get("Location") != "/bookings" {
		t.Fatalf("scoped root = %d %q", root.Code, root.Header().Get("Location"))
	}
	for _, path := range []string{"/bookings", "/outlets", "/staff"} {
		w := f.get(t, path, f.scoped)
		assertPage(t, w, 200, "Manajer outlet")
		body := w.Body.String()
		_, nav, ok := strings.Cut(body, `aria-label="Navigasi utama">`)
		if !ok {
			t.Fatalf("%s missing nav", path)
		}
		nav, _, _ = strings.Cut(nav, "</nav>")
		got := strings.Join(strings.Fields(regexp.MustCompile("<[^>]+>").ReplaceAllString(nav, " ")), " ")
		if got != "Booking Outlet Staf" || strings.Contains(body, `href="/operators"`) || !strings.Contains(body, `href="/bookings"`) {
			t.Fatalf("%s scoped nav = %s", path, got)
		}
	}
	akun := f.get(t, "/akun", f.scoped)
	assertPage(t, akun, 200, "Manajer outlet")
	body := akun.Body.String()
	for _, want := range []string{f.a.Code, f.a.Name} {
		if !strings.Contains(body, want) {
			t.Errorf("account missing %q", want)
		}
	}
	for _, bad := range []string{"Hubungkan Google", "Putuskan Google", "Ubah kata sandi", "Admin Absensi"} {
		if strings.Contains(body, bad) {
			t.Errorf("scoped account leaked %q", bad)
		}
	}
	a := f.a
	outletPath := "/outlets/" + a.ID
	csrf := csrfFrom(t, f.get(t, outletPath, f.scoped).Body.String())
	shiftForm := func(name, start, end string) url.Values {
		return url.Values{
			"csrf": {csrf}, "shift_name": {name}, "start_time": {start}, "end_time": {end},
			"grace_minutes": {"5"}, "days[]": {"1", "2", "3", "4", "5", "6", "7"},
		}
	}
	expectStaffRedirect(t, f.post(t, outletPath+"/shifts", shiftForm("Sore Scoped", "19:00", "21:00"), f.scoped), outletPath, "1", "")
	shifts, err := f.console.Attendance.ListShifts(t.Context(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	var created attendance.Shift
	for _, sh := range shifts {
		if sh.Name == "Sore Scoped" {
			created = sh
		}
	}
	if created.ID == "" {
		t.Fatal("scoped shift create missing")
	}
	edit := shiftForm("Sore Baru", "19:30", "21:00")
	edit.Set("edit_active", "1")
	edit.Set("is_active", "1")
	expectStaffRedirect(t, f.post(t, outletPath+"/shifts/"+created.ID, edit, f.scoped), outletPath, "1", "")
	shifts, err = f.console.Attendance.ListShifts(t.Context(), a.ID)
	if err != nil || !slices.ContainsFunc(shifts, func(sh attendance.Shift) bool { return sh.ID == created.ID && sh.Name == "Sore Baru" }) {
		t.Fatal("scoped shift edit", shifts, err)
	}
	expectStaffRedirect(t, f.post(t, outletPath+"/shifts/"+created.ID+"/delete", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, f.scoped), outletPath, "1", "")
	shifts, err = f.console.Attendance.ListShifts(t.Context(), a.ID)
	if err != nil || slices.ContainsFunc(shifts, func(sh attendance.Shift) bool { return sh.ID == created.ID }) {
		t.Fatal("scoped shift delete", shifts, err)
	}
	logout := f.post(t, "/logout", url.Values{"csrf": {csrf}}, f.scoped)
	if logout.Code != http.StatusSeeOther || logout.Header().Get("Location") != "/" {
		t.Fatalf("scoped logout = %d %q", logout.Code, logout.Header().Get("Location"))
	}
	if w := f.get(t, "/bookings", f.scoped); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatal("scoped session survived logout")
	}
}

func TestScopedOutletDetailManagersRoomsAndMappingUI(t *testing.T) {
	f := newScoped(t)
	seedBookingCatalogue(t, f.db)
	csrf := staffCSRF(t, f.fixture, f.manager, "/outlets")
	mapRooms := func(id string, rooms ...string) {
		t.Helper()
		p := "/outlets/" + id
		expectStaffRedirect(t, f.post(t, p+"/rooms", url.Values{"csrf": {csrf}, "rooms[]": rooms}, f.manager), p, "1", "")
	}
	mapRooms(f.a.ID, "self-photo")
	gm := f.get(t, "/outlets/"+f.a.ID, f.manager)
	assertPage(t, gm, 200, "Ruang booking")
	for _, want := range []string{
		`action="/outlets/` + f.a.ID + `/rooms"`,
		`name="rooms[]" value="self-photo" checked`,
		`name="rooms[]" value="photobox"`,
		"Photobox · Belum ditautkan",
		"Manajer outlet",
		"Scoped Person",
		"1 ruang booking · 1 hak akses outlet",
	} {
		if !strings.Contains(gm.Body.String(), want) {
			t.Errorf("global outlet detail missing %q", want)
		}
	}
	mapRooms(f.b.ID, "photobox")
	gm = f.get(t, "/outlets/"+f.a.ID, f.manager)
	assertPage(t, gm, 200, "Photobox · BBB")
	scoped := f.get(t, "/outlets/"+f.a.ID, f.scoped)
	assertPage(t, scoped, 200, "Ruang booking")
	body := scoped.Body.String()
	for _, want := range []string{"Self photo", "Manajer outlet", "Scoped Person"} {
		if !strings.Contains(body, want) {
			t.Errorf("scoped outlet detail missing %q", want)
		}
	}
	for _, bad := range []string{"Photobox", `action="/outlets/` + f.a.ID + `/rooms"`, `name="rooms[]"`, "Belum ditautkan"} {
		if strings.Contains(body, bad) {
			t.Errorf("scoped outlet detail leaked %q", bad)
		}
	}
}

func TestScopedGrantCardStatesOperatorsAndAudit(t *testing.T) {
	f := newScoped(t)
	path := "/staff/" + f.person.ID
	w := f.get(t, path, f.manager)
	assertPage(t, w, 200, "Akses outlet (konsol)")
	for _, want := range []string{
		`action="/staff/` + f.person.ID + `/grants"`,
		`name="outlets[]" value="` + f.a.ID + `" checked`,
		`name="outlets[]" value="` + f.b.ID + `"`,
		"Simpan akses outlet",
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("grant card missing %q", want)
		}
	}
	if n := countRows(t, f.fixture, "SELECT COUNT(*) FROM attendance_audit_logs WHERE action='console_grant.add' AND actor_user_id='admin:"+operatorLabel+"' AND entity_type='user' AND entity_id='"+f.person.ID+"' AND json_extract(metadata,'$.outlet_id')='"+f.a.ID+"' AND json_extract(metadata,'$.app')='console' AND json_extract(metadata,'$.role')='manager'"); n != 1 {
		t.Fatalf("grant add audit rows = %d", n)
	}
	operators := f.get(t, "/operators", f.manager)
	assertPage(t, operators, 200, "Manajer outlet")
	for _, want := range []string{"Staf", `href="/staff/` + f.person.ID + `"`, "Scoped Person", "Nonaktifkan"} {
		if !strings.Contains(operators.Body.String(), want) {
			t.Errorf("operators page missing %q", want)
		}
	}

	admin := createStaff(t, f.fixture, "admin-card@example.org", "Admin Card", "ADMIN", "ACTIVE", f.a.Shifts[0].ID)
	adminPage := f.get(t, "/staff/"+admin.ID, f.manager)
	assertPage(t, adminPage, 200, "Admin sudah punya akses penuh.")
	if strings.Contains(adminPage.Body.String(), `action="/staff/`+admin.ID+`/grants"`) {
		t.Fatal("ADMIN offer grant form")
	}
	pending := createStaff(t, f.fixture, "pending-card@example.org", "Pending Card", "STAFF", "PENDING", f.a.Shifts[0].ID)
	pendingPage := f.get(t, "/staff/"+pending.ID, f.manager)
	assertPage(t, pendingPage, 200, "Aktifkan staf dulu.")
	if strings.Contains(pendingPage.Body.String(), `action="/staff/`+pending.ID+`/grants"`) {
		t.Fatal("PENDING offer grant form")
	}
	disabled := createStaff(t, f.fixture, "disabled-card@example.org", "Disabled Card", "STAFF", "DISABLED", f.a.Shifts[0].ID)
	disabledPage := f.get(t, "/staff/"+disabled.ID, f.manager)
	assertPage(t, disabledPage, 200, "Aktifkan staf dulu.")
	if strings.Contains(disabledPage.Body.String(), `action="/staff/`+disabled.ID+`/grants"`) {
		t.Fatal("DISABLED offer grant form")
	}
	live := createStaff(t, f.fixture, "live-card@example.org", "Live Card", "STAFF", "ACTIVE", f.a.Shifts[0].ID)
	if err := f.auth.InviteGoogle(t.Context(), "live-console", live.Email, operatorLabel); err != nil {
		t.Fatal(err)
	}
	livePage := f.get(t, "/staff/"+live.ID, f.manager)
	assertPage(t, livePage, 200, "Orang ini memakai akun konsol live-console; nonaktifkan dulu di Akses konsol.")
	if strings.Contains(livePage.Body.String(), `action="/staff/`+live.ID+`/grants"`) {
		t.Fatal("live console credential offered grant form")
	}

	creds, err := f.auth.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var label string
	for _, c := range creds {
		if c.AttendanceUserID == f.person.ID && c.Source == "absensi" {
			label = c.Label
		}
	}
	if label == "" {
		t.Fatal("scoped auto credential not found")
	}
	if err := f.auth.RemoveWithActor(t.Context(), label, operatorLabel); err != nil {
		t.Fatal(err)
	}
	disabledCred := f.get(t, path, f.manager)
	assertPage(t, disabledCred, 200, "Akses konsol dinonaktifkan. Perubahan ini tidak mengaktifkan kembali akun.")
	if !strings.Contains(disabledCred.Body.String(), `action="/staff/`+f.person.ID+`/grants"`) {
		t.Fatal("disabled console credential removed grant form")
	}
	operators = f.get(t, "/operators", f.manager)
	assertPage(t, operators, 200, "Aktifkan kembali")
	if !strings.Contains(operators.Body.String(), `href="/staff/`+f.person.ID+`"`) || !strings.Contains(operators.Body.String(), "Scoped Person") {
		t.Fatal("operators list lost scoped row")
	}
}
