package attendance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// createOutletWithShifts makes an outlet through the admin API with the given
// shift payloads and returns the decoded outlet (including its shifts).
func createOutletWithShifts(t *testing.T, e *testEnv, adminSess, code string, shifts []map[string]any) Outlet {
	t.Helper()
	lat, lng := testOutletLat, testOutletLng
	rec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets", adminSess, map[string]any{
		"code": code, "name": "Outlet " + code, "address": "Jl. Test", "latitude": lat, "longitude": lng,
		"shifts": shifts,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create outlet with shifts: %d %s", rec.Code, rec.Body.String())
	}
	var o Outlet
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func adminRegisterStaff(t *testing.T, e *testEnv, adminSess, email, name, code string, shiftIDs []string) User {
	t.Helper()
	rec := e.doJSON(http.MethodPost, "/api/v1/admin/users", adminSess, map[string]any{
		"email": email, "full_name": name, "employee_code": code, "shift_ids": shiftIDs,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register staff: %d %s", rec.Code, rec.Body.String())
	}
	var u User
	if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func todayFor(t *testing.T, e *testEnv, sess string) StaffToday {
	t.Helper()
	rec := e.get("/api/v1/staff/today", sess)
	if rec.Code != 200 {
		t.Fatalf("staff today: %d %s", rec.Code, rec.Body.String())
	}
	var out StaffToday
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func shiftByID(t *testing.T, shifts []Shift, id string) Shift {
	t.Helper()
	for _, sh := range shifts {
		if sh.ID == id {
			return sh
		}
	}
	t.Fatalf("shift %s not in %+v", id, shifts)
	return Shift{}
}

func TestAdminShiftsCRUDAndValidation(t *testing.T) {
	e := newTestEnv(t, nil)
	admin := e.mustLogin(bossIdent())

	o := createOutletWithShifts(t, e, admin, "PB-MLG-01", []map[string]any{
		{"name": "Shift 1", "start_time": "11:00", "end_time": "16:00", "grace_minutes": 0},
		{"name": "Shift 2", "start_time": "16:00", "end_time": "21:00", "grace_minutes": 5},
	})
	if len(o.Shifts) != 2 || o.Shifts[0].Name != "Shift 1" || o.Shifts[0].StartTime != "11:00" || o.Shifts[0].EndTime != "16:00" {
		t.Fatalf("outlet shifts = %+v", o.Shifts)
	}
	if len(o.Shifts[0].Days) != 7 || o.Shifts[1].GraceMinutes != 5 {
		t.Fatalf("shift defaults/days = %+v", o.Shifts)
	}
	// Legacy single-shift columns mirror the earliest shift for rollback.
	if o.ShiftStartTime != "11:00" || o.CheckinCloseAfterMinutes != 300 {
		t.Fatalf("legacy outlet fields not mirrored: %+v", o)
	}

	// Listing outlets carries shifts too.
	list := e.get("/api/v1/admin/outlets", admin)
	if list.Code != 200 {
		t.Fatalf("list outlets: %d", list.Code)
	}
	var listBody struct {
		Items []Outlet `json:"items"`
	}
	_ = json.Unmarshal(list.Body.Bytes(), &listBody)
	if len(listBody.Items) != 1 || len(listBody.Items[0].Shifts) != 2 {
		t.Fatalf("listed shifts = %+v", listBody.Items)
	}

	// Duplicate names, bad times, bad days and midnight-crossing windows.
	dup := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Shift 1", "start_time": "18:00", "end_time": "20:00",
	})
	expectErrCode(t, dup, 409, "SHIFT_NAME_TAKEN")
	badEnd := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Terbalik", "start_time": "20:00", "end_time": "18:00",
	})
	expectErrCode(t, badEnd, 400, "SHIFT_TIME_INVALID")
	badDays := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Hari Salah", "start_time": "18:00", "end_time": "20:00", "days": []int{0, 8},
	})
	expectErrCode(t, badDays, 400, "SHIFT_DAYS_INVALID")
	midnight := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Dini Hari", "start_time": "00:30", "end_time": "04:00",
	})
	expectErrCode(t, midnight, 400, "SHIFT_WINDOW_CROSSES_MIDNIGHT")
	bare := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"start_time": "18:00", "end_time": "20:00",
	})
	expectErrCode(t, bare, 400, "SHIFT_NAME_INVALID")

	// Add a third shift, edit it, then delete it (no attendance yet).
	third := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Malam", "start_time": "21:00", "end_time": "22:30", "days": []int{5, 6},
	})
	if third.Code != http.StatusCreated {
		t.Fatalf("create third shift: %d %s", third.Code, third.Body.String())
	}
	var night Shift
	_ = json.Unmarshal(third.Body.Bytes(), &night)
	if !night.IsActive || len(night.Days) != 2 || night.Days[0] != 5 || night.Days[1] != 6 {
		t.Fatalf("third shift = %+v", night)
	}
	patched := e.doJSON(http.MethodPatch, "/api/v1/admin/shifts/"+night.ID, admin, map[string]any{
		"end_time": "23:00", "grace_minutes": 10,
	})
	if patched.Code != 200 {
		t.Fatalf("patch shift: %d %s", patched.Code, patched.Body.String())
	}
	_ = json.Unmarshal(patched.Body.Bytes(), &night)
	if night.EndTime != "23:00" || night.GraceMinutes != 10 {
		t.Fatalf("patched shift = %+v", night)
	}
	del := e.doJSON(http.MethodDelete, "/api/v1/admin/shifts/"+night.ID, admin, nil)
	if del.Code != 200 {
		t.Fatalf("delete unused shift: %d %s", del.Code, del.Body.String())
	}

	// Deactivating the last active shift is refused.
	s2 := o.Shifts[1]
	off := e.doJSON(http.MethodPatch, "/api/v1/admin/shifts/"+s2.ID, admin, map[string]any{"is_active": false})
	if off.Code != 200 {
		t.Fatalf("deactivate shift 2: %d %s", off.Code, off.Body.String())
	}
	lastOff := e.doJSON(http.MethodPatch, "/api/v1/admin/shifts/"+o.Shifts[0].ID, admin, map[string]any{"is_active": false})
	expectErrCode(t, lastOff, 409, "LAST_SHIFT")
	lastDel := e.doJSON(http.MethodDelete, "/api/v1/admin/shifts/"+o.Shifts[0].ID, admin, nil)
	expectErrCode(t, lastDel, 409, "LAST_SHIFT")
}

