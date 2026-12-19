package admin_test

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

var attendanceTestNow = time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC)

type attendanceTestFixture struct {
	fixture
	svc     *attendance.Service
	storage *attendance.LocalStorage
	google  *fakeLogin
}

func newAttendanceTestFixture(t *testing.T) attendanceTestFixture {
	t.Helper()
	f := newFixture(t)
	storage := &attendance.LocalStorage{Root: t.TempDir()}
	svc := attendance.New(attendance.Config{
		DB:            f.db,
		Storage:       storage,
		StorageDriver: "local",
		Now:           func() time.Time { return attendanceTestNow },
	})
	google := &fakeLogin{GoogleIdentity: attendance.GoogleIdentity{
		Sub: "subject", Email: "shop@example.org", EmailVerified: true,
	}}
	f.console.GoogleLogin = admin.GoogleLogin{OAuth: google, Attendance: svc}
	f.h = f.console.Handler()
	return attendanceTestFixture{fixture: f, svc: svc, storage: storage, google: google}
}

func createAttendanceTestOutlet(t *testing.T, f attendanceTestFixture, code, name string) attendance.Outlet {
	t.Helper()
	o, err := f.svc.CreateOutlet(t.Context(), "admin:setup", attendance.OutletInput{
		Code: new(code), Name: new(name),
	})
	if err != nil {
		t.Fatalf("create outlet %s: %v", code, err)
	}
	return o
}

func createAttendanceTestStaff(t *testing.T, f attendanceTestFixture, email, name, code string) attendance.User {
	t.Helper()
	in := attendance.UserInput{Email: new(email), FullName: new(name)}
	if code != "" {
		in.EmployeeCode = new(code)
	}
	u, err := f.svc.CreateUser(t.Context(), "admin:setup", in)
	if err != nil {
		t.Fatalf("create staff %s: %v", email, err)
	}
	return u
}

type attendanceLogSeed struct {
	ID           string
	UserID       string
	OutletID     string
	Date         string
	CheckType    string
	Timestamp    time.Time
	IsLate       bool
	LateMinutes  int
	Flags        string
	ShiftLabel   string
	PhotoStatus  string
	PhotoKey     string
	PhotoData    []byte
	PhotoMime    string
	PhotoStorage string
	PhotoExpires time.Time
	PhotoHash    string
}

