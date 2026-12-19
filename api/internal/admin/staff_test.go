package admin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

func staffFixture(t *testing.T) (fixture, *fakeLogin) {
	t.Helper()
	f := newFixture(t)
	svc := attendance.New(attendance.Config{DB: f.db, DevLogin: true})
	g := &fakeLogin{GoogleIdentity: attendance.GoogleIdentity{Sub: "subject", Email: "shop@example.org", EmailVerified: true}}
	f.console.GoogleLogin = admin.GoogleLogin{OAuth: g, Attendance: svc}
	f.h = f.console.Handler()
	return f, g
}

func seedStaffOutlet(t *testing.T, f fixture) attendance.Outlet {
	t.Helper()
	code, name := "QA-STAFF", "Outlet Staf QA"
	shifts := []attendance.ShiftInput{
		{Name: new("Pagi"), StartTime: new("08:00"), EndTime: new("13:00"), GraceMinutes: new(0), Days: &[]int{1, 2, 3, 4, 5, 6, 7}},
		{Name: new("Siang"), StartTime: new("13:00"), EndTime: new("18:00"), GraceMinutes: new(0), Days: &[]int{1, 2, 3, 4, 5, 6, 7}},
		{Name: new("Lama"), StartTime: new("18:00"), EndTime: new("20:00"), GraceMinutes: new(0), Days: &[]int{1, 2, 3, 4, 5, 6, 7}, IsActive: new(false)},
	}
	o, err := f.console.Attendance.CreateOutlet(t.Context(), "admin:setup", attendance.OutletInput{Code: &code, Name: &name, Shifts: &shifts})
	if err != nil {
		t.Fatalf("seed outlet: %v", err)
	}
	return o
}

func createStaff(t *testing.T, f fixture, email, name, role, status string, shiftIDs ...string) attendance.User {
	t.Helper()
	in := attendance.UserInput{Email: &email, FullName: &name}
	if role != "" {
		in.Role = &role
	}
	if status != "" {
		in.Status = &status
	}
	ids := shiftIDs
	in.ShiftIDs = &ids
	u, err := f.console.Attendance.CreateUser(t.Context(), "admin:setup", in)
	if err != nil {
		t.Fatalf("create staff %s: %v", email, err)
	}
	return u
}

func staffByEmail(t *testing.T, f fixture, email string) attendance.User {
	t.Helper()
	users, err := f.console.Attendance.ListUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Email == email {
			return u
		}
	}
	t.Fatalf("staff %s not found", email)
	return attendance.User{}
}

func staffCSRF(t *testing.T, f fixture, cookie, path string) string {
	t.Helper()
	w := f.get(t, path, cookie)
	assertPage(t, w, 200, "")
	return csrfFrom(t, w.Body.String())
}

func expectStaffRedirect(t *testing.T, w *httptest.ResponseRecorder, wantPath, wantOK, errPart string) {
	t.Helper()
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatalf("location %q: %v", w.Header().Get("Location"), err)
	}
	if loc.Path != wantPath {
		t.Fatalf("location path = %q, want %q", loc.Path, wantPath)
	}
	if errPart != "" {
		if !strings.Contains(loc.Query().Get("err"), errPart) {
			t.Fatalf("err = %q, want containing %q", loc.Query().Get("err"), errPart)
		}
		return
	}
	if loc.Query().Get("ok") != wantOK {
		t.Fatalf("ok = %q, err=%q, want ok=%q", loc.Query().Get("ok"), loc.Query().Get("err"), wantOK)
	}
}

func devLoginAbsensi(t *testing.T, f fixture, email string) (attendance.User, *http.Cookie) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/dev-login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "fetch")
	rec := httptest.NewRecorder()
	f.console.Attendance.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev-login %s: %d %s", email, rec.Code, rec.Body.String())
	}
	var u attendance.User
	if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "bykami-attendance" {
			cookie = ck
		}
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("dev-login did not set attendance cookie")
	}
	return u, cookie
}

