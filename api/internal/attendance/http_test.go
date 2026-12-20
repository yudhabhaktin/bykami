package attendance

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

const (
	testOutletLat  = -7.7928
	testOutletLng  = 110.3656
	testMobileUA   = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	testWebhookSec = "whsec_test"
)

type fakeOAuth struct {
	ident GoogleIdentity
	err   error
}

func (f *fakeOAuth) AuthURL(state, _ string) string {
	return "https://accounts.google.com/o/oauth2/v2/auth?state=" + url.QueryEscape(state)
}

func (f *fakeOAuth) Exchange(context.Context, string, string) (GoogleIdentity, error) {
	if f.err != nil {
		return GoogleIdentity{}, f.err
	}
	return f.ident, nil
}

type testEnv struct {
	t       *testing.T
	db      *sql.DB
	svc     *Service
	storage *LocalStorage
	h       http.Handler
	clock   time.Time
	oauth   *fakeOAuth
}

func newTestEnv(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ls := &LocalStorage{Root: t.TempDir()}
	e := &testEnv{
		t:       t,
		db:      db,
		storage: ls,
		clock:   time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC), // 11:00 WIB
		oauth:   &fakeOAuth{},
	}
	cfg := Config{
		DB:            db,
		Storage:       ls,
		Now:           func() time.Time { return e.clock },
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		OAuth:         e.oauth,
		AdminEmails:   []string{"boss@example.com"},
		PublicURL:     "https://absensi.bykami.id",
		SecureCookies: false,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	e.svc = New(cfg)
	e.h = e.svc.Handler()
	return e
}

func (e *testEnv) setClock(t time.Time) { e.clock = t }

func bossIdent() GoogleIdentity {
	return GoogleIdentity{Sub: "sub-boss", Email: "boss@example.com", Name: "Boss", EmailVerified: true}
}

// login runs the whole Google authorization-code flow against the handler and
// returns the session cookie value (empty when the sign-in ended pending) plus
// the redirect Location.
func (e *testEnv) login(ident GoogleIdentity) (session, location string) {
	e.t.Helper()
	e.oauth.ident = ident
	e.oauth.err = nil

	start := httptest.NewRecorder()
	e.h.ServeHTTP(start, httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/start", nil))
	if start.Code != http.StatusFound {
		e.t.Fatalf("oauth start: status %d body %s", start.Code, start.Body.String())
	}
	loc, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	state := loc.Query().Get("state")
	var oauthCookie *http.Cookie
	for _, c := range start.Result().Cookies() {
		if c.Name == oauthCookieName {
			oauthCookie = c
		}
	}
	if oauthCookie == nil || state == "" {
		e.t.Fatalf("oauth start gave no state cookie (state=%q)", state)
	}

	cbReq := httptest.NewRequest(http.MethodGet,
		"/api/v1/auth/google/callback?state="+url.QueryEscape(state)+"&code=test-code", nil)
	cbReq.AddCookie(oauthCookie)
	cb := httptest.NewRecorder()
	e.h.ServeHTTP(cb, cbReq)
	location = cb.Header().Get("Location")
	for _, c := range cb.Result().Cookies() {
		if c.Name == "bykami-attendance" && c.Value != "" && c.MaxAge >= 0 {
			session = c.Value
		}
	}
	return session, location
}

func (e *testEnv) mustLogin(ident GoogleIdentity) string {
	e.t.Helper()
	token, loc := e.login(ident)
	if token == "" {
		e.t.Fatalf("login for %s did not issue a session (redirect %q)", ident.Email, loc)
	}
	return token
}

// setup creates an outlet, one staff account assigned to it, and logs both the
// admin and the staff member in.
func (e *testEnv) setup(requireCheckout bool) (adminSess, staffSess string, outlet Outlet, staff User) {
	e.t.Helper()
	adminSess = e.mustLogin(bossIdent())
	code, name, addr := "PB-MLG-01", "Photobox Malioboro", "Malioboro, Yogyakarta"
	lat, lng := testOutletLat, testOutletLng
	in := OutletInput{Code: &code, Name: &name, Address: &addr, Latitude: &lat, Longitude: &lng, RequireCheckout: &requireCheckout}
	var err error
	outlet, err = e.svc.CreateOutlet(context.Background(), "", in)
	if err != nil {
		e.t.Fatalf("create outlet: %v", err)
	}
	outletID := outlet.ID
	email, full, emp := "staff@example.com", "Staf Satu", "STF-001"
	staff, err = e.svc.CreateUser(context.Background(), "", UserInput{
		Email: &email, FullName: &full, EmployeeCode: &emp, OutletIDs: &[]string{outletID},
	})
	if err != nil {
		e.t.Fatalf("create staff: %v", err)
	}
	staffSess = e.mustLogin(GoogleIdentity{Sub: "sub-staff", Email: email, Name: full, EmailVerified: true})
	return
}

func (e *testEnv) registerStaff(email, name, code string, outletIDs ...string) (User, GoogleIdentity) {
	e.t.Helper()
	in := UserInput{Email: &email, FullName: &name}
	if code != "" {
		in.EmployeeCode = &code
	}
	if len(outletIDs) > 0 {
		in.OutletIDs = &outletIDs
	}
	u, err := e.svc.CreateUser(context.Background(), "", in)
	if err != nil {
		e.t.Fatalf("register staff %s: %v", email, err)
	}
	ident := GoogleIdentity{Sub: "sub-" + email, Email: email, Name: name, EmailVerified: true}
	return u, ident
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > PhotoMaxUploadBytes {
		t.Fatalf("fixture photo is %d bytes, above the upload cap", buf.Len())
	}
	return buf.Bytes()
}

func metersNorth(lat, meters float64) float64 {
	return lat + meters/(6371000*math.Pi/180)
}

func gpsFields(outlet Outlet, lat, lng, accuracy float64) map[string]string {
	return map[string]string{
		"outlet_id":       outlet.ID,
		"latitude":        strconv.FormatFloat(lat, 'f', 7, 64),
		"longitude":       strconv.FormatFloat(lng, 'f', 7, 64),
		"accuracy_meters": strconv.FormatFloat(accuracy, 'f', 2, 64),
		"camera_facing":   "environment",
	}
}

func (e *testEnv) postMultipart(path, cookie string, fields map[string]string, photo []byte, ua string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if photo != nil {
		part, err := mw.CreateFormFile("photo", "photo.jpg")
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = part.Write(photo)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "fetch")
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "bykami-attendance", Value: cookie})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) doJSON(method, path, cookie string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("X-Requested-With", "fetch")
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "bykami-attendance", Value: cookie})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) get(path, cookie string) *httptest.ResponseRecorder {
	return e.doJSON(http.MethodGet, path, cookie, nil)
}

func (e *testEnv) checkIn(staffSess string, outlet Outlet, lat, lng, accuracy float64, photo []byte, extra map[string]string) *httptest.ResponseRecorder {
	fields := gpsFields(outlet, lat, lng, accuracy)
	for k, v := range extra {
		fields[k] = v
	}
	return e.postMultipart("/api/v1/attendance/check-in", staffSess, fields, photo, testMobileUA)
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) (string, string, map[string]any) {
	t.Helper()
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not the error shape: %s", rec.Body.String())
	}
	return body.Error.Code, body.Error.Message, body.Error.Details
}

func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, status, rec.Body.String())
	}
	got, _, _ := errorCode(t, rec)
	if got != code {
		t.Fatalf("error code = %q, want %q; body: %s", got, code, rec.Body.String())
	}
}

func decodeReceipt(t *testing.T, rec *httptest.ResponseRecorder) Receipt {
	t.Helper()
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
	var r Receipt
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode receipt: %v; body: %s", err, rec.Body.String())
	}
	return r
}