func seedAttendanceTestLog(t *testing.T, f attendanceTestFixture, s attendanceLogSeed) {
	t.Helper()
	if s.CheckType == "" {
		s.CheckType = attendance.CheckIn
	}
	if s.Date == "" {
		s.Date = attendanceTestNow.Format("2006-01-02")
	}
	if s.Timestamp.IsZero() {
		s.Timestamp = attendanceTestNow
	}
	if s.PhotoStatus == "" {
		s.PhotoStatus = attendance.PhotoAvailable
	}
	if s.PhotoMime == "" {
		s.PhotoMime = "image/jpeg"
	}
	if s.PhotoStorage == "" {
		s.PhotoStorage = "local"
	}
	if s.PhotoExpires.IsZero() {
		s.PhotoExpires = attendanceTestNow.Add(attendance.PhotoRetention)
	}
	if s.PhotoHash == "" {
		s.PhotoHash = "internal-photo-sha-256"
	}
	if s.ShiftLabel == "" {
		s.ShiftLabel = "Pagi"
	}
	var key any
	if s.PhotoKey != "" {
		key = s.PhotoKey
	}
	var deletedAt any
	if s.PhotoStatus == attendance.PhotoDeleted {
		deletedAt = attendanceTestNow.Unix()
	}
	var flags any
	if s.Flags != "" {
		flags = s.Flags
	}
	if s.PhotoData != nil && s.PhotoKey != "" && s.PhotoStorage == "local" {
		if err := f.storage.Put(t.Context(), s.PhotoKey, s.PhotoData); err != nil {
			t.Fatalf("put photo: %v", err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO attendance_logs
		(id, user_id, outlet_id, attendance_date, check_type, server_timestamp_utc,
		 latitude, longitude, gps_accuracy_meters, distance_meters,
		 scheduled_shift_start, grace_minutes_snapshot, is_late, late_minutes, camera_facing,
		 photo_storage_key, photo_storage, photo_mime, photo_size_bytes, photo_sha256, photo_status,
		 photo_expires_at, photo_deleted_at, suspicious_flags, shift_label, scheduled_shift_end, coverage_shift_ids)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.OutletID, s.Date, s.CheckType, s.Timestamp.Unix(),
		-7.79, 110.36, 12.5, 20.5,
		"11:00", 0, boolInt(s.IsLate), s.LateMinutes, "user",
		key, s.PhotoStorage, s.PhotoMime, len(s.PhotoData), s.PhotoHash, s.PhotoStatus,
		s.PhotoExpires.Unix(), deletedAt, flags, s.ShiftLabel, "17:00", ""); err != nil {
		t.Fatalf("insert attendance log %s: %v", s.ID, err)
	}
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestAttendanceAccessNavAndReadOnly(t *testing.T) {
	plain := newFixture(t)
	plainManager := plain.signIn(t)
	for _, path := range []string{"/attendance", "/attendance/export.csv", "/attendance/log/photo"} {
		if w := plain.get(t, path, plainManager); w.Code != http.StatusNotFound {
			t.Fatalf("nil service GET %s = %d, want 404", path, w.Code)
		}
	}
	if body := plain.get(t, "/customers", plainManager).Body.String(); strings.Contains(body, `href="/attendance"`) {
		t.Fatal("nil service exposed attendance navigation")
	}

	f := newAttendanceTestFixture(t)
	seedAdmins(t, f.fixture)
	manager := f.signIn(t)
	kasir := signInNonManager(t, f.fixture)
	outlet := createAttendanceTestOutlet(t, f, "QA-ACC", "Outlet Akses")
	staff := createAttendanceTestStaff(t, f, "access.staff@example.org", "Staf Akses", "ACC-1")
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "log-access", UserID: staff.ID, OutletID: outlet.ID,
		PhotoKey: "attendance/2026/12/18/access.jpg", PhotoData: []byte("access-photo"),
	})

	for _, path := range []string{"/attendance", "/attendance/export.csv", "/attendance/log-access/photo"} {
		if w := f.get(t, path, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
			t.Fatalf("anonymous GET %s = %d %q, want 303 /", path, w.Code, w.Header().Get("Location"))
		}
		if w := f.get(t, path, kasir); w.Code != http.StatusForbidden {
			t.Fatalf("kasir GET %s = %d, want 403", path, w.Code)
		}
	}

	w := f.get(t, "/attendance", manager)
	assertPage(t, w, 200, "Staf Akses")
	body := w.Body.String()
	for _, want := range []string{
		">Kehadiran</a>",
		`href="/attendance" aria-current="page"`,
		"Kehadiran",
		`name="date"`,
		`name="outlet"`,
		`name="user"`,
		`href="/attendance/export.csv"`,
		`href="/attendance/log-access/photo"`,
		"Hari ini",
		"Outlet Akses",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("attendance page missing %q", want)
		}
	}
	if strings.Count(body, ">Kehadiran</a>") != 1 {
		t.Fatal("expected one manager-only Kehadiran main nav item")
	}

	outletsBody := f.get(t, "/outlets", manager).Body.String()
	if !strings.Contains(outletsBody, `href="/attendance"`) ||
		!strings.Contains(outletsBody, `href="/outlets" aria-current="page"`) {
		t.Fatal("Outlet page sub-nav did not include Kehadiran and mark Outlet")
	}
	staffBody := f.get(t, "/staff", manager).Body.String()
	if !strings.Contains(staffBody, `href="/attendance"`) ||
		!strings.Contains(staffBody, `href="/staff" aria-current="page"`) {
		t.Fatal("Staf page sub-nav did not include Kehadiran and mark Staf")
	}

	// An active Absensi ADMIN gets manager access through the live Google grant.
	googleCookie := signGoogle(t, f.fixture, true)
	for _, path := range []string{"/attendance", "/attendance/export.csv", "/attendance/log-access/photo"} {
		if w := f.get(t, path, googleCookie); w.Code != http.StatusOK {
			t.Fatalf("absensi manager GET %s = %d, want 200", path, w.Code)
		}
	}

	// Read-only: there are no POST attendance actions.
	if w := f.post(t, "/attendance", url.Values{}, manager); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /attendance = %d, want 405", w.Code)
	}
	if w := f.get(t, "/attendance/missing/photo", manager); w.Code != http.StatusNotFound {
		t.Fatalf("missing photo = %d, want 404", w.Code)
	}
}