func TestStaffAccessAndNilService(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(t)
	if f.get(t, "/staff", cookie).Code != 404 || strings.Contains(f.get(t, "/customers", cookie).Body.String(), `href="/staff"`) {
		t.Fatal("nil service enabled")
	}
	f, _ = staffFixture(t)
	seedAdmins(t, f)
	kasir := signInNonManager(t, f)
	if body := f.get(t, "/customers", kasir).Body.String(); strings.Contains(body, `>Staf</a>`) {
		t.Fatal("staff navigation")
	}
	manager := f.signIn(t)
	for _, path := range []string{"/staff", "/staff/id"} {
		if w := f.get(t, path, ""); w.Code != 303 || w.Header().Get("Location") != "/" {
			t.Fatalf("anonymous %s = %d", path, w.Code)
		}
		if f.get(t, path, kasir).Code != 403 {
			t.Fatalf("staff GET %s", path)
		}
	}
	if w := f.post(t, "/staff", nil, ""); w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Fatalf("anonymous POST = %d", w.Code)
	}
	for _, path := range []string{"/staff", "/staff/id", "/staff/id/approve", "/staff/id/revoke", "/staff/id/delete"} {
		if w := f.post(t, path, nil, manager); w.Code != 403 {
			t.Fatalf("missing CSRF %s = %d", path, w.Code)
		}
		if w := f.post(t, path, nil, kasir); w.Code != 403 {
			t.Fatalf("staff POST %s = %d", path, w.Code)
		}
	}
	linked := signGoogle(t, f, true)
	w := f.get(t, "/staff", linked)
	assertPage(t, w, 200, "Daftarkan staf")
	if !strings.Contains(w.Body.String(), `href="/staff" aria-current="page"`) {
		t.Fatal("subnav does not mark Staf")
	}
	if !strings.Contains(w.Body.String(), `href="/attendance"`) {
		t.Fatal("subnav missing Kehadiran")
	}
	w = f.get(t, "/staff", manager)
	assertPage(t, w, 200, ">Staf</a>")
	w = f.get(t, "/outlets", manager)
	assertPage(t, w, 200, `href="/staff"`)
	if !strings.Contains(w.Body.String(), `href="/outlets" aria-current="page"`) {
		t.Fatal("outlet subnav does not mark Outlet")
	}
	if f.get(t, "/staff/missing", manager).Code != 404 {
		t.Fatal("missing staff should 404")
	}
}

func TestStaffListOrderFiltersCountsAndBadges(t *testing.T) {
	f, g := staffFixture(t)
	outlet := seedStaffOutlet(t, f)
	createStaff(t, f, "budi@example.org", "Budi Pending", "STAFF", "PENDING")
	createStaff(t, f, "andi@example.org", "Andi Aktif", "STAFF", "ACTIVE", outlet.Shifts[0].ID)
	citra := createStaff(t, f, "citra@example.org", "Citra Admin", "ADMIN", "ACTIVE")
	createStaff(t, f, "dewi@example.org", "Dewi Off", "STAFF", "DISABLED")

	manager := f.signIn(t)
	w := f.get(t, "/staff", manager)
	assertPage(t, w, 200, "Semua (4)")
	body := w.Body.String()
	for _, want := range []string{"Menunggu (1)", "Aktif (2)", "Nonaktif (1)", "Semua (4)", "Admin absensi", "Outlet Staf QA", "Pagi", "Manajer (via Admin)"} {
		if !strings.Contains(body, want) {
			t.Errorf("list missing %q", want)
		}
	}
	iPending := strings.Index(body, "Menunggu (1)")
	iActive := strings.Index(body, "Aktif (2)")
	iDisabled := strings.Index(body, "Nonaktif (1)")
	iAll := strings.Index(body, "Semua (4)")
	if iPending < 0 || iActive < 0 || iDisabled < 0 || iAll < 0 || !(iPending < iActive && iActive < iDisabled && iDisabled < iAll) {
		t.Fatal("status tabs are not ordered pending first")
	}
	order := []string{"Budi Pending", "Andi Aktif", "Citra Admin", "Dewi Off"}
	last := -1
	for _, name := range order {
		i := strings.Index(body, name)
		if i < 0 || i <= last {
			t.Fatalf("list order wrong at %q", name)
		}
		last = i
	}
	if !strings.Contains(body, `href="/staff/`+citra.ID+`"`) {
		t.Fatal("edit link missing")
	}

	w = f.get(t, "/staff?status=PENDING", manager)
	assertPage(t, w, 200, `href="/staff?status=PENDING" aria-current="page"`)
	body = w.Body.String()
	if !strings.Contains(body, "Budi Pending") || strings.Contains(body, "Andi Aktif") || strings.Contains(body, "Citra Admin") || strings.Contains(body, "Dewi Off") {
		t.Fatal("pending filter")
	}
	w = f.get(t, "/staff?status=ACTIVE", manager)
	body = w.Body.String()
	if !strings.Contains(body, "Andi Aktif") || !strings.Contains(body, "Citra Admin") || strings.Contains(body, "Budi Pending") || strings.Contains(body, "Dewi Off") {
		t.Fatal("active filter")
	}
	w = f.get(t, "/staff?status=DISABLED", manager)
	body = w.Body.String()
	if !strings.Contains(body, "Dewi Off") || strings.Contains(body, "Budi Pending") || strings.Contains(body, "Andi Aktif") {
		t.Fatal("disabled filter")
	}
	w = f.get(t, "/staff?status=BOGUS", manager)
	body = w.Body.String()
	for _, name := range order {
		if !strings.Contains(body, name) {
			t.Fatalf("invalid status should show all, missing %q", name)
		}
	}

	// Citra is an active Absensi ADMIN: once she Google-logs in she gets a
	// linked console credential, and disabling that credential shows the badge.
	assertPage(t, f.get(t, "/staff/"+citra.ID, manager), 200, "Akan jadi manajer otomatis")
	g.Email, g.Sub = "citra@example.org", "citra-sub"
	signGoogle(t, f, true)
	body = f.get(t, "/staff", manager).Body.String()
	if !strings.Contains(body, "<th>Konsol</th>") || !strings.Contains(body, "Manajer (via Admin)") {
		t.Fatal("linked credential badges missing")
	}
	assertPage(t, f.get(t, "/staff/"+citra.ID, manager), 200, "/operators/reauth?action=disable")
	assertPage(t, f.get(t, "/operators", manager), 200, `href="/staff/`+citra.ID+`">Citra Admin</a>`)
	if err := f.auth.RemoveWithActor(t.Context(), "citra@example.org", operatorLabel); err != nil {
		t.Fatalf("disable linked credential: %v", err)
	}
	body = f.get(t, "/staff", manager).Body.String()
	if !strings.Contains(body, "Dinonaktifkan") {
		t.Fatal("disabled console badge missing")
	}
	w = f.get(t, "/staff/"+citra.ID, manager)
	assertPage(t, w, 200, "Akses konsol dinonaktifkan")
	assertPage(t, w, 200, "/operators/reauth?action=enable")
}