// ---- sign-in / administration ----

func TestGoogleSignInPendingApprovalAndAdminPages(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()

	// Unknown Google account → PENDING, no session.
	newIdent := GoogleIdentity{Sub: "sub-new", Email: "newstaff@example.com", Name: "New Staff", EmailVerified: true}
	pendingSess, loc := e.login(newIdent)
	if pendingSess != "" {
		t.Fatal("pending user received a session")
	}
	if loc != "/?status=pending" {
		t.Fatalf("pending redirect = %q", loc)
	}
	// No cookie → 401 structured error.
	expectError(t, e.get("/api/v1/auth/me", ""), 401, "UNAUTHENTICATED")

	// Allowlisted email becomes ADMIN on first sign-in.
	adminSess, loc := e.login(bossIdent())
	if adminSess == "" || loc != "/" {
		t.Fatalf("admin login: session=%v loc=%q", adminSess != "", loc)
	}
	rec := e.get("/api/v1/auth/me", adminSess)
	if rec.Code != 200 {
		t.Fatalf("auth/me: %d %s", rec.Code, rec.Body.String())
	}
	var me User
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me.Role != RoleAdmin || me.Status != StatusActive {
		t.Fatalf("boss = %+v", me)
	}

	// CSRF header is required on mutations.
	noHeader := httptest.NewRequest(http.MethodPost, "/api/v1/admin/outlets", strings.NewReader(`{"code":"X1","name":"X"}`))
	noHeader.Header.Set("Content-Type", "application/json")
	noHeader.AddCookie(&http.Cookie{Name: "bykami-attendance", Value: adminSess})
	noHeaderRec := httptest.NewRecorder()
	e.h.ServeHTTP(noHeaderRec, noHeader)
	expectError(t, noHeaderRec, 403, "CSRF_HEADER_MISSING")

	// Outlet create via API applies defaults.
	outRec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets", adminSess, map[string]any{
		"code": "PB-MLG-01", "name": "Photobox Malioboro", "address": "Malioboro",
		"latitude": testOutletLat, "longitude": testOutletLng,
	})
	if outRec.Code != 201 {
		t.Fatalf("create outlet: %d %s", outRec.Code, outRec.Body.String())
	}
	var outlet Outlet
	_ = json.Unmarshal(outRec.Body.Bytes(), &outlet)
	if outlet.RadiusMeters != 75 || outlet.MaxAccuracyMeters != 100 || outlet.Timezone != "Asia/Jakarta" ||
		outlet.ShiftStartTime != "11:00" || outlet.GraceMinutes != 0 || outlet.CheckinOpenBeforeMinutes != 180 ||
		outlet.CheckinCloseAfterMinutes != 360 || !outlet.IsActive || outlet.RequireCheckout {
		t.Fatalf("outlet defaults wrong: %+v", outlet)
	}

	// Radius 0 is refused; large geofence radii (2 km, 10 km, ...) are allowed.
	badRec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets", adminSess, map[string]any{
		"code": "PB-BAD-01", "name": "Bad", "latitude": 0, "longitude": 0, "radius_meters": 0,
	})
	expectError(t, badRec, 400, "RADIUS_INVALID")
	bigRec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets", adminSess, map[string]any{
		"code": "PB-BIG-01", "name": "Big Radius", "latitude": 0, "longitude": 0, "radius_meters": 10000,
	})
	if bigRec.Code != 201 {
		t.Fatalf("create outlet with 10 km radius: %d %s", bigRec.Code, bigRec.Body.String())
	}
	var bigOutlet Outlet
	_ = json.Unmarshal(bigRec.Body.Bytes(), &bigOutlet)
	if bigOutlet.RadiusMeters != 10000 {
		t.Fatalf("created radius = %d, want 10000", bigOutlet.RadiusMeters)
	}
	editRec := e.doJSON(http.MethodPatch, "/api/v1/admin/outlets/"+outlet.ID, adminSess, map[string]any{"radius_meters": 2000})
	if editRec.Code != 200 {
		t.Fatalf("edit outlet radius: %d %s", editRec.Code, editRec.Body.String())
	}
	var edited Outlet
	_ = json.Unmarshal(editRec.Body.Bytes(), &edited)
	if edited.RadiusMeters != 2000 {
		t.Fatalf("edited radius = %d, want 2000", edited.RadiusMeters)
	}

	// The admin users page lists the pending user.
	usersRec := e.get("/api/v1/admin/users", adminSess)
	if usersRec.Code != 200 {
		t.Fatalf("admin/users: %d %s", usersRec.Code, usersRec.Body.String())
	}
	var usersBody struct{ Items []User }
	_ = json.Unmarshal(usersRec.Body.Bytes(), &usersBody)
	var pending User
	for _, u := range usersBody.Items {
		if u.Email == "newstaff@example.com" {
			pending = u
		}
	}
	if pending.ID == "" || pending.Status != StatusPending {
		t.Fatalf("pending user not listed: %+v", usersBody.Items)
	}

	// Approve + assign to the outlet.
	patchRec := e.doJSON(http.MethodPatch, "/api/v1/admin/users/"+pending.ID, adminSess, map[string]any{
		"status": "ACTIVE", "outlet_ids": []string{outlet.ID},
	})
	if patchRec.Code != 200 {
		t.Fatalf("approve: %d %s", patchRec.Code, patchRec.Body.String())
	}

	// Now that account can sign in and sees its outlet.
	staffSess, loc := e.login(newIdent)
	if staffSess == "" || loc != "/" {
		t.Fatalf("approved staff could not sign in: %q", loc)
	}
	todayRec := e.get("/api/v1/staff/today", staffSess)
	if todayRec.Code != 200 {
		t.Fatalf("staff/today: %d %s", todayRec.Code, todayRec.Body.String())
	}
	var today StaffToday
	_ = json.Unmarshal(todayRec.Body.Bytes(), &today)
	if len(today.Outlets) != 1 || today.Outlets[0].ID != outlet.ID {
		t.Fatalf("staff today outlets = %+v", today.Outlets)
	}
	if len(today.Outlets[0].Shifts) != 1 || today.Outlets[0].Shifts[0].AttendanceDate != "2026-12-18" || !today.Outlets[0].Shifts[0].InWindow {
		t.Fatalf("shift options = %+v", today.Outlets[0].Shifts)
	}
	if today.Outlets[0].CheckIn != nil {
		t.Fatalf("unexpected check-in: %+v", today.Outlets[0].CheckIn)
	}

	// Admin registering a staff member directly (the "register staff" page).
	regRec := e.doJSON(http.MethodPost, "/api/v1/admin/users", adminSess, map[string]any{
		"email": "registered@example.com", "full_name": "Registered Staff", "employee_code": "STF-9",
		"outlet_ids": []string{outlet.ID},
	})
	if regRec.Code != 201 {
		t.Fatalf("register staff: %d %s", regRec.Code, regRec.Body.String())
	}
	var registered User
	_ = json.Unmarshal(regRec.Body.Bytes(), &registered)
	if registered.Status != StatusActive || registered.Role != RoleStaff || registered.EmployeeCode != "STF-9" {
		t.Fatalf("registered user = %+v", registered)
	}
	staff2, ident2 := e.registerStaff("another@example.com", "Another", "STF-2", outlet.ID)
	_ = staff2
	if sess, _ := e.login(ident2); sess == "" {
		t.Fatal("second registered staff could not sign in")
	}

	// Disabled users cannot sign in even with a live session.
	disableRec := e.doJSON(http.MethodPatch, "/api/v1/admin/users/"+staff2.ID, adminSess, map[string]any{"status": "DISABLED"})
	if disableRec.Code != 200 {
		t.Fatalf("disable: %d %s", disableRec.Code, disableRec.Body.String())
	}
	if sess, loc := e.login(ident2); sess != "" || loc != "/?status=disabled" {
		t.Fatalf("disabled user sign-in: sess=%v loc=%q", sess != "", loc)
	}

	// Non-admin cannot reach admin pages.
	expectError(t, e.get("/api/v1/admin/users", staffSess), 403, "FORBIDDEN")

	// The persistence layer has real rows; nothing is in memory only.
	var n int
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM attendance_users`).Scan(&n); err != nil || n < 3 {
		t.Fatalf("users in db = %d err=%v", n, err)
	}
}

// ---- check-in validation ----

func TestCheckInValidationChain(t *testing.T) {
	photo := testJPEG(t, 400, 400)

	t.Run("missing photo", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, nil, nil)
		expectError(t, rec, 400, "PHOTO_REQUIRED")
	})

	t.Run("non-image disguised as jpg", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, []byte("not an image at all"), nil)
		expectError(t, rec, 400, "PHOTO_INVALID_FORMAT")
	})

	t.Run("too small image", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		small := testJPEG(t, 120, 120)
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, small, nil)
		expectError(t, rec, 400, "PHOTO_INVALID_FORMAT")
	})

	t.Run("oversized photo", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		big := bytes.Repeat([]byte{0xFF}, PhotoMaxUploadBytes+1)
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, big, nil)
		expectError(t, rec, 413, "PHOTO_TOO_LARGE")
	})

	t.Run("missing gps", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		fields := map[string]string{"outlet_id": outlet.ID, "accuracy_meters": "20"}
		rec := e.postMultipart("/api/v1/attendance/check-in", staffSess, fields, photo, testMobileUA)
		expectError(t, rec, 400, "GPS_REQUIRED")
		for _, raw := range []string{"", "abc", "NaN", "95", "0"} {
			f := gpsFields(outlet, testOutletLat, testOutletLng, 20)
			if raw == "95" {
				f["latitude"] = raw
			} else if raw == "0" {
				f["accuracy_meters"] = raw
			} else {
				f["longitude"] = raw
			}
			rec := e.postMultipart("/api/v1/attendance/check-in", staffSess, f, photo, testMobileUA)
			expectError(t, rec, 400, "GPS_REQUIRED")
		}
	})

	t.Run("poor accuracy", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 150, photo, nil)
		expectError(t, rec, 422, "GPS_ACCURACY_TOO_LOW")
	})

	t.Run("outside radius 76 m", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		rec := e.checkIn(staffSess, outlet, metersNorth(testOutletLat, 76), testOutletLng, 20, photo, nil)
		expectError(t, rec, 422, "OUT_OF_RADIUS")
		_, _, details := errorCode(t, rec)
		if d, ok := details["distance_meters"].(float64); !ok || d < 75 || d > 77 {
			t.Fatalf("distance detail = %v", details["distance_meters"])
		}
	})

	t.Run("inside radius 74 m", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		rec := e.checkIn(staffSess, outlet, metersNorth(testOutletLat, 74), testOutletLng, 20, photo, nil)
		receipt := decodeReceipt(t, rec)
		if receipt.DistanceMeters < 73 || receipt.DistanceMeters > 75 {
			t.Fatalf("receipt distance = %v", receipt.DistanceMeters)
		}
		// Duplicate same day.
		dup := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil)
		expectError(t, dup, 409, "ALREADY_CHECKED_IN")
	})

	t.Run("unassigned outlet", func(t *testing.T) {
		e := newTestEnv(t, nil)
		adminSess, staffSess, outlet, _ := e.setup(false)
		code, name := "PB-JKT-01", "Other Outlet"
		lat, lng := -6.2607, 106.8139
		other, err := e.svc.CreateOutlet(context.Background(), "", OutletInput{Code: &code, Name: &name, Latitude: &lat, Longitude: &lng})
		if err != nil {
			t.Fatal(err)
		}
		// Even with valid GPS and photo, assignment is checked first.
		rec := e.checkIn(staffSess, other, lat, lng, 20, photo, nil)
		expectError(t, rec, 403, "OUTLET_NOT_ASSIGNED")
		// Same outlet list via admin sees both.
		var list struct{ Items []Outlet }
		_ = json.Unmarshal(e.get("/api/v1/admin/outlets", adminSess).Body.Bytes(), &list)
		if len(list.Items) != 2 {
			t.Fatalf("outlets = %d", len(list.Items))
		}
		_ = outlet
	})

	t.Run("shift window closed", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, staffSess, outlet, _ := e.setup(false)
		// 07:59:59 WIB — one second before the 08:00 opening.
		e.setClock(time.Date(2026, 12, 18, 0, 59, 59, 0, time.UTC))
		rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil)
		expectError(t, rec, 422, "SHIFT_WINDOW_CLOSED")
	})

	t.Run("unauthenticated", func(t *testing.T) {
		e := newTestEnv(t, nil)
		_, _, outlet, _ := e.setup(false)
		rec := e.checkIn("", outlet, testOutletLat, testOutletLng, 20, photo, nil)
		expectError(t, rec, 401, "UNAUTHENTICATED")
	})
}

func TestCheckInIgnoresClientClockAndComputesLateness(t *testing.T) {
	e := newTestEnv(t, nil)
	_, staffSess, outlet, _ := e.setup(false)
	photo := testJPEG(t, 320, 240)

	// 11:32 WIB on the server.
	serverNow := time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC)
	e.setClock(serverNow)

	rec := e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 18, photo, map[string]string{
		// A client trying to look on time and in the past.
		"is_late":              "false",
		"late_minutes":         "0",
		"timestamp":            "2020-01-01T00:00:00Z",
		"server_timestamp_utc": "2020-01-01T00:00:00Z",
		"client_captured_at":   "2026-12-18T04:10:00Z",
	})
	receipt := decodeReceipt(t, rec)
	if !receipt.IsLate || receipt.LateMinutes != 32 {
		t.Fatalf("lateness = isLate:%v late:%d, want true/32", receipt.IsLate, receipt.LateMinutes)
	}
	if receipt.ServerTimestampUTC != "2026-12-18T04:32:00.000Z" {
		t.Fatalf("server timestamp = %s", receipt.ServerTimestampUTC)
	}
	if receipt.LocalTimeDisplay != "2026-12-18 11:32:00 WIB" {
		t.Fatalf("local display = %q", receipt.LocalTimeDisplay)
	}
	// client_captured_at is 22 minutes before the server clock → drift flag.
	foundDrift := false
	for _, f := range receipt.SuspiciousFlags {
		if f == "LARGE_CLIENT_CLOCK_DRIFT" {
			foundDrift = true
		}
	}
	if !foundDrift {
		t.Fatalf("flags = %v, want LARGE_CLIENT_CLOCK_DRIFT", receipt.SuspiciousFlags)
	}
	if receipt.PhotoExpiresAt != "2026-12-25T04:32:00.000Z" {
		t.Fatalf("photo expiry = %s, want +7 days", receipt.PhotoExpiresAt)
	}

	var (
		isLate   int
		lateMin  int
		serverTS int64
		date     string
		expires  int64
		sha      string
		key      sql.NullString
		status   string
		distance float64
		accuracy float64
		flags    sql.NullString
	)
	if err := e.db.QueryRow(`SELECT is_late, late_minutes, server_timestamp_utc, attendance_date, photo_expires_at,
		photo_sha256, photo_storage_key, photo_status, distance_meters, gps_accuracy_meters, suspicious_flags
		FROM attendance_logs WHERE id = ?`, receipt.ID).Scan(&isLate, &lateMin, &serverTS, &date, &expires, &sha, &key, &status, &distance, &accuracy, &flags); err != nil {
		t.Fatal(err)
	}
	if isLate != 1 || lateMin != 32 || serverTS != serverNow.Unix() || date != "2026-12-18" ||
		expires != serverNow.Add(PhotoRetention).Unix() || status != PhotoAvailable {
		t.Fatalf("row = isLate:%d late:%d ts:%d date:%s expires:%d status:%s", isLate, lateMin, serverTS, date, expires, status)
	}
	if len(sha) != 64 || !key.Valid || !strings.HasPrefix(key.String, "attendance/2026/12/18/") {
		t.Fatalf("photo internals: sha=%q key=%v", sha, key)
	}
}

func TestCheckOutFlow(t *testing.T) {
	e := newTestEnv(t, nil)
	_, staffSess, outlet, _ := e.setup(true)
	photo := testJPEG(t, 400, 400)
	e.setClock(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)) // 11:00 WIB, on time

	outFields := gpsFields(outlet, testOutletLat, testOutletLng, 20)
	// Check-out before any check-in.
	rec := e.postMultipart("/api/v1/attendance/check-out", staffSess, outFields, photo, testMobileUA)
	expectError(t, rec, 422, "CHECK_IN_REQUIRED")

	in := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))
	if in.IsLate || in.LateMinutes != 0 || in.CheckType != CheckIn {
		t.Fatalf("check-in = %+v", in)
	}

	// 18:30 WIB — past the 17:00 arrival-window close. A check-out is gated by
	// the day's check-in, not by the arrival window, and still records no
	// lateness.
	e.setClock(time.Date(2026, 12, 18, 11, 30, 0, 0, time.UTC))
	out := decodeReceipt(t, e.postMultipart("/api/v1/attendance/check-out", staffSess, outFields, photo, testMobileUA))
	if out.CheckType != CheckOut || out.IsLate || out.LateMinutes != 0 {
		t.Fatalf("check-out = %+v", out)
	}
	dup := e.postMultipart("/api/v1/attendance/check-out", staffSess, outFields, photo, testMobileUA)
	expectError(t, dup, 409, "ALREADY_CHECKED_OUT")

	// The ON_TIME filter only selects CHECK_IN rows; the checkout above is
	// not "on time", it simply has no lateness.
	adminSess := e.mustLogin(bossIdent())
	var onTime struct {
		Items []LogItem `json:"items"`
		Total int       `json:"total"`
	}
	rec = e.get("/api/v1/admin/attendance?status=ON_TIME", adminSess)
	_ = json.Unmarshal(rec.Body.Bytes(), &onTime)
	if onTime.Total != 1 || len(onTime.Items) != 1 || onTime.Items[0].CheckType != CheckIn {
		t.Fatalf("ON_TIME filter = %+v, want only the CHECK_IN row", onTime)
	}

	// History shows both.
	var hist struct {
		Items []LogItem `json:"items"`
		Total int       `json:"total"`
	}
	rec = e.get("/api/v1/staff/history", staffSess)
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if hist.Total != 2 || len(hist.Items) != 2 {
		t.Fatalf("history total=%d items=%d", hist.Total, len(hist.Items))
	}
}

// ---- photo access ----

func TestPhotoServingAndAccessControl(t *testing.T) {
	e := newTestEnv(t, nil)
	adminSess, staffSess, outlet, _ := e.setup(false)
	photo := testJPEG(t, 400, 400)
	receipt := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	// Owner can fetch, with the required headers.
	rec := e.get("/api/v1/attendance/"+receipt.ID+"/photo", staffSess)
	if rec.Code != 200 {
		t.Fatalf("owner photo: %d %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", rec.Header().Get("X-Content-Type-Options"))
	}
	if b := rec.Body.Bytes(); len(b) < 100 || b[0] != 0xFF || b[1] != 0xD8 {
		t.Errorf("body is not JPEG (%d bytes)", len(b))
	}

	// Another staff member is refused, on both photo routes.
	_, otherIdent := e.registerStaff("other@example.com", "Other Staff", "STF-002", outlet.ID)
	otherSess := e.mustLogin(otherIdent)
	expectError(t, e.get("/api/v1/attendance/"+receipt.ID+"/photo", otherSess), 403, "FORBIDDEN")
	expectError(t, e.get("/api/v1/admin/attendance/"+receipt.ID+"/photo", otherSess), 403, "FORBIDDEN")

	// Admin can use both routes.
	for _, path := range []string{"/api/v1/attendance/" + receipt.ID + "/photo", "/api/v1/admin/attendance/" + receipt.ID + "/photo"} {
		rec := e.get(path, adminSess)
		if rec.Code != 200 {
			t.Errorf("admin %s: %d", path, rec.Code)
		}
	}

	// Anonymous is refused.
	expectError(t, e.get("/api/v1/attendance/"+receipt.ID+"/photo", ""), 401, "UNAUTHENTICATED")
	expectError(t, e.get("/api/v1/attendance/does-not-exist/photo", staffSess), 404, "NOT_FOUND")
}

// ---- retention cleanup ----

func TestRetentionCleanup(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)
	e.setClock(t0)
	adminSess := e.mustLogin(bossIdent())

	code, name := "PB-MLG-01", "Photobox Malioboro"
	lat, lng := testOutletLat, testOutletLng
	outlet, err := e.svc.CreateOutlet(ctx, "", OutletInput{Code: &code, Name: &name, Latitude: &lat, Longitude: &lng})
	if err != nil {
		t.Fatal(err)
	}
	photo := testJPEG(t, 400, 400)
	staffA, identA := e.registerStaff("a@example.com", "Staff A", "A1", outlet.ID)
	_, identB := e.registerStaff("b@example.com", "Staff B", "B1", outlet.ID)
	sessA := e.mustLogin(identA)
	receiptA := decodeReceipt(t, e.checkIn(sessA, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	// One day later, Staff B checks in.
	e.setClock(t0.Add(24 * time.Hour))
	sessB := e.mustLogin(identB)
	receiptB := decodeReceipt(t, e.checkIn(sessB, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	var keyA, keyB string
	if err := e.db.QueryRow(`SELECT photo_storage_key FROM attendance_logs WHERE id = ?`, receiptA.ID).Scan(&keyA); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRow(`SELECT photo_storage_key FROM attendance_logs WHERE id = ?`, receiptB.ID).Scan(&keyB); err != nil {
		t.Fatal(err)
	}

	// Just past A's seven-day expiry, B is still inside its window.
	e.setClock(t0.Add(PhotoRetention + time.Minute))
	adminSess = e.mustLogin(bossIdent())

	// Dry run: counts A, changes nothing.
	rec := e.doJSON(http.MethodPost, "/api/v1/admin/cleanup/run", adminSess, map[string]any{"dryRun": true})
	if rec.Code != 200 {
		t.Fatalf("dry run: %d %s", rec.Code, rec.Body.String())
	}
	var dry CleanupResult
	_ = json.Unmarshal(rec.Body.Bytes(), &dry)
	if !dry.DryRun || dry.Scanned != 1 || dry.Deleted != 0 {
		t.Fatalf("dry run result = %+v", dry)
	}
	if _, err := e.storage.Get(ctx, keyA); err != nil {
		t.Fatalf("dry run deleted A's file: %v", err)
	}

	// Real run: deletes A's file, marks the row, leaves B alone.
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/cleanup/run", adminSess, map[string]any{"dryRun": false})
	if rec.Code != 200 {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	var real CleanupResult
	_ = json.Unmarshal(rec.Body.Bytes(), &real)
	if real.DryRun || real.Scanned != 1 || real.Deleted != 1 || real.Failed != 0 {
		t.Fatalf("cleanup result = %+v", real)
	}
	if _, err := e.storage.Get(ctx, keyA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("A's file still readable: %v", err)
	}
	var (
		status    string
		deletedAt sql.NullInt64
		key       sql.NullString
		serverTS  int64
		lateMin   int
		latRow    float64
	)
	if err := e.db.QueryRow(`SELECT photo_status, photo_deleted_at, photo_storage_key, server_timestamp_utc, late_minutes, latitude
		FROM attendance_logs WHERE id = ?`, receiptA.ID).Scan(&status, &deletedAt, &key, &serverTS, &lateMin, &latRow); err != nil {
		t.Fatal(err)
	}
	if status != PhotoDeleted || !deletedAt.Valid || key.Valid {
		t.Fatalf("row after purge: status=%s deletedAt=%v key=%v", status, deletedAt, key)
	}
	if serverTS != t0.Unix() || latRow != testOutletLat || staffA.ID == "" || lateMin != 0 {
		t.Fatalf("purge touched attendance fields: ts=%d lat=%v late=%d", serverTS, latRow, lateMin)
	}

	// Purged photo is 410 PHOTO_EXPIRED.
	sessA = e.mustLogin(identA)
	expectError(t, e.get("/api/v1/attendance/"+receiptA.ID+"/photo", sessA), 410, "PHOTO_EXPIRED")

	// B's file and row are intact.
	if _, err := e.storage.Get(ctx, keyB); err != nil {
		t.Fatalf("B's file was purged: %v", err)
	}
	var statusB string
	_ = e.db.QueryRow(`SELECT photo_status FROM attendance_logs WHERE id = ?`, receiptB.ID).Scan(&statusB)
	if statusB != PhotoAvailable {
		t.Fatalf("B status = %s", statusB)
	}

	// Both runs were recorded.
	var runs struct{ Items []CleanupRun }
	_ = json.Unmarshal(e.get("/api/v1/admin/cleanup/runs", adminSess).Body.Bytes(), &runs)
	if len(runs.Items) != 2 {
		t.Fatalf("cleanup runs recorded = %d, want 2", len(runs.Items))
	}
	if !runs.Items[0].DryRun && runs.Items[1].DryRun {
		// newest first: real run then dry run
	} else if runs.Items[0].DryRun && !runs.Items[1].DryRun {
	} else {
		t.Fatalf("unexpected run order: %+v", runs.Items)
	}
}

// ---- notifications ----

type webhookRecorder struct {
	mu       sync.Mutex
	requests int
	bodies   [][]byte
	headers  []http.Header
	fail     atomic.Bool
}

func (w *webhookRecorder) handler(wr http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.mu.Lock()
	w.requests++
	w.bodies = append(w.bodies, body)
	w.headers = append(w.headers, r.Header.Clone())
	w.mu.Unlock()
	if w.fail.Load() {
		http.Error(wr, "boom", http.StatusInternalServerError)
		return
	}
	wr.WriteHeader(http.StatusOK)
}

func (w *webhookRecorder) snapshot() (int, [][]byte, []http.Header) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requests, append([][]byte(nil), w.bodies...), append([]http.Header(nil), w.headers...)
}

func TestNotificationResilienceAndRetry(t *testing.T) {
	hook := &webhookRecorder{}
	hook.fail.Store(true)
	hookSrv := httptest.NewServer(http.HandlerFunc(hook.handler))
	defer hookSrv.Close()

	e := newTestEnv(t, func(c *Config) {
		c.WebhookURL = hookSrv.URL
		c.WebhookSecret = testWebhookSec
	})
	_, staffSess, outlet, _ := e.setup(false)
	photo := testJPEG(t, 400, 400)

	// Webhook returns 500, but the check-in still succeeds.
	receipt := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	var (
		status  string
		attempt int
		lastErr sql.NullString
	)
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := e.db.QueryRow(`SELECT status, attempt_count, last_error FROM attendance_outbox WHERE attendance_log_id = ?`, receipt.ID).
			Scan(&status, &attempt, &lastErr)
		if err != nil {
			t.Fatal(err)
		}
		if attempt >= 1 && lastErr.Valid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("outbox was never attempted and failed: status=%s attempt=%d err=%q", status, attempt, lastErr.String)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "PENDING" || !lastErr.Valid || !strings.Contains(lastErr.String, "500") {
		t.Fatalf("outbox after failure: status=%s attempt=%d err=%q", status, attempt, lastErr.String)
	}

	n, bodies, headers := hook.snapshot()
	if n != 1 {
		t.Fatalf("webhook calls = %d, want 1", n)
	}
	// Signature and payload sanity: no photo, no internals.
	wantSig := "sha256=" + hmacHex(testWebhookSec, bodies[0])
	if got := headers[0].Get("X-Bykami-Signature"); got != wantSig {
		t.Fatalf("signature = %q, want %q", got, wantSig)
	}
	body := string(bodies[0])
	for _, forbidden := range []string{"photo_storage_key", "photo_sha256", "attendance/2026/"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("webhook payload leaks %q", forbidden)
		}
	}
	var payload notificationPayload
	if err := json.Unmarshal(bodies[0], &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Event != "attendance.check_in" || payload.OutletName != "Photobox Malioboro" ||
		payload.StaffName != "Staf Satu" || payload.EmployeeCode != "STF-001" || payload.Status != "ON_TIME" {
		t.Fatalf("payload = %+v", payload)
	}
	if !strings.Contains(payload.MapsURL, "https://maps.google.com/?q=") || !strings.HasSuffix(payload.AdminURL, receipt.ID) {
		t.Fatalf("payload links = %q %q", payload.MapsURL, payload.AdminURL)
	}

	// Provider recovers; after the backoff window the retry worker delivers it.
	hook.fail.Store(false)
	e.setClock(e.clock.Add(3 * time.Minute))
	sent, err := e.svc.DispatchPending(context.Background())
	if err != nil || sent != 1 {
		t.Fatalf("DispatchPending = %d, %v", sent, err)
	}
	_ = e.db.QueryRow(`SELECT status, attempt_count FROM attendance_outbox WHERE attendance_log_id = ?`, receipt.ID).Scan(&status, &attempt)
	if status != "SENT" || attempt != 2 {
		t.Fatalf("outbox after retry: status=%s attempt=%d", status, attempt)
	}
	// A second sweep does nothing.
	if sent, _ := e.svc.DispatchPending(context.Background()); sent != 0 {
		t.Fatalf("second DispatchPending sent %d", sent)
	}
}

// ---- admin listing / CSV ----

func TestAdminAttendanceListAndCSVExport(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	adminSess, staffSess, outlet, _ := e.setup(false)
	photo := testJPEG(t, 400, 400)
	e.setClock(time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC)) // 11:32 WIB → late 32
	receipt := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	// JSON list with filters.
	rec := e.get("/api/v1/admin/attendance?date_from=2026-12-18&date_to=2026-12-18&status=LATE&has_flags=0", adminSess)
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []LogItem `json:"items"`
		Total int       `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 1 || len(list.Items) != 1 || !list.Items[0].IsLate || list.Items[0].LateMinutes != 32 {
		t.Fatalf("list = %+v", list)
	}
	rec = e.get("/api/v1/admin/attendance?status=ON_TIME", adminSess)
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 0 {
		t.Fatalf("ON_TIME filter total = %d", list.Total)
	}

	// CSV: BOM, header, the row, and no internals.
	rec = e.get("/api/v1/admin/attendance/export?date_from=2026-12-18", adminSess)
	if rec.Code != 200 {
		t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv content-type = %q", ct)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "\ufeff") {
		t.Fatal("CSV has no UTF-8 BOM")
	}
	for _, want := range []string{"Staff Name", "staff@example.com", "PB-MLG-01", "LATE", "32"} {
		if !strings.Contains(body, want) {
			t.Errorf("CSV missing %q: %s", want, body)
		}
	}
	var sha, key string
	_ = e.db.QueryRow(`SELECT photo_sha256, photo_storage_key FROM attendance_logs WHERE id = ?`, receipt.ID).Scan(&sha, &key)
	for _, forbidden := range []string{sha, key, "photo_storage_key"} {
		if forbidden != "" && strings.Contains(body, forbidden) {
			t.Errorf("CSV leaks %q", forbidden)
		}
	}

	// Dashboard today: grace has passed (11:32 with grace 0), one late.
	e.setClock(time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC))
	var dash Dashboard
	rec = e.get("/api/v1/admin/dashboard/today", adminSess)
	if rec.Code != 200 {
		t.Fatalf("dashboard: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dash)
	if len(dash.Outlets) != 1 || dash.Outlets[0].Late != 1 || dash.Outlets[0].PresentOnTime != 0 ||
		dash.Outlets[0].TotalAssigned != 1 || dash.Outlets[0].NotCheckedIn != 0 {
		t.Fatalf("dashboard = %+v", dash)
	}
	_ = ctx
}

// ---- review regressions ----

// Expiry is enforced on the read path, not left to the daily purge job.
func TestPhotoExpiryEnforcedWithoutCleanup(t *testing.T) {
	e := newTestEnv(t, nil)
	_, staffSess, outlet, _ := e.setup(false)
	t0 := e.clock
	receipt := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, testJPEG(t, 400, 400), nil))

	e.setClock(t0.Add(PhotoRetention + time.Second))
	staffSess = e.mustLogin(GoogleIdentity{Sub: "sub-staff", Email: "staff@example.com", Name: "Staf Satu", EmailVerified: true})
	expectError(t, e.get("/api/v1/attendance/"+receipt.ID+"/photo", staffSess), 410, "PHOTO_EXPIRED")
	var status string
	if err := e.db.QueryRow(`SELECT photo_status FROM attendance_logs WHERE id = ?`, receipt.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != PhotoAvailable {
		t.Fatalf("row status = %s before cleanup, want AVAILABLE", status)
	}
}