func TestMultiShiftAssignmentsOptionsAndCheckIn(t *testing.T) {
	e := newTestEnv(t, nil)
	admin := e.mustLogin(bossIdent())
	o := createOutletWithShifts(t, e, admin, "PB-MLG-01", []map[string]any{
		{"name": "Shift 1", "start_time": "11:00", "end_time": "16:00", "grace_minutes": 0},
		{"name": "Shift 2", "start_time": "16:00", "end_time": "21:00", "grace_minutes": 0},
	})
	s1, s2 := o.Shifts[0], o.Shifts[1]

	// Admin assigns staff on the Staf card: pick outlet -> its shifts.
	u := adminRegisterStaff(t, e, admin, "both@example.com", "Dua Shift", "STF-B", []string{s1.ID, s2.ID})
	if len(u.ShiftIDs) != 2 || len(u.OutletIDs) != 1 || u.OutletIDs[0] != o.ID {
		t.Fatalf("assignment not stored: %+v", u)
	}
	staffSess := e.mustLogin(GoogleIdentity{Sub: "sub-both", Email: "both@example.com", Name: "Dua Shift", EmailVerified: true})

	// 11:05 WIB: shift 1 and the full-day combo are open; shift 2 opens 13:00.
	e.setClock(time.Date(2026, 12, 18, 4, 5, 0, 0, time.UTC))
	today := todayFor(t, e, staffSess)
	if len(today.Outlets) != 1 || len(today.Outlets[0].Shifts) != 3 {
		t.Fatalf("today options = %+v", today.Outlets)
	}
	opts := today.Outlets[0].Shifts
	if opts[0].Name != "Shift 1" || !opts[0].InWindow || !opts[0].IsLate || opts[0].LateMinutes != 5 {
		t.Fatalf("shift 1 option = %+v", opts[0])
	}
	if opts[1].Name != "Shift 2" || opts[1].InWindow || opts[1].StartTime != "16:00" || opts[1].EndTime != "21:00" {
		t.Fatalf("shift 2 option = %+v", opts[1])
	}
	combo := opts[2]
	if !combo.IsCombo || combo.Name != "Shift 1 + Shift 2" || combo.StartTime != "11:00" || combo.EndTime != "21:00" ||
		!combo.InWindow || !combo.IsLate || combo.LateMinutes != 5 || len(combo.ShiftIDs) != 2 {
		t.Fatalf("combo option = %+v", combo)
	}

	photo := testJPEG(t, 240, 240)
	// Two assigned shifts running today: check-in must name a selection.
	rec := e.checkIn(staffSess, o, testOutletLat, testOutletLng, 10, photo, nil)
	expectErrCode(t, rec, 422, "SHIFT_REQUIRED")
	// An unassigned/unknown shift id is rejected.
	rec = e.checkIn(staffSess, o, testOutletLat, testOutletLng, 10, photo, map[string]string{"shift_ids": "nope"})
	expectErrCode(t, rec, 422, "SHIFT_NOT_AVAILABLE")
	// Shift 2 is assigned but its window opens at 13:00.
	rec = e.checkIn(staffSess, o, testOutletLat, testOutletLng, 10, photo, map[string]string{"shift_ids": s2.ID})
	expectErrCode(t, rec, 422, "SHIFT_WINDOW_CLOSED")

	// Checking in to shift 1 records its label and lateness.
	rec = e.checkIn(staffSess, o, testOutletLat, testOutletLng, 10, photo, map[string]string{"shift_ids": s1.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("shift 1 check-in: %d %s", rec.Code, rec.Body.String())
	}
	var receipt Receipt
	_ = json.Unmarshal(rec.Body.Bytes(), &receipt)
	if receipt.ShiftLabel != "Shift 1" || !receipt.IsLate || receipt.LateMinutes != 5 {
		t.Fatalf("receipt = %+v", receipt)
	}
	today = todayFor(t, e, staffSess)
	if today.Outlets[0].CheckIn == nil || today.Outlets[0].CheckIn.ShiftLabel != "Shift 1" {
		t.Fatalf("today check-in = %+v", today.Outlets[0].CheckIn)
	}

	// One pair per day: a second check-in (even the combo) is refused.
	rec = e.checkIn(staffSess, o, testOutletLat, testOutletLng, 10, photo, map[string]string{"shift_ids": s1.ID + "," + s2.ID})
	expectErrCode(t, rec, 409, "ALREADY_CHECKED_IN")

	// Check-out inherits the check-in's shift snapshot.
	out := e.postMultipart("/api/v1/attendance/check-out", staffSess, gpsFields(o, testOutletLat, testOutletLng, 10), photo, testMobileUA)
	if out.Code != http.StatusCreated {
		t.Fatalf("check-out: %d %s", out.Code, out.Body.String())
	}
	var outReceipt Receipt
	_ = json.Unmarshal(out.Body.Bytes(), &outReceipt)
	if outReceipt.ShiftLabel != "Shift 1" {
		t.Fatalf("check-out receipt = %+v", outReceipt)
	}

	// Shift with attendance cannot be deleted; it can still be deactivated.
	del := e.doJSON(http.MethodDelete, "/api/v1/admin/shifts/"+s1.ID, admin, nil)
	expectErrCode(t, del, 409, "SHIFT_HAS_ATTENDANCE")

	// Admin list + CSV carry the shift label.
	csvRec := e.get("/api/v1/admin/attendance/export", admin)
	if csvRec.Code != 200 || !strings.Contains(csvRec.Body.String(), "Shift") || !strings.Contains(csvRec.Body.String(), "Shift 1") {
		t.Fatalf("csv export missing shift: %d %s", csvRec.Code, csvRec.Body.String())
	}
}

func TestFullDayComboCheckIn(t *testing.T) {
	e := newTestEnv(t, nil)
	admin := e.mustLogin(bossIdent())
	o := createOutletWithShifts(t, e, admin, "PB-MLG-02", []map[string]any{
		{"name": "Shift 1", "start_time": "11:00", "end_time": "16:00", "grace_minutes": 0},
		{"name": "Shift 2", "start_time": "16:00", "end_time": "21:00", "grace_minutes": 0},
	})
	s1, s2 := o.Shifts[0], o.Shifts[1]
	adminRegisterStaff(t, e, admin, "full@example.com", "Penuh Sehari", "STF-F", []string{s1.ID, s2.ID})
	sess := e.mustLogin(GoogleIdentity{Sub: "sub-full", Email: "full@example.com", Name: "Penuh Sehari", EmailVerified: true})

	e.setClock(time.Date(2026, 12, 18, 4, 5, 0, 0, time.UTC)) // 11:05 WIB
	rec := e.checkIn(sess, o, testOutletLat, testOutletLng, 10, testJPEG(t, 240, 240), map[string]string{
		"shift_ids": s1.ID + "," + s2.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("combo check-in: %d %s", rec.Code, rec.Body.String())
	}
	var receipt Receipt
	_ = json.Unmarshal(rec.Body.Bytes(), &receipt)
	if receipt.ShiftLabel != "Shift 1 + Shift 2" || !receipt.IsLate || receipt.LateMinutes != 5 {
		t.Fatalf("receipt = %+v", receipt)
	}
	var (
		shiftStart, shiftEnd, label, coverage string
		late                                  int
	)
	err := e.db.QueryRow(`SELECT scheduled_shift_start, scheduled_shift_end, shift_label, coverage_shift_ids, is_late
		FROM attendance_logs WHERE id = ? AND check_type = 'CHECK_IN'`, receipt.ID).Scan(&shiftStart, &shiftEnd, &label, &coverage, &late)
	if err != nil {
		t.Fatal(err)
	}
	if shiftStart != "11:00" || shiftEnd != "21:00" || label != "Shift 1 + Shift 2" || late != 1 || coverage != coverageCSV([]string{s1.ID, s2.ID}) {
		t.Fatalf("snapshot = %q %q %q %q late=%d", shiftStart, shiftEnd, label, coverage, late)
	}
	// A partial multi-shift selection is not a valid "Semua shift" combo.
	// (Already checked in today, so use a fresh staff member for selection validation.)
	adminRegisterStaff(t, e, admin, "partial@example.com", "Pilih Sebagian", "STF-P", []string{s1.ID, s2.ID})
	pSess := e.mustLogin(GoogleIdentity{Sub: "sub-partial", Email: "partial@example.com", Name: "Pilih Sebagian", EmailVerified: true})
	today := todayFor(t, e, pSess)
	if len(today.Outlets[0].Shifts) != 3 {
		t.Fatalf("partial staff options = %+v", today.Outlets[0].Shifts)
	}
	// Three assigned shifts running today: a 2-of-3 selection is rejected.
	s3rec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Shift 3", "start_time": "21:00", "end_time": "22:30",
	})
	if s3rec.Code != 201 {
		t.Fatalf("add third shift: %d %s", s3rec.Code, s3rec.Body.String())
	}
	var s3 Shift
	_ = json.Unmarshal(s3rec.Body.Bytes(), &s3)
	upd := e.doJSON(http.MethodPatch, "/api/v1/admin/users/"+today.User.ID, admin, map[string]any{
		"shift_ids": []string{s1.ID, s2.ID, s3.ID},
	})
	if upd.Code != 200 {
		t.Fatalf("assign 3 shifts: %d %s", upd.Code, upd.Body.String())
	}
	rec = e.checkIn(pSess, o, testOutletLat, testOutletLng, 10, testJPEG(t, 240, 240), map[string]string{
		"shift_ids": s1.ID + "," + s2.ID,
	})
	expectErrCode(t, rec, 422, "SHIFT_SELECTION_INVALID")
}

