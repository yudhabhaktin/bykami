package attendance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// shiftHHMM is the strict HH:MM shape stored for a shift's start and end.
var shiftHHMM = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

const (
	allDaysMask = 1<<7 - 1
	maxShiftSec = 24 * 3600
)

// Shift is one recurring shift of an outlet. Days are ISO weekdays (1=Monday
// … 7=Sunday); the same crew works the shift whenever it runs.
type Shift struct {
	ID           string `json:"id"`
	OutletID     string `json:"outlet_id"`
	Name         string `json:"name"`
	StartTime    string `json:"start_time"`
	EndTime      string `json:"end_time"`
	GraceMinutes int    `json:"grace_minutes"`
	Days         []int  `json:"days"`
	IsActive     bool   `json:"is_active"`
}

// ShiftInput is the admin's create/update payload for a shift.
type ShiftInput struct {
	Name         *string `json:"name"`
	StartTime    *string `json:"start_time"`
	EndTime      *string `json:"end_time"`
	GraceMinutes *int    `json:"grace_minutes"`
	Days         *[]int  `json:"days"`
	IsActive     *bool   `json:"is_active"`
}

const shiftColumns = `id, outlet_id, name, start_time, end_time, grace_minutes, days_mask, is_active`

func scanShift(r scanner) (Shift, error) {
	var (
		sh           Shift
		mask, active int
	)
	if err := r.Scan(&sh.ID, &sh.OutletID, &sh.Name, &sh.StartTime, &sh.EndTime, &sh.GraceMinutes, &mask, &active); err != nil {
		return Shift{}, err
	}
	sh.Days = daysFromMask(mask)
	sh.IsActive = active != 0
	return sh, nil
}

func daysFromMask(mask int) []int {
	days := []int{}
	for d := 1; d <= 7; d++ {
		if mask&(1<<(d-1)) != 0 {
			days = append(days, d)
		}
	}
	return days
}

func maskFromDays(days []int) (int, error) {
	m := 0
	for _, d := range days {
		if d < 1 || d > 7 {
			return 0, apiErr(400, "SHIFT_DAYS_INVALID", "Days must be ISO weekdays: 1 (Monday) to 7 (Sunday).")
		}
		m |= 1 << (d - 1)
	}
	if m == 0 {
		return 0, apiErr(400, "SHIFT_DAYS_INVALID", "Pick at least one weekday for the shift.")
	}
	return m, nil
}

// isoWeekday maps Go's Sunday=0 to ISO Monday=1 … Sunday=7.
func isoWeekday(t time.Time) int {
	d := int(t.Weekday())
	if d == 0 {
		return 7
	}
	return d
}

func hhmmMinutes(v string) (int, error) {
	v = strings.TrimSpace(v)
	if !shiftHHMM.MatchString(v) {
		return 0, fmt.Errorf("want HH:MM, got %q", v)
	}
	h, m, _, err := ParseShiftStart(v)
	if err != nil {
		return 0, err
	}
	return h*60 + m, nil
}

