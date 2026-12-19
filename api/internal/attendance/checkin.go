package attendance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// CheckInParams is the raw form a check-in submits. Coordinates and accuracy
// stay strings here so the service can validate them in the order the spec
// fixes: outlet first, then GPS, then photo.
type CheckInParams struct {
	OutletID         string
	Latitude         string
	Longitude        string
	AccuracyMeters   string
	CameraFacing     string
	ClientCapturedAt string // optional RFC3339; heuristic only
	// ShiftIDs is the check-in shift selection: one shift id, or several
	// (the "Semua shift" full-day combo). Empty defaults to the staff
	// member's only shift running today; check-out ignores it and inherits
	// the check-in's coverage.
	ShiftIDs  []string
	Photo     []byte
	UserAgent string
	IP        string
}

// Receipt is the 201 response for a check-in or check-out.
type Receipt struct {
	ID                 string   `json:"id"`
	OutletID           string   `json:"outlet_id"`
	OutletName         string   `json:"outlet_name"`
	ShiftLabel         string   `json:"shift_label"`
	AttendanceDate     string   `json:"attendance_date"`
	CheckType          string   `json:"check_type"`
	ServerTimestampUTC string   `json:"server_timestamp_utc"`
	LocalTimeDisplay   string   `json:"local_time_display"`
	DistanceMeters     float64  `json:"distance_meters"`
	GPSAccuracyMeters  float64  `json:"gps_accuracy_meters"`
	IsLate             bool     `json:"is_late"`
	LateMinutes        int      `json:"late_minutes"`
	PhotoStatus        string   `json:"photo_status"`
	PhotoExpiresAt     string   `json:"photo_expires_at"`
	SuspiciousFlags    []string `json:"suspicious_flags,omitempty"`
}

var (
	errAccountInactive  = apiErr(403, "ACCOUNT_INACTIVE", "Your account is not active.")
	errIdentityMismatch = apiErr(403, "AUTH_IDENTITY_MISMATCH", "This email is already linked to a different Google account.")
)

// CheckIn accepts a geofenced check-in with a mandatory photo.
func (s *Service) CheckIn(ctx context.Context, userID string, p CheckInParams) (Receipt, error) {
	return s.submit(ctx, userID, CheckIn, p)
}

// CheckOut accepts a check-out: same geofence and photo requirements, an
// existing check-in for the day, and no lateness calculation.
func (s *Service) CheckOut(ctx context.Context, userID string, p CheckInParams) (Receipt, error) {
	return s.submit(ctx, userID, CheckOut, p)
}