func TestShiftWeekdaysAndDashboardDeadlines(t *testing.T) {
	e := newTestEnv(t, nil)
	admin := e.mustLogin(bossIdent())
	o := createOutletWithShifts(t, e, admin, "PB-MLG-03", []map[string]any{
		{"name": "Shift 1", "start_time": "11:00", "end_time": "16:00", "grace_minutes": 0},
		{"name": "Shift 2", "start_time": "16:00", "end_time": "21:00", "grace_minutes": 0},
	})
	s1, s2 := o.Shifts[0], o.Shifts[1]
	a := adminRegisterStaff(t, e, admin, "pagi@example.com", "Staf Pagi", "STF-A", []string{s1.ID})
	b := adminRegisterStaff(t, e, admin, "sore@example.com", "Staf Sore", "STF-B", []string{s2.ID})
	aSess := e.mustLogin(GoogleIdentity{Sub: "sub-a", Email: "pagi@example.com", Name: "Staf Pagi", EmailVerified: true})
	bSess := e.mustLogin(GoogleIdentity{Sub: "sub-b", Email: "sore@example.com", Name: "Staf Sore", EmailVerified: true})

	// Friday 11:30 WIB: only staff A's shift is past its grace deadline.
	e.setClock(time.Date(2026, 12, 18, 4, 30, 0, 0, time.UTC))
	dash, err := e.svc.DashboardToday(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(dash.Outlets) != 1 {
		t.Fatalf("dashboard outlets = %+v", dash.Outlets)
	}
	card := dash.Outlets[0]
	if card.TotalAssigned != 2 || card.NotCheckedIn != 2 || !card.PastGrace || len(card.Missing) != 1 || card.Missing[0].UserID != a.ID {
		t.Fatalf("11:30 card = %+v", card)
	}

	// Staff B (shift 2 only) has one option and cannot check in before 13:00.
	todayB := todayFor(t, e, bSess)
	if len(todayB.Outlets[0].Shifts) != 1 || todayB.Outlets[0].Shifts[0].Name != "Shift 2" || todayB.Outlets[0].Shifts[0].InWindow {
		t.Fatalf("staff B options at 11:30 = %+v", todayB.Outlets[0].Shifts)
	}
	rec := e.checkIn(bSess, o, testOutletLat, testOutletLng, 10, testJPEG(t, 240, 240), nil)
	expectErrCode(t, rec, 422, "SHIFT_WINDOW_CLOSED")

	// Staff A checks in; missing clears and B is still not missing.
	e.setClock(time.Date(2026, 12, 18, 4, 35, 0, 0, time.UTC))
	rec = e.checkIn(aSess, o, testOutletLat, testOutletLng, 10, testJPEG(t, 240, 240), map[string]string{"shift_ids": s1.ID})
	if rec.Code != 201 {
		t.Fatalf("staff A check-in: %d %s", rec.Code, rec.Body.String())
	}
	dash, err = e.svc.DashboardToday(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	card = dash.Outlets[0]
	if card.Late != 1 || card.PresentOnTime != 0 || card.Missing == nil || len(card.Missing) != 0 || card.PastGrace || card.NotCheckedIn != 1 {
		t.Fatalf("after A check-in card = %+v", card)
	}

	// At 16:35 WIB staff B's own deadline has passed; A is already present.
	e.setClock(time.Date(2026, 12, 18, 9, 35, 0, 0, time.UTC))
	dash, err = e.svc.DashboardToday(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	card = dash.Outlets[0]
	if len(card.Missing) != 1 || card.Missing[0].UserID != b.ID || !card.PastGrace {
		t.Fatalf("16:35 card = %+v", card)
	}
	todayB = todayFor(t, e, bSess)
	if len(todayB.Outlets[0].Shifts) != 1 || !todayB.Outlets[0].Shifts[0].InWindow || !todayB.Outlets[0].Shifts[0].IsLate || todayB.Outlets[0].Shifts[0].LateMinutes != 35 {
		t.Fatalf("staff B options at 16:35 = %+v", todayB.Outlets[0].Shifts)
	}
	rec = e.checkIn(bSess, o, testOutletLat, testOutletLng, 10, testJPEG(t, 240, 240), map[string]string{"shift_ids": s2.ID})
	if rec.Code != 201 {
		t.Fatalf("staff B check-in: %d %s", rec.Code, rec.Body.String())
	}

	// A Monday-only shift is hidden on Friday and offered on Monday.
	sMonRec := e.doJSON(http.MethodPost, "/api/v1/admin/outlets/"+o.ID+"/shifts", admin, map[string]any{
		"name": "Senin Pagi", "start_time": "10:00", "end_time": "11:00", "days": []int{1},
	})
	if sMonRec.Code != 201 {
		t.Fatalf("create Monday shift: %d %s", sMonRec.Code, sMonRec.Body.String())
	}
	var sMon Shift
	_ = json.Unmarshal(sMonRec.Body.Bytes(), &sMon)
	assign := e.doJSON(http.MethodPatch, "/api/v1/admin/users/"+b.ID, admin, map[string]any{
		"shift_ids": []string{s2.ID, sMon.ID},
	})
	if assign.Code != 200 {
		t.Fatalf("assign Monday shift: %d %s", assign.Code, assign.Body.String())
	}
	var fullB User
	_ = json.Unmarshal(assign.Body.Bytes(), &fullB)
	if len(fullB.ShiftIDs) != 2 || len(fullB.OutletIDs) != 1 {
		t.Fatalf("assigned shifts/outlets = %+v", fullB)
	}
	todayB = todayFor(t, e, bSess)
	if len(todayB.Outlets[0].Shifts) != 1 || todayB.Outlets[0].Shifts[0].Name != "Shift 2" {
		t.Fatalf("Friday options after Monday shift = %+v", todayB.Outlets[0].Shifts)
	}
	// Monday 2026-12-21 10:05 WIB: Senin Pagi (10:00–11:00) and the combo run.
	// Sessions live 8–12 h, so sign in again at the new time.
	e.setClock(time.Date(2026, 12, 21, 3, 5, 0, 0, time.UTC))
	admin = e.mustLogin(bossIdent())
	bSess = e.mustLogin(GoogleIdentity{Sub: "sub-b", Email: "sore@example.com", Name: "Staf Sore", EmailVerified: true})
	todayB = todayFor(t, e, bSess)
	if len(todayB.Outlets[0].Shifts) != 3 {
		t.Fatalf("Monday options = %+v", todayB.Outlets[0].Shifts)
	}
	if got := todayB.Outlets[0].Shifts[0]; got.Name != "Senin Pagi" || !got.InWindow || got.IsCombo || got.LateMinutes != 5 {
		t.Fatalf("Monday first option = %+v", got)
	}
	combo := todayB.Outlets[0].Shifts[2]
	if !combo.IsCombo || combo.Name != "Senin Pagi + Shift 2" || combo.StartTime != "10:00" || combo.EndTime != "21:00" {
		t.Fatalf("Monday combo = %+v", combo)
	}
}

func expectErrCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, status, rec.Body.String())
	}
	got, msg, _ := errorCode(t, rec)
	if got != code {
		t.Fatalf("code = %q, want %q (%s)", got, code, msg)
	}
}