func TestAttendanceListFiltersAndInvalid(t *testing.T) {
	f := newAttendanceTestFixture(t)
	manager := f.signIn(t)
	outletA := createAttendanceTestOutlet(t, f, "QA-FA", "Outlet A")
	outletB := createAttendanceTestOutlet(t, f, "QA-FB", "Outlet B")
	uA := createAttendanceTestStaff(t, f, "andi@example.org", "Andi <script>alert(1)</script>", "AND-1")
	uB := createAttendanceTestStaff(t, f, "budi@example.org", "Budi B", "BUD-1")

	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "log-1", UserID: uA.ID, OutletID: outletA.ID,
		Date: "2026-12-18", Timestamp: time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC),
		IsLate: true, LateMinutes: 32, ShiftLabel: "Shift-Satu",
	})
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "log-2", UserID: uB.ID, OutletID: outletB.ID,
		Date: "2026-12-17", Timestamp: time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC),
		ShiftLabel: "Shift-Dua",
	})
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "log-3", UserID: uB.ID, OutletID: outletA.ID,
		Date: "2026-12-18", CheckType: attendance.CheckOut,
		Timestamp:  time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC),
		ShiftLabel: "Shift-Tiga",
	})
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "log-4", UserID: uA.ID, OutletID: outletB.ID,
		Date: "2026-12-16", Timestamp: time.Date(2026, 12, 16, 2, 0, 0, 0, time.UTC),
		Flags: `["OUTSIDE_RADIUS"]`, ShiftLabel: "Shift-Empat",
	})

	w := f.get(t, "/attendance", manager)
	assertPage(t, w, 200, "Kehadiran")
	body := w.Body.String()
	for _, want := range []string{
		"Hari ini", "Outlet A", "Outlet B",
		"Shift-Satu", "Shift-Dua", "Shift-Tiga", "Shift-Empat",
		"Andi &lt;script&gt;alert(1)&lt;/script&gt;", "Terlambat", "Tepat waktu", "Check-out",
		"32 mnt", "OUTSIDE_RADIUS",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list missing %q", want)
		}
	}
	if strings.Contains(body, "<script") {
		t.Fatal("staff name was not escaped")
	}
	// Newest first, matching the service's existing order.
	order := []string{"Shift-Tiga", "Shift-Satu", "Shift-Dua", "Shift-Empat"}
	last := -1
	for _, label := range order {
		i := strings.Index(body, label)
		if i < 0 || i <= last {
			t.Fatalf("list order wrong at %q", label)
		}
		last = i
	}

	only := func(query string, present, absent []string) *httptest.ResponseRecorder {
		t.Helper()
		w := f.get(t, "/attendance?"+query, manager)
		assertPage(t, w, 200, "Kehadiran")
		body := w.Body.String()
		for _, want := range present {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", query, want)
			}
		}
		for _, unwanted := range absent {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s unexpectedly contains %q", query, unwanted)
			}
		}
		return w
	}

	dateBody := only("date=2026-12-18", []string{"Shift-Satu", "Shift-Tiga"}, []string{"Shift-Dua", "Shift-Empat"})
	if !strings.Contains(dateBody.Body.String(), `value="2026-12-18"`) {
		t.Error("date filter value not preserved")
	}
	only("outlet="+url.QueryEscape(outletA.ID), []string{"Shift-Satu", "Shift-Tiga"}, []string{"Shift-Dua", "Shift-Empat"})
	only("user="+url.QueryEscape(uB.ID), []string{"Shift-Dua", "Shift-Tiga"}, []string{"Shift-Satu", "Shift-Empat"})
	comboBody := only("date=2026-12-18&outlet="+url.QueryEscape(outletA.ID)+"&user="+url.QueryEscape(uA.ID),
		[]string{"Shift-Satu"}, []string{"Shift-Dua", "Shift-Tiga", "Shift-Empat"})
	combo := comboBody.Body.String()
	for _, want := range []string{
		"/attendance/export.csv?",
		"date=2026-12-18",
		"outlet=" + url.QueryEscape(outletA.ID),
		"user=" + url.QueryEscape(uA.ID),
		`value="2026-12-18"`,
		`selected`,
	} {
		if !strings.Contains(combo, want) {
			t.Errorf("filtered page missing %q", want)
		}
	}
	only("date=2026-12-18&outlet="+url.QueryEscape(outletB.ID)+"&user="+url.QueryEscape(uA.ID),
		[]string{"Tidak ada data"}, []string{"Shift-Satu", "Shift-Dua", "Shift-Tiga", "Shift-Empat"})

	for _, tc := range []struct {
		query string
		want  string
	}{
		{"date=not-a-date", "Tanggal tidak valid"},
		{"date=2026-02-30", "Tanggal tidak valid"},
		{"date=18-12-2026", "Tanggal tidak valid"},
		{"outlet=does-not-exist", "Outlet tidak ditemukan"},
		{"user=does-not-exist", "Staf tidak ditemukan"},
	} {
		w := f.get(t, "/attendance?"+tc.query, manager)
		assertPage(t, w, 200, tc.want)
		body := w.Body.String()
		if !strings.Contains(body, `name="date"`) || !strings.Contains(body, `name="outlet"`) || !strings.Contains(body, `name="user"`) {
			t.Errorf("%s did not render the filter form", tc.query)
		}
		for _, label := range []string{"Shift-Satu", "Shift-Dua", "Shift-Tiga", "Shift-Empat"} {
			if strings.Contains(body, label) {
				t.Errorf("%s rendered attendance rows", tc.query)
			}
		}
	}
}