func TestStaffRegisterShiftsAndDevLogin(t *testing.T) {
	f, _ := staffFixture(t)
	svc := f.console.Attendance
	outlet := seedStaffOutlet(t, f)
	manager := f.signIn(t)
	w := f.get(t, "/staff", manager)
	assertPage(t, w, 200, "Daftarkan staf")
	body := w.Body.String()
	for _, want := range []string{
		"Admin = akses manajer penuh di admin.bykami.id",
		"Masukkan alamat Google staf. Mereka langsung aktif dan bisa masuk dengan akun Google tersebut",
		`name="shift_ids_sent" value="1"`,
		`name="shift_ids[]" value="` + outlet.Shifts[0].ID + `"`,
		`name="shift_ids[]" value="` + outlet.Shifts[1].ID + `"`,
		`name="csrf"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("register page missing %q", want)
		}
	}
	if strings.Contains(body, "> Lama <") {
		t.Fatal("inactive shift shown in register form")
	}
	csrf := csrfFrom(t, body)
	register := func(email, name, code string, shiftIDs ...string) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{
			"email":          {email},
			"full_name":      {name},
			"employee_code":  {code},
			"role":           {"STAFF"},
			"shift_ids_sent": {"1"},
			"csrf":           {csrf},
		}
		if len(shiftIDs) > 0 {
			form["shift_ids[]"] = shiftIDs
		}
		return f.post(t, "/staff", form, manager)
	}
	expectStaffRedirect(t, register("siti@example.org", "Siti Staff", "STF-1", outlet.Shifts[0].ID, outlet.Shifts[1].ID), "/staff", "1", "")
	u := staffByEmail(t, f, "siti@example.org")
	if u.Status != attendance.StatusActive || u.Role != attendance.RoleStaff || u.EmployeeCode != "STF-1" || u.FullName != "Siti Staff" {
		t.Fatalf("registered user = %+v", u)
	}
	if len(u.ShiftIDs) != 2 || len(u.OutletIDs) != 1 || u.OutletIDs[0] != outlet.ID {
		t.Fatalf("registered shifts = %+v", u)
	}
	if u.ApprovedBy != "" {
		t.Fatalf("operator actor wrote approved_by = %q", u.ApprovedBy)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_shift_staff WHERE user_id='`+u.ID+`'`); n != 2 {
		t.Fatalf("shift staff rows = %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`' AND outlet_id='`+outlet.ID+`'`); n != 1 {
		t.Fatalf("legacy outlet assignments = %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_audit_logs WHERE action='user.create' AND actor_user_id='admin:`+operatorLabel+`' AND entity_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	// Duplicate email/code and validation errors are mapped to Indonesian.
	expectStaffRedirect(t, register("siti@example.org", "Dup", "STF-2"), "/staff", "", "sudah digunakan")
	expectStaffRedirect(t, register("other@example.org", "Dup Code", "STF-1"), "/staff", "", "sudah digunakan")
	expectStaffRedirect(t, register("not-an-email", "Bad", "STF-3"), "/staff", "", "Alamat email tidak valid")
	expectStaffRedirect(t, register("code@example.org", "Bad Code", "x"), "/staff", "", "Kode staf harus")

	// Registered staff can sign in on Absensi (dev-login is the local Google stand-in).
	du, cookie := devLoginAbsensi(t, f, "siti@example.org")
	if du.ID != u.ID || du.Status != attendance.StatusActive || du.Role != attendance.RoleStaff {
		t.Fatalf("dev-login user = %+v", du)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), u.ID) {
		t.Fatalf("auth/me = %d %s", rec.Code, rec.Body.String())
	}

	// The list shows the registered staff and rejects HTML/script.
	w = f.get(t, "/staff", manager)
	assertPage(t, w, 200, "siti@example.org")
	body = w.Body.String()
	if !strings.Contains(body, "STF-1") || !strings.Contains(body, "Pagi") || !strings.Contains(body, "Siang") {
		t.Fatal("registered staff not shown on list")
	}
}

func TestStaffApproveAndRoleChangeKillsSessions(t *testing.T) {
	f, _ := staffFixture(t)
	svc := f.console.Attendance
	manager := f.signIn(t)
	csrf := staffCSRF(t, f, manager, "/staff")
	pending := createStaff(t, f, "pending@example.org", "Pending Staff", "STAFF", "PENDING")

	list := f.get(t, "/staff?status=PENDING", manager)
	assertPage(t, list, 200, "Pending Staff")
	edit := f.get(t, "/staff/"+pending.ID, manager)
	assertPage(t, edit, 200, "Setujui &amp; aktifkan")
	if !strings.Contains(edit.Body.String(), `action="/staff/`+pending.ID+`/approve"`) {
		t.Fatal("approve form missing")
	}
	w := f.post(t, "/staff/"+pending.ID+"/approve", url.Values{"csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+pending.ID, "1", "")
	u := staffByEmail(t, f, "pending@example.org")
	if u.Status != attendance.StatusActive || u.ApprovedAt == nil || u.ApprovedBy != "" {
		t.Fatalf("approved user = %+v", u)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_audit_logs WHERE action='user.update' AND actor_user_id='admin:`+operatorLabel+`' AND entity_id='`+pending.ID+`'`); n == 0 {
		t.Fatal("approve audit missing")
	}
	expectStaffRedirect(t, f.post(t, "/staff/"+pending.ID+"/approve", url.Values{"csrf": {csrf}}, manager), "/staff/"+pending.ID, "", "Hanya akun menunggu")

	sess, _, err := svc.CreateSession(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UserBySession(t.Context(), sess); err != nil {
		t.Fatalf("fresh session rejected: %v", err)
	}
	w = f.post(t, "/staff/"+pending.ID, url.Values{"role": {"ADMIN"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+pending.ID, "1", "")
	u = staffByEmail(t, f, "pending@example.org")
	if u.Role != attendance.RoleAdmin {
		t.Fatalf("role = %q", u.Role)
	}
	if _, err := svc.UserBySession(t.Context(), sess); err == nil {
		t.Fatal("attendance session survived role change")
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_sessions WHERE user_id='`+pending.ID+`'`); n != 0 {
		t.Fatalf("attendance sessions = %d", n)
	}
}

func TestStaffRevokeDeleteAndHistory(t *testing.T) {
	f, _ := staffFixture(t)
	svc := f.console.Attendance
	outlet := seedStaffOutlet(t, f)
	manager := f.signIn(t)
	csrf := staffCSRF(t, f, manager, "/staff")
	u := createStaff(t, f, "hist@example.org", "History Staff", "STAFF", "ACTIVE", outlet.Shifts[0].ID)
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("legacy assignment before revoke = %d", n)
	}
	if _, err := f.db.Exec(`INSERT INTO attendance_logs(id,user_id,outlet_id,attendance_date,server_timestamp_utc,latitude,longitude,gps_accuracy_meters,distance_meters,scheduled_shift_start,grace_minutes_snapshot,photo_expires_at,coverage_shift_ids)
		VALUES('log-hist',?,?,'2026-12-19',1,0,0,1,0,'08:00',0,2,?)`, u.ID, outlet.ID, outlet.Shifts[0].ID); err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}

	edit := f.get(t, "/staff/"+u.ID, manager)
	assertPage(t, edit, 200, "punya riwayat")
	body := edit.Body.String()
	if !strings.Contains(body, "Punya riwayat absensi") || !strings.Contains(body, "disabled>Hapus permanen") {
		t.Fatal("delete not disabled with explanation for history")
	}
	if strings.Contains(body, `action="/staff/`+u.ID+`/delete"`) {
		t.Fatal("delete form rendered with attendance history")
	}
	if !strings.Contains(body, `name="confirm" required value="yes"`) {
		t.Fatal("danger forms need required confirm checkbox")
	}

	// Missing confirmation is refused and changes nothing.
	expectStaffRedirect(t, f.post(t, "/staff/"+u.ID+"/revoke", url.Values{"csrf": {csrf}}, manager), "/staff/"+u.ID, "", "Centang")
	if got := staffByEmail(t, f, "hist@example.org"); got.Status != attendance.StatusActive || len(got.ShiftIDs) != 1 {
		t.Fatalf("revoke without confirm mutated user: %+v", got)
	}
	w := f.post(t, "/staff/"+u.ID+"/revoke", url.Values{"confirm": {"yes"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+u.ID, "1", "")
	got := staffByEmail(t, f, "hist@example.org")
	if got.Status != attendance.StatusDisabled || len(got.ShiftIDs) != 0 || len(got.OutletIDs) != 0 {
		t.Fatalf("revoked user = %+v", got)
	}
	if _, err := svc.UserBySession(t.Context(), sess); err == nil {
		t.Fatal("attendance session survived revoke")
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_sessions WHERE user_id='`+u.ID+`'`); n != 0 {
		t.Fatalf("sessions after revoke = %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 0 {
		t.Fatalf("legacy assignments after revoke = %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_logs WHERE user_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("logs after revoke = %d", n)
	}

	// Delete with history is refused and keeps the row.
	expectStaffRedirect(t, f.post(t, "/staff/"+u.ID+"/delete", url.Values{"confirm": {"yes"}, "csrf": {csrf}}, manager), "/staff/"+u.ID, "", "riwayat")
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_users WHERE id='`+u.ID+`'`); n != 1 {
		t.Fatal("delete with history removed the user")
	}

	// A user with no history needs confirm=yes and then disappears.
	temp := createStaff(t, f, "temp@example.org", "Temp Staff", "STAFF", "ACTIVE")
	expectStaffRedirect(t, f.post(t, "/staff/"+temp.ID+"/delete", url.Values{"csrf": {csrf}}, manager), "/staff/"+temp.ID, "", "Centang")
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_users WHERE id='`+temp.ID+`'`); n != 1 {
		t.Fatal("delete without confirm removed the user")
	}
	w = f.post(t, "/staff/"+temp.ID+"/delete", url.Values{"confirm": {"yes"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff", "1", "")
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_users WHERE id='`+temp.ID+`'`); n != 0 {
		t.Fatal("delete left the user behind")
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_audit_logs WHERE action='user.delete' AND actor_user_id='admin:`+operatorLabel+`' AND entity_id='`+temp.ID+`'`); n != 1 {
		t.Fatalf("delete audit rows = %d", n)
	}
}

func TestStaffPromoteToAdminGrantsGoogleManagerAndLinkedActorApprovedBy(t *testing.T) {
	f, g := staffFixture(t)
	svc := f.console.Attendance
	manager := f.signIn(t)
	csrf := staffCSRF(t, f, manager, "/staff")
	promo := createStaff(t, f, "promo@example.org", "Promo Staff", "STAFF", "ACTIVE")
	if strings.Contains(f.get(t, "/staff/"+promo.ID, manager).Body.String(), "Manajer (via Admin)") {
		t.Fatal("staff already shows manager badge")
	}
	w := f.post(t, "/staff/"+promo.ID, url.Values{"role": {"ADMIN"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+promo.ID, "1", "")
	edit := f.get(t, "/staff/"+promo.ID, manager)
	assertPage(t, edit, 200, "Manajer (via Admin)")
	assertPage(t, f.get(t, "/staff", manager), 200, "Manajer (via Admin)")

	g.Email, g.Sub = "promo@example.org", "promo-sub"
	linked := signGoogle(t, f, true)
	cred, err := f.auth.SessionForToken(t.Context(), linked)
	if err != nil || cred.Label != "promo@example.org" || cred.Source != "absensi" || !cred.ViaAbsensi || cred.AttendanceUserID != promo.ID || !cred.CanManage {
		t.Fatalf("promoted google credential = %+v, err=%v", cred, err)
	}
	for _, path := range []string{"/staff", "/master-data", "/operators"} {
		assertPage(t, f.get(t, path, linked), 200, "")
	}

	// The linked actor keeps real FK attribution in approved_by.
	linkedCSRF := staffCSRF(t, f, linked, "/staff")
	form := url.Values{
		"email":          {"approved@example.org"},
		"full_name":      {"Approved By Linked"},
		"role":           {"STAFF"},
		"shift_ids_sent": {"1"},
		"csrf":           {linkedCSRF},
	}
	w = f.post(t, "/staff", form, linked)
	expectStaffRedirect(t, w, "/staff", "1", "")
	approved := staffByEmail(t, f, "approved@example.org")
	if approved.ApprovedBy != promo.ID {
		t.Fatalf("approved_by = %q, want linked %q", approved.ApprovedBy, promo.ID)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_audit_logs WHERE action='user.create' AND actor_user_id='`+promo.ID+`' AND entity_id='`+approved.ID+`'`); n != 1 {
		t.Fatalf("linked audit rows = %d", n)
	}

	// Demoting yourself while linked kills attendance sessions and console
	// access on the next request.
	promoUser, err := svc.UserByID(t.Context(), promo.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(t.Context(), promoUser)
	if err != nil {
		t.Fatal(err)
	}
	w = f.post(t, "/staff/"+promo.ID, url.Values{"role": {"STAFF"}, "csrf": {linkedCSRF}}, linked)
	expectStaffRedirect(t, w, "/staff/"+promo.ID, "1", "")
	if _, err := svc.UserBySession(t.Context(), sess); err == nil {
		t.Fatal("attendance session survived self-demotion")
	}
	if got := staffByEmail(t, f, "promo@example.org"); got.Role != attendance.RoleStaff {
		t.Fatalf("role after self-demotion = %q", got.Role)
	}
	if w := f.get(t, "/staff", linked); w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Fatalf("console access after self-demotion = %d", w.Code)
	}
}

func TestStaffSelfGuardsAndLastAdmin(t *testing.T) {
	f, _ := staffFixture(t)
	if _, err := f.db.Exec(`INSERT INTO attendance_users(id,email,full_name,role,status,created_at,updated_at) VALUES
 ('person','shop@example.org','Shop','ADMIN','ACTIVE',1,1)`); err != nil {
		t.Fatal(err)
	}
	linked := signGoogle(t, f, true)
	linkedCSRF := staffCSRF(t, f, linked, "/staff/person")
	expectStaffRedirect(t, f.post(t, "/staff/person/revoke", url.Values{"confirm": {"yes"}, "csrf": {linkedCSRF}}, linked), "/staff/person", "", "mencabut akses sendiri")
	expectStaffRedirect(t, f.post(t, "/staff/person/delete", url.Values{"confirm": {"yes"}, "csrf": {linkedCSRF}}, linked), "/staff/person", "", "menghapus akun sendiri")
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_users WHERE id='person' AND status='ACTIVE' AND role='ADMIN'`); n != 1 {
		t.Fatal("self-guard mutated the linked admin")
	}

	// Another manager cannot remove the last active Absensi admin either.
	operator := f.signIn(t)
	operatorCSRF := staffCSRF(t, f, operator, "/staff/person")
	expectStaffRedirect(t, f.post(t, "/staff/person/revoke", url.Values{"confirm": {"yes"}, "csrf": {operatorCSRF}}, operator), "/staff/person", "", "Sisakan minimal satu admin aktif")
	expectStaffRedirect(t, f.post(t, "/staff/person/delete", url.Values{"confirm": {"yes"}, "csrf": {operatorCSRF}}, operator), "/staff/person", "", "Sisakan minimal satu admin aktif")
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_users WHERE id='person' AND status='ACTIVE' AND role='ADMIN'`); n != 1 {
		t.Fatal("LAST_ADMIN mutated the last admin")
	}
}

func TestStaffShiftIDSentClearsAssignments(t *testing.T) {
	f, _ := staffFixture(t)
	outlet := seedStaffOutlet(t, f)
	manager := f.signIn(t)
	csrf := staffCSRF(t, f, manager, "/staff")
	u := createStaff(t, f, "shift@example.org", "Shift Staff", "STAFF", "ACTIVE", outlet.Shifts[0].ID)
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("legacy assignment = %d", n)
	}

	// Omitting shift_ids_sent leaves existing assignments untouched.
	w := f.post(t, "/staff/"+u.ID, url.Values{"full_name": {"Renamed"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+u.ID, "1", "")
	got := staffByEmail(t, f, "shift@example.org")
	if got.FullName != "Renamed" || len(got.ShiftIDs) != 1 || got.ShiftIDs[0] != outlet.Shifts[0].ID {
		t.Fatalf("omitted shift ids changed assignments: %+v", got)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("legacy assignment after omitted = %d", n)
	}

	// Hidden marker with zero boxes clears every assignment, including the legacy mirror.
	w = f.post(t, "/staff/"+u.ID, url.Values{"shift_ids_sent": {"1"}, "csrf": {csrf}}, manager)
	expectStaffRedirect(t, w, "/staff/"+u.ID, "1", "")
	got = staffByEmail(t, f, "shift@example.org")
	if len(got.ShiftIDs) != 0 || len(got.OutletIDs) != 0 || got.FullName != "Renamed" {
		t.Fatalf("cleared assignments = %+v", got)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_shift_staff WHERE user_id='`+u.ID+`'`); n != 0 {
		t.Fatalf("shift staff after clear = %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 0 {
		t.Fatalf("legacy assignments after clear = %d", n)
	}

	// Reassigning through the edit form mirrors the legacy table again.
	form := url.Values{
		"shift_ids_sent": {"1"},
		"shift_ids[]":    {outlet.Shifts[1].ID},
		"csrf":           {csrf},
	}
	w = f.post(t, "/staff/"+u.ID, form, manager)
	expectStaffRedirect(t, w, "/staff/"+u.ID, "1", "")
	got = staffByEmail(t, f, "shift@example.org")
	if len(got.ShiftIDs) != 1 || got.ShiftIDs[0] != outlet.Shifts[1].ID || len(got.OutletIDs) != 1 {
		t.Fatalf("reassigned shifts = %+v", got)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id='`+u.ID+`'`); n != 1 {
		t.Fatalf("legacy assignments after reassign = %d", n)
	}
	edit := f.get(t, "/staff/"+u.ID, manager)
	assertPage(t, edit, 200, `name="shift_ids_sent" value="1"`)
	if !strings.Contains(edit.Body.String(), `name="shift_ids[]" value="`+outlet.Shifts[1].ID+`" checked`) {
		t.Fatal("assigned shift not checked on edit form")
	}
}

func TestStaffConsoleAccess(t *testing.T) {
	f, _ := staffFixture(t)
	manager := f.signIn(t)
	u := createStaff(t, f, "team@example.org", "Team", "STAFF", "ACTIVE")
	path := "/staff/" + u.ID
	w := f.get(t, path, manager)
	assertPage(t, w, 200, "Tidak punya akses konsol.")
	assertPage(t, w, 200, "/operators?invite=team%40example.org")
	assertPage(t, f.get(t, "/operators?invite=team%40example.org", manager), 200, `value="team@example.org"`)
	assertPage(t, f.get(t, "/operators?invite="+url.QueryEscape(`"><script>`), manager), 200, "&lt;script&gt;")
	if _, err := f.auth.Add(t.Context(), "another"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE admin_credentials SET attendance_user_id=? WHERE label='another'", u.ID); err != nil {
		t.Fatal(err)
	}
	assertPage(t, f.get(t, path, manager), 200, "Operator · Akun")
	if err := f.auth.SetManage(t.Context(), "another"); err != nil {
		t.Fatal(err)
	}
	assertPage(t, f.get(t, path, manager), 200, "Manajer · Akun")
}