// A row written while another storage backend was configured is never purged
// (or read) against the currently configured backend.
func TestStorageBackendMismatchIsProtected(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	adminSess, staffSess, outlet, _ := e.setup(false)
	t0 := e.clock
	receipt := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, testJPEG(t, 400, 400), nil))

	var key string
	if err := e.db.QueryRow(`SELECT photo_storage_key FROM attendance_logs WHERE id = ?`, receipt.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE attendance_logs SET photo_storage = 'r2' WHERE id = ?`, receipt.ID); err != nil {
		t.Fatal(err)
	}
	// While the photo is still live, a backend mismatch means "not readable
	// here", not "expired".
	expectError(t, e.get("/api/v1/attendance/"+receipt.ID+"/photo", staffSess), 404, "PHOTO_NOT_FOUND")

	e.setClock(t0.Add(PhotoRetention + time.Minute))
	adminSess = e.mustLogin(bossIdent())
	rec := e.doJSON(http.MethodPost, "/api/v1/admin/cleanup/run", adminSess, map[string]any{"dryRun": false})
	if rec.Code != 200 {
		t.Fatalf("cleanup: %d %s", rec.Code, rec.Body.String())
	}
	var res CleanupResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Scanned != 1 || res.Deleted != 0 || res.Failed != 1 {
		t.Fatalf("cleanup with backend mismatch = %+v", res)
	}
	if _, err := e.storage.Get(ctx, key); err != nil {
		t.Fatalf("mismatched-backend file was deleted: %v", err)
	}

	// Put the row back on the configured backend; cleanup now succeeds.
	if _, err := e.db.Exec(`UPDATE attendance_logs SET photo_storage = 'local' WHERE id = ?`, receipt.ID); err != nil {
		t.Fatal(err)
	}
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/cleanup/run", adminSess, map[string]any{"dryRun": false})
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Deleted != 1 || res.Failed != 0 {
		t.Fatalf("cleanup after restoring backend = %+v", res)
	}
	if _, err := e.storage.Get(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file still present after cleanup: %v", err)
	}
}

func TestSignInIdentityAndBootstrapRules(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	bossSess := e.mustLogin(bossIdent())
	if bossSess == "" {
		t.Fatal("boss login failed")
	}

	// A pre-registered email binds to its first Google subject ...
	user, ident := e.registerStaff("emp@example.com", "Emp", "E1")
	if sess := e.mustLogin(ident); sess == "" {
		t.Fatal("first sign-in failed")
	}
	var boundSub string
	if err := e.db.QueryRow(`SELECT google_sub FROM attendance_users WHERE id = ?`, user.ID).Scan(&boundSub); err != nil {
		t.Fatal(err)
	}
	if boundSub != ident.Sub {
		t.Fatalf("google_sub = %q, want %q", boundSub, ident.Sub)
	}
	// ... and a different Google subject claiming the same email is refused.
	other := GoogleIdentity{Sub: "sub-someone-else", Email: "emp@example.com", Name: "Other", EmailVerified: true}
	if sess, loc := e.login(other); sess != "" || loc != "/?status=error" {
		t.Fatalf("mismatched subject login: sess=%v loc=%q", sess != "", loc)
	}
	if err := e.db.QueryRow(`SELECT google_sub FROM attendance_users WHERE id = ?`, user.ID).Scan(&boundSub); err != nil {
		t.Fatal(err)
	}
	if boundSub != ident.Sub {
		t.Fatalf("google_sub overwritten to %q", boundSub)
	}

	// Demoting the allowlisted bootstrap admin is not undone by signing in again.
	var bossID string
	if err := e.db.QueryRow(`SELECT id FROM attendance_users WHERE email = 'boss@example.com'`).Scan(&bossID); err != nil {
		t.Fatal(err)
	}
	staffRole := RoleStaff
	if _, err := e.svc.UpdateUser(ctx, "", bossID, UserInput{Role: &staffRole}); err != nil {
		t.Fatal(err)
	}
	// A role change drops existing sessions.
	expectError(t, e.get("/api/v1/auth/me", bossSess), 401, "UNAUTHENTICATED")

	bossSess = e.mustLogin(bossIdent())
	me := e.get("/api/v1/auth/me", bossSess)
	var boss User
	_ = json.Unmarshal(me.Body.Bytes(), &boss)
	if boss.Role != RoleStaff {
		t.Fatalf("demoted bootstrap admin role = %s, want STAFF", boss.Role)
	}

	// Disabling an allowlisted account is not undone by signing in again.
	disabled := StatusDisabled
	if _, err := e.svc.UpdateUser(ctx, "", bossID, UserInput{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	if sess, loc := e.login(bossIdent()); sess != "" || loc != "/?status=disabled" {
		t.Fatalf("disabled admin login: sess=%v loc=%q", sess != "", loc)
	}
	active := StatusActive
	if _, err := e.svc.UpdateUser(ctx, "", bossID, UserInput{Status: &active}); err != nil {
		t.Fatal(err)
	}
	bossSess = e.mustLogin(bossIdent())
	me = e.get("/api/v1/auth/me", bossSess)
	boss = User{}
	_ = json.Unmarshal(me.Body.Bytes(), &boss)
	if boss.Role != RoleStaff || boss.Status != StatusActive {
		t.Fatalf("re-enabled account = %+v, want STAFF/ACTIVE", boss)
	}
}

func TestAuthReturnPathPreservedAndBounded(t *testing.T) {
	cases := map[string]string{
		"/admin/attendance?open=abc": "/admin/attendance?open=abc",
		"":                           "",
		"//evil.example/x":           "",
		"https://evil.example/x":     "",
		`/\evil.example`:             "",
		"/ok\r\nSet-Cookie: x=1":     "",
	}
	for in, want := range cases {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}

	e := newTestEnv(t, nil)
	ident := GoogleIdentity{Sub: "sub-next", Email: "next@example.com", Name: "Next", EmailVerified: true}
	email, full := ident.Email, ident.Name
	if _, err := e.svc.CreateUser(context.Background(), "", UserInput{Email: &email, FullName: &full}); err != nil {
		t.Fatal(err)
	}
	e.oauth.ident = ident

	start := e.get("/api/v1/auth/google/start?next="+url.QueryEscape("/admin/attendance?open=abc"), "")
	if start.Code != http.StatusFound {
		t.Fatalf("start status = %d", start.Code)
	}
	loc, _ := url.Parse(start.Header().Get("Location"))
	var oauthCookie *http.Cookie
	for _, c := range start.Result().Cookies() {
		if c.Name == oauthCookieName {
			oauthCookie = c
		}
	}
	if oauthCookie == nil {
		t.Fatal("no oauth state cookie")
	}
	cbReq := httptest.NewRequest(http.MethodGet,
		"/api/v1/auth/google/callback?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=test-code", nil)
	cbReq.AddCookie(oauthCookie)
	cb := httptest.NewRecorder()
	e.h.ServeHTTP(cb, cbReq)
	if got := cb.Header().Get("Location"); got != "/admin/attendance?open=abc" {
		t.Fatalf("callback redirect = %q, want the preserved return path", got)
	}
}

func TestDeliveryErrorRedactsURLCredentials(t *testing.T) {
	err := fmt.Errorf("attendance: webhook: %w", &url.Error{
		Op:  "Post",
		URL: "https://hooks.example/secret-token-123",
		Err: errors.New("dial tcp: connection refused"),
	})
	got := sanitizeDeliveryError(err)
	if strings.Contains(got, "secret-token-123") || strings.Contains(got, "hooks.example") {
		t.Fatalf("sanitized error leaks URL: %q", got)
	}
	if !strings.Contains(got, "connection refused") {
		t.Fatalf("sanitized error lost the cause: %q", got)
	}
}

func TestCSVTextNeutralizesFormulaPrefixes(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1":      "'=1+1",
		"+62 812":   "'+62 812",
		"-1":        "'-1",
		"@SUM(A1)":  "'@SUM(A1)",
		"Staf Satu": "Staf Satu",
		"":          "",
	} {
		if got := csvText(in); got != want {
			t.Errorf("csvText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Dev sign-in is absent unless BYKAMI_ATTENDANCE_DEV_LOGIN=1 was set; when it
// is on it goes through the same account rules as Google sign-in.
func TestDevLoginIsOptInAndUsesSignInRules(t *testing.T) {
	e := newTestEnv(t, nil)
	rec := e.get("/api/v1/auth/config", "")
	if rec.Code != 200 {
		t.Fatalf("auth/config: %d", rec.Code)
	}
	var cfg map[string]bool
	_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
	if cfg["dev_login"] {
		t.Fatalf("default config = %v, want dev_login false", cfg)
	}
	rec = e.doJSON(http.MethodPost, "/api/v1/auth/dev-login", "", map[string]string{"email": "boss@example.com"})
	expectError(t, rec, 404, "NOT_FOUND")

	e2 := newTestEnv(t, func(c *Config) { c.DevLogin = true })
	rec = e2.get("/api/v1/auth/config", "")
	cfg = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
	if !cfg["dev_login"] {
		t.Fatalf("dev config = %v, want dev_login true", cfg)
	}

	// Allowlisted address bootstraps as ADMIN/ACTIVE and gets a working cookie.
	rec = e2.doJSON(http.MethodPost, "/api/v1/auth/dev-login", "", map[string]string{"email": "boss@example.com"})
	if rec.Code != 200 {
		t.Fatalf("dev-login boss: %d %s", rec.Code, rec.Body.String())
	}
	var boss User
	_ = json.Unmarshal(rec.Body.Bytes(), &boss)
	if boss.Role != RoleAdmin || boss.Status != StatusActive {
		t.Fatalf("dev-login boss = %+v", boss)
	}
	var sess string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "bykami-attendance" && c.Value != "" {
			sess = c.Value
		}
	}
	if sess == "" {
		t.Fatal("dev-login did not set a session cookie")
	}
	if me := e2.get("/api/v1/auth/me", sess); me.Code != 200 {
		t.Fatalf("auth/me after dev-login: %d %s", me.Code, me.Body.String())
	}

	// A pre-registered staff email signs in as that STAFF account.
	staff, _ := e2.registerStaff("staff9@example.com", "Dev Staff", "DEV1")
	rec = e2.doJSON(http.MethodPost, "/api/v1/auth/dev-login", "", map[string]string{"email": "staff9@example.com"})
	if rec.Code != 200 {
		t.Fatalf("dev-login staff: %d %s", rec.Code, rec.Body.String())
	}
	var su User
	_ = json.Unmarshal(rec.Body.Bytes(), &su)
	if su.ID != staff.ID || su.Role != RoleStaff {
		t.Fatalf("dev-login staff user = %+v", su)
	}

	// Unknown email still lands PENDING and cannot sign in.
	rec = e2.doJSON(http.MethodPost, "/api/v1/auth/dev-login", "", map[string]string{"email": "stranger@example.com"})
	expectError(t, rec, 403, "ACCOUNT_PENDING")
}

// The install manifest must go out with its media type; a plain text/plain
// makes browsers that check the Content-Type ignore the manifest.
func TestManifestIsServedWithItsMediaType(t *testing.T) {
	e := newTestEnv(t, nil)
	rec := e.get("/manifest.webmanifest", "")
	if rec.Code == 500 && strings.Contains(rec.Body.String(), "not built") {
		t.Skip("PWA bundle not built in this checkout")
	}
	if rec.Code != 200 {
		t.Fatalf("manifest: %d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("manifest Content-Type = %q, want application/manifest+json", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("manifest Cache-Control = %q, want no-cache", cc)
	}
	if !strings.Contains(rec.Body.String(), "\"display\"") {
		t.Errorf("manifest body does not look like the PWA manifest: %.80q", rec.Body.String())
	}
}

// The service worker and app icons are stable URLs; they must revalidate on
// every visit so an installed PWA can discover a new release and icon files
// are not pinned by HTTP cache after a deploy.
func TestPWAShellAndIconsAreNoCache(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, path := range []string{
		"/sw.js",
		"/sw-force-reload.js",
		"/favicon.ico",
		"/icon.svg",
		"/apple-touch-icon.png",
		"/pwa-192.png",
		"/pwa-512.png",
		"/maskable-512.png",
	} {
		rec := e.get(path, "")
		if rec.Code == 500 && strings.Contains(rec.Body.String(), "not built") {
			t.Skip("PWA bundle not built in this checkout")
		}
		if rec.Code != 200 {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
			continue
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s Cache-Control = %q, want no-cache", path, cc)
		}
	}
}

func wantServiceError(t *testing.T, err error, code string) {
	t.Helper()
	apiErr, ok := asAPIError(err)
	if !ok || apiErr.Code != code {
		t.Fatalf("error = %v, want API error code %s", err, code)
	}
}

// Revoking access ends sessions and assignments and disables the account,
// but the permanent attendance log survives and blocks a hard delete.
func TestRevokeUserAccessCutsSessionsKeepsHistory(t *testing.T) {
	e := newTestEnv(t, nil)
	adminSess, staffSess, outlet, staff := e.setup(false)
	decodeReceipt(t, e.checkIn(staffSess, outlet, outlet.Latitude, outlet.Longitude, 12, testJPEG(t, 240, 240), nil))

	// The admin list flags who has attendance history.
	var list struct{ Items []User }
	rec := e.get("/api/v1/admin/users", adminSess)
	if rec.Code != 200 {
		t.Fatalf("admin/users: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	seen := map[string]User{}
	for _, u := range list.Items {
		seen[u.ID] = u
	}
	if !seen[staff.ID].HasAttendance {
		t.Fatalf("staff has_attendance = false after a check-in: %+v", seen[staff.ID])
	}
	boss := seen[mustMe(t, e, adminSess).ID]
	if boss.HasAttendance {
		t.Fatalf("boss has_attendance = true without any attendance row: %+v", boss)
	}

	// Revoke: DISABLED, no outlets, old session dead, log still there.
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/users/"+staff.ID+"/revoke", adminSess, nil)
	if rec.Code != 200 {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
	}
	var revoked User
	_ = json.Unmarshal(rec.Body.Bytes(), &revoked)
	if revoked.Status != StatusDisabled || len(revoked.OutletIDs) != 0 {
		t.Fatalf("revoked user = %+v", revoked)
	}
	expectError(t, e.get("/api/v1/auth/me", staffSess), 401, "UNAUTHENTICATED")
	var logs, assigns int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM attendance_logs WHERE user_id = ?`, staff.ID).Scan(&logs); err != nil || logs == 0 {
		t.Fatalf("attendance history lost on revoke: logs=%d err=%v", logs, err)
	}
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM attendance_outlet_assignments WHERE user_id = ?`, staff.ID).Scan(&assigns)
	if assigns != 0 {
		t.Fatalf("assignments after revoke = %d", assigns)
	}

	// Disabled account cannot sign in; the redirect carries the status flag.
	ident := GoogleIdentity{Sub: "sub-staff", Email: "staff@example.com", Name: "Staf Satu", EmailVerified: true}
	if sess, loc := e.login(ident); sess != "" || loc != "/?status=disabled" {
		t.Fatalf("disabled sign-in: session=%v loc=%q", sess != "", loc)
	}
	rec = e.doJSON(http.MethodDelete, "/api/v1/admin/users/"+staff.ID, adminSess, nil)
	expectError(t, rec, 409, "USER_HAS_ATTENDANCE")

	// Re-activating restores sign-in (sessions were already revoked above).
	rec = e.doJSON(http.MethodPatch, "/api/v1/admin/users/"+staff.ID, adminSess, map[string]any{"status": StatusActive})
	if rec.Code != 200 {
		t.Fatalf("re-activate: %d %s", rec.Code, rec.Body.String())
	}
	if sess, loc := e.login(ident); sess == "" || loc != "/" {
		t.Fatalf("re-activated sign-in: session=%v loc=%q", sess != "", loc)
	}

	// Self-revoke is refused, and the service refuses to remove the sole admin.
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/users/"+boss.ID+"/revoke", adminSess, nil)
	expectError(t, rec, 409, "CANNOT_REVOKE_SELF")
	_, err := e.svc.RevokeUserAccess(context.Background(), "somebody-else", boss.ID)
	wantServiceError(t, err, "LAST_ADMIN")
}

// A user without attendance rows can be removed permanently (frees the email);
// approvals pointing at them are cleared first. Staff cannot call it.
func TestPermanentDeleteOnlyWithoutAttendance(t *testing.T) {
	e := newTestEnv(t, nil)
	adminSess := e.mustLogin(bossIdent())
	me := mustMe(t, e, adminSess)

	rec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets", adminSess, map[string]any{
		"code": "PB-DEL-01", "name": "Outlet Hapus", "latitude": testOutletLat, "longitude": testOutletLng,
	})
	if rec.Code != 201 {
		t.Fatalf("create outlet: %d %s", rec.Code, rec.Body.String())
	}
	var outlet Outlet
	_ = json.Unmarshal(rec.Body.Bytes(), &outlet)
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/users", adminSess, map[string]any{
		"email": "typo@example.com", "full_name": "Typo User", "outlet_ids": []string{outlet.ID},
	})
	if rec.Code != 201 {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	var typo User
	_ = json.Unmarshal(rec.Body.Bytes(), &typo)
	typoSess := e.mustLogin(GoogleIdentity{Sub: "sub-typo", Email: "typo@example.com", Name: "Typo User", EmailVerified: true})

	// Staff session cannot delete; admins cannot delete themselves.
	rec = e.doJSON(http.MethodDelete, "/api/v1/admin/users/"+me.ID, typoSess, nil)
	expectError(t, rec, 403, "FORBIDDEN")
	rec = e.doJSON(http.MethodDelete, "/api/v1/admin/users/"+me.ID, adminSess, nil)
	expectError(t, rec, 409, "CANNOT_DELETE_SELF")

	// Delete succeeds, kills the session, and frees the email for re-registering.
	rec = e.doJSON(http.MethodDelete, "/api/v1/admin/users/"+typo.ID, adminSess, nil)
	if rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	expectError(t, e.get("/api/v1/auth/me", typoSess), 401, "UNAUTHENTICATED")
	rec = e.get("/api/v1/admin/users", adminSess)
	var list struct{ Items []User }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	for _, u := range list.Items {
		if u.ID == typo.ID {
			t.Fatalf("deleted user still listed: %+v", u)
		}
	}
	rec = e.doJSON(http.MethodPost, "/api/v1/admin/users", adminSess, map[string]any{
		"email": "typo@example.com", "full_name": "Re Registered",
	})
	if rec.Code != 201 {
		t.Fatalf("re-register after delete: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.doJSON(http.MethodDelete, "/api/v1/admin/users/missing-id", adminSess, nil)
	expectError(t, rec, 404, "NOT_FOUND")

	// Deleting an admin who approved someone clears approved_by instead of
	// failing on the self-referencing foreign key.
	ctx := context.Background()
	email2, role := "admin2@example.com", RoleAdmin
	admin2, err := e.svc.CreateUser(ctx, "", UserInput{Email: &email2, Role: &role})
	if err != nil {
		t.Fatalf("create admin2: %v", err)
	}
	email3 := "approved-by-two@example.com"
	approved, err := e.svc.CreateUser(ctx, admin2.ID, UserInput{Email: &email3})
	if err != nil {
		t.Fatalf("create approved user: %v", err)
	}
	if approved.ApprovedBy != admin2.ID {
		t.Fatalf("approved_by = %q, want %q", approved.ApprovedBy, admin2.ID)
	}
	if err := e.svc.DeleteUser(ctx, me.ID, admin2.ID); err != nil {
		t.Fatalf("delete approving admin: %v", err)
	}
	after, err := e.svc.UserByID(ctx, approved.ID)
	if err != nil {
		t.Fatalf("reload approved user: %v", err)
	}
	if after.ApprovedBy != "" {
		t.Fatalf("approved_by after deleting approver = %q", after.ApprovedBy)
	}
}

func mustMe(t *testing.T, e *testEnv, session string) User {
	t.Helper()
	rec := e.get("/api/v1/auth/me", session)
	if rec.Code != 200 {
		t.Fatalf("auth/me: %d %s", rec.Code, rec.Body.String())
	}
	var u User
	_ = json.Unmarshal(rec.Body.Bytes(), &u)
	return u
}

// The embedded UI loads MapLibre tiles and Nominatim search, so the CSP must
// name exactly those origins and allow blob workers.
func TestCSPAllowsOutletMapAndSearch(t *testing.T) {
	e := newTestEnv(t, nil)
	rec := e.get("/api/v1/auth/config", "")
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"img-src 'self' blob: data: https://tiles.openfreemap.org",
		"connect-src 'self' https://tiles.openfreemap.org https://nominatim.openstreetmap.org",
		"worker-src 'self' blob:",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP missing %q in %q", want, csp)
		}
	}
}