func TestAttendanceCSVExport(t *testing.T) {
	f := newAttendanceTestFixture(t)
	manager := f.signIn(t)
	outlet := createAttendanceTestOutlet(t, f, "QA-CSV", "+EVIL")
	outlet2 := createAttendanceTestOutlet(t, f, "QA-CSV2", "Outlet Lain")
	u := createAttendanceTestStaff(t, f, "csv@example.org", "=1+1", "CSV-1")
	u2 := createAttendanceTestStaff(t, f, "other@example.org", "Orang Lain", "CSV-2")
	photoKey := "attendance/2026/12/18/csv-photo.jpg"
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "csv-1", UserID: u.ID, OutletID: outlet.ID,
		Date: "2026-12-18", Timestamp: time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC),
		IsLate: true, LateMinutes: 32, ShiftLabel: "=SUM(A1)",
		PhotoKey: photoKey, PhotoData: []byte("csv-photo"), PhotoHash: "csv-secret-sha",
	})
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "csv-2", UserID: u2.ID, OutletID: outlet2.ID,
		Date: "2026-12-17", Timestamp: time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC),
		ShiftLabel: "Lain",
	})

	w := f.get(t, "/attendance/export.csv", manager)
	if w.Code != http.StatusOK {
		t.Fatalf("csv status = %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("csv content-type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="attendance.csv"` {
		t.Fatalf("csv content-disposition = %q", cd)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("csv cache-control = %q", cc)
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "\ufeff") {
		t.Fatal("csv has no UTF-8 BOM")
	}
	if strings.Contains(body, "csv-secret-sha") || strings.Contains(body, photoKey) {
		t.Fatal("csv leaked photo internals")
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(records) != 3 || len(records[0]) < 8 || records[0][2] != "Staff Name" {
		t.Fatalf("csv records = %+v", records)
	}
	var found []string
	for _, rec := range records[1:] {
		if len(rec) > 4 && rec[4] == "csv@example.org" {
			found = rec
		}
	}
	if found == nil {
		t.Fatal("csv missing filtered staff row")
	}
	if found[2] != "'=1+1" || found[6] != "'+EVIL" || found[7] != "'=SUM(A1)" {
		t.Fatalf("formula cells were not neutralized: %q / %q / %q", found[2], found[6], found[7])
	}
	if !strings.Contains(found[8], "2026-12-18") || found[9] != "LATE" {
		t.Fatalf("csv row content = %+v", found)
	}

	// The same filters as the list apply to the download.
	filtered := "/attendance/export.csv?date=2026-12-18&outlet=" + url.QueryEscape(outlet.ID) + "&user=" + url.QueryEscape(u.ID)
	w = f.get(t, filtered, manager)
	if w.Code != http.StatusOK {
		t.Fatalf("filtered csv status = %d", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="attendance-2026-12-18.csv"` {
		t.Fatalf("filtered content-disposition = %q", cd)
	}
	filteredBody := w.Body.String()
	records, err = csv.NewReader(strings.NewReader(strings.TrimPrefix(filteredBody, "\ufeff"))).ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("filtered csv = %v, %v", records, err)
	}
	if strings.Contains(filteredBody, "other@example.org") || !strings.Contains(filteredBody, "csv@example.org") {
		t.Fatal("filtered csv did not match list filters")
	}

	for _, tc := range []struct {
		query string
		want  string
	}{
		{"date=bad", "Tanggal tidak valid"},
		{"outlet=does-not-exist", "Outlet tidak ditemukan"},
		{"user=does-not-exist", "Staf tidak ditemukan"},
	} {
		w := f.get(t, "/attendance/export.csv?"+tc.query, manager)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("invalid csv %s = %d %q", tc.query, w.Code, w.Body.String())
		}
		if strings.HasPrefix(w.Body.String(), "\ufeff") {
			t.Fatalf("invalid csv %s downloaded data", tc.query)
		}
	}
}