func (s *Service) submit(ctx context.Context, userID, checkType string, p CheckInParams) (Receipt, error) {
	// 1. Auth session valid & user active. (The session is resolved by the HTTP
	// layer; the status is re-checked here because a disabled account must not
	// be able to submit even with a live cookie.)
	user, err := s.UserByID(ctx, userID)
	if err != nil {
		if e, ok := asAPIError(err); ok {
			return Receipt{}, e
		}
		return Receipt{}, errUnauthenticated
	}
	if user.Status != StatusActive {
		return Receipt{}, errAccountInactive
	}

	// 2. Outlet exists, is active, and the user is assigned to it.
	outletID := strings.TrimSpace(p.OutletID)
	if outletID == "" {
		return Receipt{}, errOutletNotFound
	}
	outlet, err := s.OutletByID(ctx, outletID)
	if err != nil {
		if e, ok := asAPIError(err); ok {
			return Receipt{}, e
		}
		return Receipt{}, err
	}
	if !outlet.IsActive {
		return Receipt{}, errOutletNotFound
	}
	assigned, err := s.isAssigned(ctx, userID, outletID)
	if err != nil {
		return Receipt{}, err
	}
	if !assigned {
		return Receipt{}, errOutletNotAssigned
	}

	// 3. Feature flag check for rotating QR: out of scope for this pass.

	// 4. Parse & validate the GPS numbers.
	lat, lng, acc, gpsErr := parseGPS(p)
	if gpsErr != nil {
		return Receipt{}, gpsErr
	}

	// 5. Accuracy gate.
	if acc > float64(outlet.MaxAccuracyMeters) {
		return Receipt{}, apiErrDetails(422, "GPS_ACCURACY_TOO_LOW",
			fmt.Sprintf("Your GPS accuracy is ±%.0f m; the outlet requires ±%d m or better.", acc, outlet.MaxAccuracyMeters),
			map[string]any{"accuracy_meters": acc, "max_accuracy_meters": outlet.MaxAccuracyMeters})
	}

	// 6. Distance gate (server-computed Haversine).
	distance := HaversineMeters(lat, lng, outlet.Latitude, outlet.Longitude)
	if distance > float64(outlet.RadiusMeters) {
		return Receipt{}, apiErrDetails(422, "OUT_OF_RADIUS",
			fmt.Sprintf("You are %.0f m away from the outlet (max allowed: %d m).", distance, outlet.RadiusMeters),
			map[string]any{"distance_meters": round1(distance), "radius_meters": outlet.RadiusMeters})
	}

	// 7. Photo present and within the upload cap.
	if len(p.Photo) == 0 {
		return Receipt{}, errPhotoRequired
	}
	if len(p.Photo) > PhotoMaxUploadBytes {
		return Receipt{}, errPhotoTooLarge
	}

	// 8. Decode, validate, strip metadata, resize and re-encode.
	jpeg, photoErr := ProcessPhoto(p.Photo)
	if photoErr != nil {
		return Receipt{}, photoErr
	}

	// 9. The server clock decides everything below; nothing the client sent can
	// move it.
	serverNow := s.now()
	loc, err := s.location(outlet.Timezone)
	if err != nil {
		return Receipt{}, err
	}
	localNow := serverNow.In(loc)
	today := localNow.Format("2006-01-02")

	// 10. Shift selection. A check-in names the shift(s) it covers: one
	// assigned shift, or "Semua shift" (all shifts assigned to this staff
	// member that run today at this outlet). A check-out inherits the
	// coverage snapshot of today's check-in.
	var coverage coveragePlan
	if checkType == CheckIn {
		shifts, err := s.assignedShiftsForDay(ctx, userID, outletID, isoWeekday(localNow))
		if err != nil {
			return Receipt{}, err
		}
		ids := p.ShiftIDs
		if len(ids) == 0 {
			switch len(shifts) {
			case 0:
				return Receipt{}, apiErr(422, "NO_SHIFT_TODAY", "Tidak ada shift untuk Anda di outlet ini hari ini.")
			case 1:
				ids = []string{shifts[0].ID}
			default:
				return Receipt{}, apiErr(422, "SHIFT_REQUIRED", "Pilih shift Anda atau Semua shift.")
			}
		}
		coverage, err = planCoverage(localNow, loc, outlet, shifts, ids)
		if err != nil {
			return Receipt{}, err
		}
		// Arrivals are gated by their coverage window; a check-out is gated by
		// the check-in on the same attendance date and may happen after the
		// arrival window has closed.
		if !coverage.Window.InWindow {
			return Receipt{}, apiErrDetails(422, "SHIFT_WINDOW_CLOSED",
				fmt.Sprintf("Jendela %s sudah tutup. Absen masuk dibuka %s dan ditutup %s (waktu lokal).",
					coverage.Label, coverage.Window.WindowOpen.In(loc).Format("15:04"), coverage.Window.WindowClose.In(loc).Format("15:04")),
				map[string]any{"window_open_utc": FormatUTC(coverage.Window.WindowOpen), "window_close_utc": FormatUTC(coverage.Window.WindowClose), "shift_label": coverage.Label})
		}
		hasIn, err := s.hasLog(ctx, userID, outletID, today, CheckIn)
		if err != nil {
			return Receipt{}, err
		}
		if hasIn {
			return Receipt{}, errAlreadyIn
		}
	} else {
		ci, err := s.checkInForDay(ctx, userID, outletID, today)
		if errors.Is(err, errNotFound) {
			return Receipt{}, errCheckInRequired
		}
		if err != nil {
			return Receipt{}, err
		}
		coverage = coveragePlan{
			ShiftIDs:       splitIDList(ci.CoverageShiftIDs),
			Label:          ci.ShiftLabel,
			StartTime:      ci.ShiftStart,
			EndTime:        ci.ShiftEnd,
			Grace:          ci.GraceMinutes,
			AttendanceDate: today,
		}
		hasOut, err := s.hasLog(ctx, userID, outletID, today, CheckOut)
		if err != nil {
			return Receipt{}, err
		}
		if hasOut {
			return Receipt{}, errAlreadyOut
		}
	}

	// 11. Lateness: only a check-in is late or on time.
	isLate, lateMinutes := false, 0
	if checkType == CheckIn {
		isLate, lateMinutes = coverage.Window.IsLate, coverage.Window.LateMinutes
	}

	// 13. Informational flags — never reject on these.
	var clientAt *time.Time
	if raw := strings.TrimSpace(p.ClientCapturedAt); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			u := t.UTC()
			clientAt = &u
		}
	}
	flags, err := s.suspiciousFlags(ctx, userID, outlet, today, lat, lng, acc, p.UserAgent, clientAt, serverNow)
	if err != nil {
		return Receipt{}, err
	}

	cameraFacing := strings.ToLower(strings.TrimSpace(p.CameraFacing))
	if cameraFacing != "user" && cameraFacing != "environment" {
		cameraFacing = "unknown"
	}

	// 14. Store the photo before the row, and delete it again if the row fails.
	id := newID()
	photoKey := fmt.Sprintf("attendance/%s/%s.jpg", serverNow.UTC().Format("2006/01/02"), id)
	if err := s.store.Put(ctx, photoKey, jpeg); err != nil {
		return Receipt{}, apiErr(500, "PHOTO_STORAGE_FAILED", "The photo could not be stored; the check-in was not recorded.")
	}
	cleanupPhoto := func() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.store.Delete(dctx, photoKey)
	}

	// 15. Attendance row + outbox row in one transaction.
	var flagsArg any
	if len(flags) > 0 {
		b, err := json.Marshal(flags)
		if err != nil {
			cleanupPhoto()
			return Receipt{}, err
		}
		flagsArg = string(b)
	}
	var clientAtArg any
	if clientAt != nil {
		clientAtArg = clientAt.Unix()
	}
	expires := serverNow.Add(PhotoRetention)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		cleanupPhoto()
		return Receipt{}, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO attendance_logs (
			id, user_id, outlet_id, attendance_date, check_type, server_timestamp_utc, client_captured_at_utc,
			latitude, longitude, gps_accuracy_meters, distance_meters, scheduled_shift_start, grace_minutes_snapshot,
			is_late, late_minutes, camera_facing, photo_storage_key, photo_storage, photo_mime, photo_size_bytes, photo_sha256,
			photo_status, photo_expires_at, suspicious_flags, user_agent, ip_address, shift_label, scheduled_shift_end,
			coverage_shift_ids, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'AVAILABLE', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID, outletID, today, checkType, serverNow.Unix(), clientAtArg,
		lat, lng, acc, distance, coverage.StartTime, coverage.Grace,
		boolInt(isLate), lateMinutes, cameraFacing, photoKey, s.storageDriver, "image/jpeg", len(jpeg), sha256Hex(jpeg),
		expires.Unix(), flagsArg, nullableText(p.UserAgent, 512), nullableText(p.IP, 64),
		coverage.Label, coverage.EndTime, coverageCSV(coverage.ShiftIDs), serverNow.Unix()); err != nil {
		// Roll back before the network call: store.Open gives the whole
		// monolith a single SQLite connection, so holding the transaction
		// open while deleting from R2 would stall every other request.
		_ = tx.Rollback()
		cleanupPhoto()
		if store.IsConstraint(err) {
			if checkType == CheckIn {
				return Receipt{}, errAlreadyIn
			}
			return Receipt{}, errAlreadyOut
		}
		return Receipt{}, fmt.Errorf("attendance: insert log: %w", err)
	}

	var outboxID string
	if channel := s.notifier.channel(); channel != "" {
		outboxID = newID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO attendance_outbox (id, attendance_log_id, channel, status, attempt_count, next_retry_at, created_at)
			VALUES (?, ?, ?, 'PENDING', 0, ?, ?)`,
			outboxID, id, channel, serverNow.Unix(), serverNow.Unix()); err != nil {
			_ = tx.Rollback()
			cleanupPhoto()
			return Receipt{}, fmt.Errorf("attendance: insert outbox: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		cleanupPhoto()
		return Receipt{}, fmt.Errorf("attendance: commit check-in: %w", err)
	}

	// 16. Notify after commit, never blocking the response.
	if outboxID != "" {
		go s.dispatchOutbox(context.Background(), outboxID)
	}

	receipt := Receipt{
		ID:                 id,
		OutletID:           outlet.ID,
		OutletName:         outlet.Name,
		ShiftLabel:         coverage.Label,
		AttendanceDate:     today,
		CheckType:          checkType,
		ServerTimestampUTC: FormatUTC(serverNow),
		LocalTimeDisplay:   localNow.Format("2006-01-02 15:04:05 MST"),
		DistanceMeters:     round1(distance),
		GPSAccuracyMeters:  round1(acc),
		IsLate:             isLate,
		LateMinutes:        lateMinutes,
		PhotoStatus:        PhotoAvailable,
		PhotoExpiresAt:     FormatUTC(expires),
		SuspiciousFlags:    flags,
	}
	return receipt, nil
}

func parseGPS(p CheckInParams) (lat, lng, acc float64, e *APIError) {
	latS := strings.TrimSpace(p.Latitude)
	lngS := strings.TrimSpace(p.Longitude)
	accS := strings.TrimSpace(p.AccuracyMeters)
	if latS == "" || lngS == "" || accS == "" {
		return 0, 0, 0, errGPSRequired
	}
	lat, err1 := strconv.ParseFloat(latS, 64)
	lng, err2 := strconv.ParseFloat(lngS, 64)
	acc, err3 := strconv.ParseFloat(accS, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, errGPSRequired
	}
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lng) || math.IsInf(lng, 0) ||
		math.IsNaN(acc) || math.IsInf(acc, 0) {
		return 0, 0, 0, errGPSRequired
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 || acc <= 0 {
		return 0, 0, 0, errGPSRequired
	}
	return lat, lng, acc, nil
}

func (s *Service) hasLog(ctx context.Context, userID, outletID, attendanceDate, checkType string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `
		SELECT 1 FROM attendance_logs
		 WHERE user_id = ? AND outlet_id = ? AND attendance_date = ? AND check_type = ?`,
		userID, outletID, attendanceDate, checkType).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) suspiciousFlags(ctx context.Context, userID string, outlet Outlet, attendanceDate string,
	lat, lng, acc float64, userAgent string, clientAt *time.Time, now time.Time) ([]string, error) {
	flags := []string{}

	// Exact same coordinates (rounded to 6 decimals) as an earlier check-in by
	// the same user on another day.
	var plat, plng float64
	err := s.db.QueryRowContext(ctx, `
		SELECT latitude, longitude FROM attendance_logs
		 WHERE user_id = ? AND check_type = 'CHECK_IN' AND attendance_date <> ?
		 ORDER BY server_timestamp_utc DESC LIMIT 1`, userID, attendanceDate).Scan(&plat, &plng)
	switch {
	case err == nil:
		if math.Abs(math.Round(plat*1e6)/1e6-math.Round(lat*1e6)/1e6) < 1e-9 &&
			math.Abs(math.Round(plng*1e6)/1e6-math.Round(lng*1e6)/1e6) < 1e-9 {
			flags = append(flags, "IDENTICAL_COORDS_PREV_DAY")
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return nil, err
	}

	if acc < 1 {
		flags = append(flags, "VERY_HIGH_SYNTHETIC_ACCURACY")
	}
	if !looksMobile(userAgent) {
		flags = append(flags, "DESKTOP_USER_AGENT")
	}
	if clientAt != nil {
		drift := now.Sub(*clientAt)
		if drift < 0 {
			drift = -drift
		}
		if drift > 5*time.Minute {
			flags = append(flags, "LARGE_CLIENT_CLOCK_DRIFT")
		}
	}
	if acc > float64(outlet.RadiusMeters) {
		flags = append(flags, "LOW_GPS_ACCURACY_WARN")
	}
	return flags, nil
}

func looksMobile(ua string) bool {
	l := strings.ToLower(ua)
	for _, token := range []string{"mobile", "android", "iphone", "ipad", "ipod"} {
		if strings.Contains(l, token) {
			return true
		}
	}
	return false
}

// GetPhoto streams a stored photo to its owner or an admin. A purged photo is
// gone: 410 PHOTO_EXPIRED. Storage keys never appear in any response.
func (s *Service) GetPhoto(ctx context.Context, requester User, logID string) ([]byte, string, error) {
	rec, err := s.logByID(ctx, logID)
	if err != nil {
		return nil, "", err
	}
	if requester.ID != rec.UserID && !requester.IsAdmin() {
		return nil, "", errForbidden
	}
	return s.readPhoto(ctx, rec)
}

// GetPhotoForAdmin streams a stored photo for the manager-only console. The
// console checks the manager session before calling; this method only enforces
// the photo lifecycle rules (tombstone, expiry, backend) and never accepts a
// storage key from the caller.
func (s *Service) GetPhotoForAdmin(ctx context.Context, logID string) ([]byte, string, error) {
	rec, err := s.logByID(ctx, logID)
	if err != nil {
		return nil, "", err
	}
	return s.readPhoto(ctx, rec)
}

func (s *Service) readPhoto(ctx context.Context, rec logRecord) ([]byte, string, error) {
	if rec.PhotoStatus == PhotoDeleted || rec.PhotoStorageKey == "" {
		return nil, "", errPhotoExpired
	}
	// Expiry is enforced on read, not left to the daily purge: a photo is
	// gone at photo_expires_at even if the cleanup job has not run yet.
	if !s.now().Before(rec.PhotoExpiresAt) {
		return nil, "", errPhotoExpired
	}
	// The storage backend is part of the photo's identity; never try to read
	// (or let cleanup purge) a key against a backend that does not own it.
	if rec.PhotoStorage != "" && rec.PhotoStorage != s.storageDriver {
		return nil, "", apiErr(404, "PHOTO_NOT_FOUND", "The photo is stored on a different storage backend than the one configured now.")
	}
	if s.store == nil {
		return nil, "", errPhotoExpired
	}
	data, err := s.store.Get(ctx, rec.PhotoStorageKey)
	if errors.Is(err, ErrNotFound) {
		return nil, "", errPhotoExpired
	}
	if err != nil {
		return nil, "", err
	}
	mime := rec.PhotoMime
	if mime == "" {
		mime = "image/jpeg"
	}
	return data, mime, nil
}

// ShiftOption is one selectable attendance coverage on the staff home
// screen: a single assigned shift that runs today, or the "Semua shift"
// full-day combo (all of today's assigned shifts, earliest start to latest
// end).
type ShiftOption struct {
	ShiftIDs         []string `json:"shift_ids"`
	Name             string   `json:"name"`
	StartTime        string   `json:"start_time"`
	EndTime          string   `json:"end_time"`
	GraceMinutes     int      `json:"grace_minutes"`
	IsCombo          bool     `json:"is_combo"`
	AttendanceDate   string   `json:"attendance_date"`
	ShiftStartUTC    string   `json:"shift_start_utc"`
	WindowOpenUTC    string   `json:"window_open_utc"`
	WindowCloseUTC   string   `json:"window_close_utc"`
	GraceDeadlineUTC string   `json:"grace_deadline_utc"`
	InWindow         bool     `json:"in_window"`
	IsLate           bool     `json:"is_late"`
	LateMinutes      int      `json:"late_minutes"`
}

// TodayOutlet is one outlet the staff member has shifts at today/at all.
type TodayOutlet struct {
	Outlet
	Shifts   []ShiftOption `json:"shifts"`
	CheckIn  *LogItem      `json:"check_in"`
	CheckOut *LogItem      `json:"check_out"`
}

// StaffToday is everything the check-in page needs to render itself.
type StaffToday struct {
	ServerTime string        `json:"server_time"`
	User       User          `json:"user"`
	Outlets    []TodayOutlet `json:"outlets"`
}

// Today evaluates the staff member's assigned shifts for today against the
// server clock and returns the selectable coverage options plus today's
// check-in/check-out for each outlet reachable through their shifts.
func (s *Service) Today(ctx context.Context, user User) (StaffToday, error) {
	now := s.now()
	out := StaffToday{ServerTime: FormatUTC(now), User: user, Outlets: []TodayOutlet{}}

	for _, oid := range user.OutletIDs {
		o, err := s.OutletByID(ctx, oid)
		if err != nil {
			if e, ok := asAPIError(err); ok && e.Code == "OUTLET_NOT_FOUND" {
				continue
			}
			return StaffToday{}, err
		}
		if !o.IsActive {
			continue
		}
		loc, err := s.location(o.Timezone)
		if err != nil {
			return StaffToday{}, err
		}
		localNow := now.In(loc)
		attDate := localNow.Format("2006-01-02")
		defs, err := s.assignedShiftsForDay(ctx, user.ID, o.ID, isoWeekday(localNow))
		if err != nil {
			return StaffToday{}, err
		}
		options := make([]ShiftOption, 0, len(defs)+1)
		for _, sh := range defs {
			win, err := EvaluateCoverageWindow(now, loc, sh.StartTime, sh.EndTime, sh.GraceMinutes, o.CheckinOpenBeforeMinutes)
			if err != nil {
				return StaffToday{}, err
			}
			options = append(options, ShiftOption{
				ShiftIDs:         []string{sh.ID},
				Name:             sh.Name,
				StartTime:        sh.StartTime,
				EndTime:          sh.EndTime,
				GraceMinutes:     sh.GraceMinutes,
				AttendanceDate:   win.AttendanceDate,
				ShiftStartUTC:    FormatUTC(win.ShiftStart),
				WindowOpenUTC:    FormatUTC(win.WindowOpen),
				WindowCloseUTC:   FormatUTC(win.WindowClose),
				GraceDeadlineUTC: FormatUTC(win.GraceDeadline),
				InWindow:         win.InWindow,
				IsLate:           win.IsLate,
				LateMinutes:      win.LateMinutes,
			})
		}
		if len(defs) >= 2 {
			all := make([]string, len(defs))
			for i, sh := range defs {
				all[i] = sh.ID
			}
			cov, err := planCoverage(localNow, loc, o, defs, all)
			if err != nil {
				return StaffToday{}, err
			}
			win := cov.Window
			options = append(options, ShiftOption{
				ShiftIDs:         cov.ShiftIDs,
				Name:             cov.Label,
				StartTime:        cov.StartTime,
				EndTime:          cov.EndTime,
				GraceMinutes:     cov.Grace,
				IsCombo:          true,
				AttendanceDate:   win.AttendanceDate,
				ShiftStartUTC:    FormatUTC(win.ShiftStart),
				WindowOpenUTC:    FormatUTC(win.WindowOpen),
				WindowCloseUTC:   FormatUTC(win.WindowClose),
				GraceDeadlineUTC: FormatUTC(win.GraceDeadline),
				InWindow:         win.InWindow,
				IsLate:           win.IsLate,
				LateMinutes:      win.LateMinutes,
			})
		}
		today := TodayOutlet{Outlet: o, Shifts: options}
		rows, err := s.db.QueryContext(ctx,
			`SELECT `+logColumns+logFrom+` WHERE l.user_id = ? AND l.outlet_id = ? AND l.attendance_date = ?
			 ORDER BY l.server_timestamp_utc ASC, l.id ASC`, user.ID, o.ID, attDate)
		if err != nil {
			return StaffToday{}, err
		}
		for rows.Next() {
			rec, err := scanLog(rows)
			if err != nil {
				rows.Close()
				return StaffToday{}, err
			}
			item := rec.item()
			switch rec.CheckType {
			case CheckIn:
				it := item
				today.CheckIn = &it
			case CheckOut:
				it := item
				today.CheckOut = &it
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StaffToday{}, err
		}
		rows.Close()
		out.Outlets = append(out.Outlets, today)
	}
	return out, nil
}

// splitIDList parses the comma-joined shift id snapshot.
func splitIDList(csv string) []string {
	out := []string{}
	for _, part := range strings.Split(csv, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// coverageCSV canonicalizes a coverage id set for storage.
func coverageCSV(ids []string) string {
	cp := append([]string(nil), ids...)
	sort.Strings(cp)
	return strings.Join(cp, ",")
}

// checkInForDay returns today's check-in log at the outlet, if any.
func (s *Service) checkInForDay(ctx context.Context, userID, outletID, attendanceDate string) (logRecord, error) {
	rec, err := scanLog(s.db.QueryRowContext(ctx, `SELECT `+logColumns+logFrom+`
		 WHERE l.user_id = ? AND l.outlet_id = ? AND l.attendance_date = ? AND l.check_type = 'CHECK_IN'
		 ORDER BY l.server_timestamp_utc DESC, l.id DESC LIMIT 1`, userID, outletID, attendanceDate))
	if errors.Is(err, sql.ErrNoRows) {
		return logRecord{}, errNotFound
	}
	return rec, err
}

func nullableText(s string, max int) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if len(s) > max {
		s = s[:max]
	}
	return s
}