func formatHHMM(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

func applyShiftInput(sh Shift, in ShiftInput) Shift {
	if in.Name != nil {
		sh.Name = strings.TrimSpace(*in.Name)
	}
	if in.StartTime != nil {
		sh.StartTime = strings.TrimSpace(*in.StartTime)
	}
	if in.EndTime != nil {
		sh.EndTime = strings.TrimSpace(*in.EndTime)
	}
	if in.GraceMinutes != nil {
		sh.GraceMinutes = *in.GraceMinutes
	}
	if in.Days != nil {
		sh.Days = append([]int(nil), (*in.Days)...)
	}
	if in.IsActive != nil {
		sh.IsActive = *in.IsActive
	}
	return sh
}

// validateShift checks the schedule rules: HH:MM times, end after start on
// the same local day, grace 0–60 and an opening window that does not cross
// local midnight (overnight shifts are out of scope).
func validateShift(sh Shift, openBeforeMinutes int) error {
	if sh.Name == "" || len([]rune(sh.Name)) > 40 {
		return apiErr(400, "SHIFT_NAME_INVALID", "Shift name is required (up to 40 characters).")
	}
	startMin, err := hhmmMinutes(sh.StartTime)
	if err != nil {
		return apiErr(400, "SHIFT_TIME_INVALID", "Shift start must be HH:MM (24-hour).")
	}
	endMin, err := hhmmMinutes(sh.EndTime)
	if err != nil {
		return apiErr(400, "SHIFT_TIME_INVALID", "Shift end must be HH:MM (24-hour).")
	}
	if endMin <= startMin {
		return apiErr(400, "SHIFT_TIME_INVALID", "Shift end must be after its start on the same day (overnight shifts are out of scope).")
	}
	if sh.GraceMinutes < 0 || sh.GraceMinutes > 60 {
		return apiErr(400, "GRACE_MINUTES_INVALID", "Grace minutes must be between 0 and 60.")
	}
	if _, err := maskFromDays(sh.Days); err != nil {
		return err
	}
	if startMin*60-openBeforeMinutes*60 < 0 {
		return apiErr(400, "SHIFT_WINDOW_CROSSES_MIDNIGHT", "With the outlet's 'Buka sebelum' setting this shift's check-in window would cross midnight; overnight shifts are out of scope.")
	}
	return nil
}

// ListShifts returns an outlet's shifts ordered by start time.
func (s *Service) ListShifts(ctx context.Context, outletID string) ([]Shift, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+shiftColumns+` FROM attendance_shifts WHERE outlet_id = ? ORDER BY start_time, name, id`, outletID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shift{}
	for rows.Next() {
		sh, err := scanShift(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Service) shiftByID(ctx context.Context, id string) (Shift, error) {
	sh, err := scanShift(s.db.QueryRowContext(ctx, `SELECT `+shiftColumns+` FROM attendance_shifts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Shift{}, apiErr(404, "SHIFT_NOT_FOUND", "Shift not found.")
	}
	return sh, err
}

// attachShifts fills o.Shifts for admin responses.
func (s *Service) attachShifts(ctx context.Context, o *Outlet) error {
	shifts, err := s.ListShifts(ctx, o.ID)
	if err != nil {
		return err
	}
	o.Shifts = shifts
	return nil
}

func (s *Service) outletWithShifts(ctx context.Context, id string) (Outlet, error) {
	o, err := s.OutletByID(ctx, id)
	if err != nil {
		return Outlet{}, err
	}
	if err := s.attachShifts(ctx, &o); err != nil {
		return Outlet{}, err
	}
	return o, nil
}

// CreateShift adds a shift to an outlet. A new shift starts active unless
// told otherwise and runs every weekday unless days are given.
func (s *Service) CreateShift(ctx context.Context, actorID, outletID string, in ShiftInput) (Shift, error) {
	o, err := s.OutletByID(ctx, outletID)
	if err != nil {
		return Shift{}, err
	}
	sh := Shift{ID: newID(), OutletID: o.ID, Name: "", StartTime: "", EndTime: "", GraceMinutes: 0, Days: daysFromMask(allDaysMask), IsActive: true}
	sh = applyShiftInput(sh, in)
	if err := validateShift(sh, o.CheckinOpenBeforeMinutes); err != nil {
		return Shift{}, err
	}
	mask, _ := maskFromDays(sh.Days)
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Shift{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO attendance_shifts (id, outlet_id, name, start_time, end_time, grace_minutes, days_mask, is_active, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sh.ID, sh.OutletID, sh.Name, sh.StartTime, sh.EndTime, sh.GraceMinutes, mask, boolInt(sh.IsActive), now, now); err != nil {
		if store.IsConstraint(err) {
			return Shift{}, apiErr(409, "SHIFT_NAME_TAKEN", "This outlet already has a shift with that name.")
		}
		return Shift{}, fmt.Errorf("attendance: insert shift: %w", err)
	}
	if err := syncOutletLegacyShift(ctx, tx, o.ID); err != nil {
		return Shift{}, err
	}
	if err := auditTx(ctx, tx, actorID, "shift.create", "shift", sh.ID, map[string]any{
		"outlet_id": o.ID, "name": sh.Name, "start_time": sh.StartTime, "end_time": sh.EndTime, "grace_minutes": sh.GraceMinutes, "days": sh.Days, "is_active": sh.IsActive,
	}); err != nil {
		return Shift{}, err
	}
	if err := tx.Commit(); err != nil {
		return Shift{}, err
	}
	return s.shiftByID(ctx, sh.ID)
}

// UpdateShift edits a shift. Deactivating the last active shift of an outlet
// is refused so an active outlet never ends up with no schedule at all.
func (s *Service) UpdateShift(ctx context.Context, actorID, shiftID string, in ShiftInput) (Shift, error) {
	cur, err := s.shiftByID(ctx, shiftID)
	if err != nil {
		return Shift{}, err
	}
	o, err := s.OutletByID(ctx, cur.OutletID)
	if err != nil {
		return Shift{}, err
	}
	next := applyShiftInput(cur, in)
	if err := validateShift(next, o.CheckinOpenBeforeMinutes); err != nil {
		return Shift{}, err
	}
	mask, _ := maskFromDays(next.Days)
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Shift{}, err
	}
	defer tx.Rollback()
	if cur.IsActive && !next.IsActive {
		var others int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM attendance_shifts WHERE outlet_id = ? AND is_active = 1 AND id <> ?`, cur.OutletID, cur.ID).Scan(&others); err != nil {
			return Shift{}, err
		}
		if others == 0 {
			return Shift{}, apiErr(409, "LAST_SHIFT", "At least one active shift must remain; add another shift first.")
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE attendance_shifts
		   SET name = ?, start_time = ?, end_time = ?, grace_minutes = ?, days_mask = ?, is_active = ?, updated_at = ?
		 WHERE id = ?`,
		next.Name, next.StartTime, next.EndTime, next.GraceMinutes, mask, boolInt(next.IsActive), now, next.ID); err != nil {
		if store.IsConstraint(err) {
			return Shift{}, apiErr(409, "SHIFT_NAME_TAKEN", "This outlet already has a shift with that name.")
		}
		return Shift{}, fmt.Errorf("attendance: update shift: %w", err)
	}
	if err := syncOutletLegacyShift(ctx, tx, cur.OutletID); err != nil {
		return Shift{}, err
	}
	if err := auditTx(ctx, tx, actorID, "shift.update", "shift", cur.ID, map[string]any{
		"outlet_id": cur.OutletID, "name": next.Name, "start_time": next.StartTime, "end_time": next.EndTime,
		"grace_minutes": next.GraceMinutes, "days": next.Days, "is_active": next.IsActive,
	}); err != nil {
		return Shift{}, err
	}
	if err := tx.Commit(); err != nil {
		return Shift{}, err
	}
	return s.shiftByID(ctx, cur.ID)
}

// shiftHasLogs reports whether any attendance log covers this shift.
func shiftHasLogs(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, shiftID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM attendance_logs WHERE (',' || coverage_shift_ids || ',') LIKE '%,' || ? || ',%' LIMIT 1`, shiftID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// DeleteShift removes a shift that never covered attendance. A shift with
// history stays for the audit trail: deactivate it instead. Its staff
// assignments are removed with it (cascade).
func (s *Service) DeleteShift(ctx context.Context, actorID, shiftID string) error {
	sh, err := s.shiftByID(ctx, shiftID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	used, err := shiftHasLogs(ctx, tx, sh.ID)
	if err != nil {
		return err
	}
	if used {
		return apiErr(409, "SHIFT_HAS_ATTENDANCE", "This shift has attendance records; deactivate it instead of deleting.")
	}
	if sh.IsActive {
		var others int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM attendance_shifts WHERE outlet_id = ? AND is_active = 1 AND id <> ?`, sh.OutletID, sh.ID).Scan(&others); err != nil {
			return err
		}
		if others == 0 {
			return apiErr(409, "LAST_SHIFT", "At least one active shift must remain; add another shift first.")
		}
	}
	var assigned int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM attendance_shift_staff WHERE shift_id = ?`, sh.ID).Scan(&assigned)
	if _, err := tx.ExecContext(ctx, `DELETE FROM attendance_shifts WHERE id = ?`, sh.ID); err != nil {
		return err
	}
	if err := syncOutletLegacyShift(ctx, tx, sh.OutletID); err != nil {
		return err
	}
	// The legacy outlet table mirrors the union of a user's shift assignments.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM attendance_outlet_assignments
		 WHERE NOT EXISTS (
		   SELECT 1 FROM attendance_shift_staff ss JOIN attendance_shifts s ON s.id = ss.shift_id
		    WHERE ss.user_id = attendance_outlet_assignments.user_id AND s.outlet_id = attendance_outlet_assignments.outlet_id
		 )`); err != nil {
		return err
	}
	if err := auditTx(ctx, tx, actorID, "shift.delete", "shift", sh.ID, map[string]any{
		"outlet_id": sh.OutletID, "name": sh.Name, "start_time": sh.StartTime, "end_time": sh.EndTime, "staff_unassigned": assigned,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// syncOutletLegacyShift mirrors the outlet's earliest shift into the legacy
// single-shift columns the previous binary reads (rollback compatibility).
func syncOutletLegacyShift(ctx context.Context, tx *sql.Tx, outletID string) error {
	var startTime, endTime string
	var grace int
	err := tx.QueryRowContext(ctx, `
		SELECT start_time, end_time, grace_minutes FROM attendance_shifts
		 WHERE outlet_id = ? ORDER BY is_active DESC, start_time, name, id LIMIT 1`, outletID).Scan(&startTime, &endTime, &grace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	startMin, err1 := hhmmMinutes(startTime)
	endMin, err2 := hhmmMinutes(endTime)
	if err1 != nil || err2 != nil {
		return nil
	}
	closeAfter := endMin - startMin
	if closeAfter < 0 {
		closeAfter = 0
	}
	if closeAfter > 720 {
		closeAfter = 720
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE attendance_outlets
		   SET shift_start_time = ?, grace_minutes = ?, checkin_close_after_minutes = ?, updated_at = ?
		 WHERE id = ?`, startTime, grace, closeAfter, time.Now().UTC().Unix(), outletID)
	return err
}

// ---- staff ↔ shift assignments ----

func (s *Service) validShiftIDs(ctx context.Context, ids *[]string) ([]string, error) {
	if ids == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(*ids))
	for _, id := range *ids {
		if id == "" || seen[id] {
			continue
		}
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM attendance_shifts WHERE id = ?`, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apiErrDetails(400, "SHIFT_NOT_FOUND", "One of the selected shifts does not exist.", map[string]any{"shift_id": id})
		}
		if err != nil {
			return nil, err
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// expandOutletShifts turns legacy outlet-level assignment input into "all
// shifts of those outlets" so the old API shape keeps working.
func (s *Service) expandOutletShifts(ctx context.Context, outletIDs []string) ([]string, error) {
	out := []string{}
	for _, oid := range outletIDs {
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM attendance_shifts WHERE outlet_id = ? ORDER BY start_time, name, id`, oid)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func replaceShiftAssignments(ctx context.Context, tx *sql.Tx, userID string, shiftIDs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM attendance_shift_staff WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, sid := range shiftIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO attendance_shift_staff (shift_id, user_id) VALUES (?, ?)`, sid, userID); err != nil {
			return err
		}
	}
	return nil
}

// syncLegacyOutletAssignments keeps attendance_outlet_assignments equal to the
// distinct outlets of the user's shift assignments (rollback compatibility).
func syncLegacyOutletAssignments(ctx context.Context, tx *sql.Tx, userID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM attendance_outlet_assignments WHERE user_id = ?`, userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO attendance_outlet_assignments (user_id, outlet_id)
		SELECT DISTINCT ss.user_id, s.outlet_id
		  FROM attendance_shift_staff ss JOIN attendance_shifts s ON s.id = ss.shift_id
		 WHERE ss.user_id = ?`, userID)
	return err
}

// ---- shift window evaluation ----

// EvaluateCoverageWindow evaluates a shift (or a "Semua shift" combo) against
// the outlet's local clock. The check-in window opens `Buka sebelum` before
// the start and closes at the coverage end; lateness is measured from the
// start with that shift's grace.
func EvaluateCoverageWindow(serverUTC time.Time, loc *time.Location, startTime, endTime string, graceMinutes, openBeforeMinutes int) (ShiftWindow, error) {
	startMin, err := hhmmMinutes(startTime)
	if err != nil {
		return ShiftWindow{}, fmt.Errorf("shift start: %w", err)
	}
	endMin, err := hhmmMinutes(endTime)
	if err != nil {
		return ShiftWindow{}, fmt.Errorf("shift end: %w", err)
	}
	local := serverUTC.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), startMin/60, startMin%60, 0, 0, loc)
	end := time.Date(local.Year(), local.Month(), local.Day(), endMin/60, endMin%60, 0, 0, loc)
	out := ShiftWindow{
		ShiftStart:       start,
		WindowOpen:       start.Add(-time.Duration(openBeforeMinutes) * time.Minute),
		WindowClose:      end,
		GraceDeadline:    start.Add(time.Duration(graceMinutes) * time.Minute),
		LocalTimeDisplay: local.Format("2006-01-02 15:04:05 MST"),
	}
	out.InWindow = !local.Before(out.WindowOpen) && !local.After(out.WindowClose)
	out.IsLate = local.After(out.GraceDeadline)
	if out.IsLate {
		late := int((local.Sub(start) + time.Minute - 1) / time.Minute)
		if late < 1 {
			late = 1
		}
		out.LateMinutes = late
	}
	out.AttendanceDate = local.Format("2006-01-02")
	return out, nil
}

// assignedShiftsForDay returns the active shifts the user is assigned to at
// the outlet that run on the given ISO weekday, ordered by start time.
func (s *Service) assignedShiftsForDay(ctx context.Context, userID, outletID string, isoDay int) ([]Shift, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.outlet_id, s.name, s.start_time, s.end_time, s.grace_minutes, s.days_mask, s.is_active
		  FROM attendance_shift_staff ss
		  JOIN attendance_shifts s ON s.id = ss.shift_id
		 WHERE ss.user_id = ? AND s.outlet_id = ? AND s.is_active = 1
		 ORDER BY s.start_time, s.name, s.id`, userID, outletID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shift{}
	for rows.Next() {
		sh, err := scanShift(rows)
		if err != nil {
			return nil, err
		}
		if maskForDay(sh.Days, isoDay) {
			out = append(out, sh)
		}
	}
	return out, rows.Err()
}

func maskForDay(days []int, isoDay int) bool {
	for _, d := range days {
		if d == isoDay {
			return true
		}
	}
	return false
}

// coveragePlan is the evaluated shift selection a check-in covers.
type coveragePlan struct {
	ShiftIDs       []string // canonical (lexically sorted) for storage
	Label          string   // e.g. "Shift 1" or "Shift 1 + Shift 2"
	StartTime      string
	EndTime        string
	Grace          int
	IsCombo        bool
	Window         ShiftWindow
	AttendanceDate string
}

// planCoverage validates the requested shift selection against the shifts
// that actually run for this staff member today and evaluates its window.
func planCoverage(localNow time.Time, loc *time.Location, o Outlet, shifts []Shift, requested []string) (coveragePlan, error) {
	byID := map[string]Shift{}
	for _, sh := range shifts {
		byID[sh.ID] = sh
	}
	uniq := make([]string, 0, len(requested))
	seen := map[string]bool{}
	for _, id := range requested {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return coveragePlan{}, apiErr(422, "SHIFT_REQUIRED", "Pilih shift Anda atau Semua shift.")
	}
	for _, id := range uniq {
		if _, ok := byID[id]; !ok {
			return coveragePlan{}, apiErrDetails(422, "SHIFT_NOT_AVAILABLE", "Shift yang dipilih tidak tersedia untuk Anda hari ini.", map[string]any{"shift_id": id})
		}
	}
	var chosen []Shift
	isCombo := len(uniq) > 1
	if isCombo {
		if len(uniq) != len(shifts) {
			return coveragePlan{}, apiErr(422, "SHIFT_SELECTION_INVALID", "Pilih satu shift, atau Semua shift untuk seluruh shift yang ditugaskan hari ini.")
		}
		chosen = append(chosen, shifts...)
	} else {
		chosen = []Shift{byID[uniq[0]]}
	}
	sort.Slice(chosen, func(i, j int) bool {
		if chosen[i].StartTime != chosen[j].StartTime {
			return chosen[i].StartTime < chosen[j].StartTime
		}
		if chosen[i].Name != chosen[j].Name {
			return chosen[i].Name < chosen[j].Name
		}
		return chosen[i].ID < chosen[j].ID
	})
	first := chosen[0]
	endMin, err := hhmmMinutes(first.EndTime)
	if err != nil {
		return coveragePlan{}, err
	}
	for _, sh := range chosen[1:] {
		em, err := hhmmMinutes(sh.EndTime)
		if err != nil {
			return coveragePlan{}, err
		}
		if em > endMin {
			endMin = em
		}
	}
	endTime := formatHHMM(endMin)
	names := make([]string, len(chosen))
	for i, sh := range chosen {
		names[i] = sh.Name
	}
	win, err := EvaluateCoverageWindow(localNow, loc, first.StartTime, endTime, first.GraceMinutes, o.CheckinOpenBeforeMinutes)
	if err != nil {
		return coveragePlan{}, err
	}
	ids := make([]string, len(chosen))
	for i, sh := range chosen {
		ids[i] = sh.ID
	}
	sort.Strings(ids)
	return coveragePlan{
		ShiftIDs:       ids,
		Label:          strings.Join(names, " + "),
		StartTime:      first.StartTime,
		EndTime:        endTime,
		Grace:          first.GraceMinutes,
		IsCombo:        isCombo,
		Window:         win,
		AttendanceDate: win.AttendanceDate,
	}, nil
}