func TestAttendancePhotoProxy(t *testing.T) {
	f := newAttendanceTestFixture(t)
	seedAdmins(t, f.fixture)
	manager := f.signIn(t)
	kasir := signInNonManager(t, f.fixture)
	outlet := createAttendanceTestOutlet(t, f, "QA-PHOTO", "Outlet Foto")
	staff := createAttendanceTestStaff(t, f, "photo.staff@example.org", "Staf Foto", "PHO-1")
	photoData := []byte{0xff, 0xd8, 0xff, 0xe0, 'p', 'h', 'o', 't', 'o'}
	photoKey := "attendance/2026/12/18/photo-log.jpg"
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "photo-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-18", Timestamp: time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC),
		PhotoKey: photoKey, PhotoData: photoData, PhotoHash: "photo-secret-sha",
	})

	w := f.get(t, "/attendance/photo-log/photo", manager)
	if w.Code != http.StatusOK {
		t.Fatalf("photo status = %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Equal(w.Body.Bytes(), photoData) {
		t.Fatal("photo bytes differ")
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("photo content-type = %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("photo cache-control = %q", cc)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "inline") {
		t.Fatalf("photo content-disposition = %q", cd)
	}
	if xcto := w.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("photo nosniff = %q", xcto)
	}

	for _, tc := range []struct {
		name   string
		cookie string
		code   int
	}{
		{"anonymous", "", http.StatusSeeOther},
		{"kasir", kasir, http.StatusForbidden},
	} {
		w := f.get(t, "/attendance/photo-log/photo", tc.cookie)
		if w.Code != tc.code {
			t.Fatalf("%s photo = %d, want %d", tc.name, w.Code, tc.code)
		}
		if bytes.Equal(w.Body.Bytes(), photoData) {
			t.Fatalf("%s received photo bytes", tc.name)
		}
	}
	if w := f.get(t, "/attendance/photo-log/photo", ""); w.Header().Get("Location") != "/" {
		t.Fatalf("anonymous photo redirect = %q", w.Header().Get("Location"))
	}

	googleCookie := signGoogle(t, f.fixture, true)
	if w := f.get(t, "/attendance/photo-log/photo", googleCookie); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), photoData) {
		t.Fatalf("absensi manager photo = %d", w.Code)
	}

	list := f.get(t, "/attendance", manager).Body.String()
	if !strings.Contains(list, `href="/attendance/photo-log/photo"`) {
		t.Fatal("photo link missing from list")
	}
	if strings.Contains(list, photoKey) || strings.Contains(list, "photo-secret-sha") {
		t.Fatal("list leaked photo internals")
	}

	// Missing record: 404.
	if w := f.get(t, "/attendance/no-such-log/photo", manager); w.Code != http.StatusNotFound {
		t.Fatalf("missing record photo = %d, want 404", w.Code)
	}

	// DELETED row: tombstone, and no photo link in the list.
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "deleted-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-15", Timestamp: time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC),
		PhotoStatus: attendance.PhotoDeleted, PhotoKey: "",
	})
	w = f.get(t, "/attendance/deleted-log/photo", manager)
	assertPage(t, w, 410, "Foto sudah dihapus")
	if !strings.Contains(w.Body.String(), "retensi 7 hari") || !strings.Contains(w.Body.String(), "pada ") {
		t.Fatal("tombstone missing retention text or expiry date")
	}
	list = f.get(t, "/attendance", manager).Body.String()
	if strings.Contains(list, `href="/attendance/deleted-log/photo"`) || !strings.Contains(list, "Kedaluwarsa") {
		t.Fatal("deleted row did not show tombstone placeholder")
	}

	// Expired by time even though the row still says AVAILABLE.
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "expired-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-14", Timestamp: time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC),
		PhotoKey: "attendance/2026/12/14/expired.jpg", PhotoData: []byte("expired-photo"),
		PhotoExpires: attendanceTestNow.Add(-time.Minute),
	})
	if w := f.get(t, "/attendance/expired-log/photo", manager); w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "Foto sudah dihapus") {
		t.Fatalf("expired photo = %d", w.Code)
	}

	// Missing storage object is also a tombstone, not an internal leak.
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "missing-file-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-13", Timestamp: time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC),
		PhotoKey: "attendance/2026/12/13/gone.jpg",
	})
	if w := f.get(t, "/attendance/missing-file-log/photo", manager); w.Code != http.StatusGone {
		t.Fatalf("missing storage photo = %d, want 410", w.Code)
	}

	// A row written on another storage backend cannot be read here.
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "other-backend-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-12", Timestamp: time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC),
		PhotoKey: "attendance/2026/12/12/remote.jpg", PhotoStorage: "r2",
	})
	if w := f.get(t, "/attendance/other-backend-log/photo", manager); w.Code != http.StatusNotFound {
		t.Fatalf("other backend photo = %d, want 404", w.Code)
	}

	// A storage key can never point outside the storage root.
	outside := filepath.Join(filepath.Dir(f.storage.Root), "attendance-secret.txt")
	if err := os.WriteFile(outside, []byte("TOP-SECRET-OUTSIDE-ROOT"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	seedAttendanceTestLog(t, f, attendanceLogSeed{
		ID: "traversal-log", UserID: staff.ID, OutletID: outlet.ID,
		Date: "2026-12-11", Timestamp: time.Date(2026, 12, 11, 4, 0, 0, 0, time.UTC),
		PhotoKey: "../attendance-secret.txt",
	})
	w = f.get(t, "/attendance/traversal-log/photo", manager)
	if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "TOP-SECRET-OUTSIDE-ROOT") {
		t.Fatalf("traversal photo leaked file: %d", w.Code)
	}
}
