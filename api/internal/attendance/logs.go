package attendance

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// LogItem is one attendance row as the API returns it. It carries the outlet's
// timezone-formatted time and never the storage key, hash or other internals.
type LogItem struct {
	ID                  string   `json:"id"`
	UserID              string   `json:"user_id"`
	StaffName           string   `json:"staff_name"`
	Email               string   `json:"email"`
	EmployeeCode        string   `json:"employee_code"`
	OutletID            string   `json:"outlet_id"`
	OutletName          string   `json:"outlet_name"`
	OutletCode          string   `json:"outlet_code"`
	ShiftLabel          string   `json:"shift_label"`
	AttendanceDate      string   `json:"attendance_date"`
	CheckType           string   `json:"check_type"`
	ServerTimestampUTC  string   `json:"server_timestamp_utc"`
	LocalTimeDisplay    string   `json:"local_time_display"`
	IsLate              bool     `json:"is_late"`
	LateMinutes         int      `json:"late_minutes"`
	DistanceMeters      float64  `json:"distance_meters"`
	GPSAccuracyMeters   float64  `json:"gps_accuracy_meters"`
	Latitude            float64  `json:"latitude"`
	Longitude           float64  `json:"longitude"`
	Flags               []string `json:"suspicious_flags"`
	HasFlags            bool     `json:"has_flags"`
	PhotoStatus         string   `json:"photo_status"`
	PhotoExpiresAt      string   `json:"photo_expires_at"`
	CameraFacing        string   `json:"camera_facing,omitempty"`
	ClientCapturedAtUTC string   `json:"client_captured_at_utc,omitempty"`
}

type logRecord struct {
	ID               string
	UserID           string
	OutletID         string
	AttendanceDate   string
	CheckType        string
	ServerTimestamp  time.Time
	ClientCapturedAt *time.Time
	Latitude         float64
	Longitude        float64
	AccuracyMeters   float64
	DistanceMeters   float64
	ShiftStart       string
	ShiftEnd         string
	ShiftLabel       string
	CoverageShiftIDs string
	GraceMinutes     int
	IsLate           bool
	LateMinutes      int
	CameraFacing     string
	PhotoStorageKey  string
	PhotoStorage     string
	PhotoMime        string
	PhotoSize        int
	PhotoSHA256      string
	PhotoStatus      string
	PhotoExpiresAt   time.Time
	PhotoDeletedAt   *time.Time
	Flags            []string
	UserAgent        string
	IPAddress        string
	StaffName        string
	EmployeeCode     string
	Email            string
	OutletName       string
	OutletCode       string
	OutletTimezone   string
}

// logColumns is the shared SELECT list. l.photo_storage records which backend
// owns l.photo_storage_key ("local" or "r2") so cleanup and reads never target
// the wrong backend after an operator switches storage configuration.
const logColumns = `l.id, l.user_id, l.outlet_id, l.attendance_date, l.check_type, l.server_timestamp_utc,
l.client_captured_at_utc, l.latitude, l.longitude, l.gps_accuracy_meters, l.distance_meters,
l.scheduled_shift_start, l.grace_minutes_snapshot, l.is_late, l.late_minutes, l.camera_facing,
l.photo_storage_key, l.photo_storage, l.photo_mime, l.photo_size_bytes, l.photo_sha256, l.photo_status, l.photo_expires_at,
l.photo_deleted_at, l.suspicious_flags, l.user_agent, l.ip_address,
l.shift_label, l.scheduled_shift_end, l.coverage_shift_ids,
u.full_name, u.employee_code, u.email, o.name, o.code, o.timezone`

const logFrom = ` FROM attendance_logs l
	JOIN attendance_users u ON u.id = l.user_id
	JOIN outlets o ON o.id = l.outlet_id`

func scanLog(r scanner) (logRecord, error) {
	var (
		rec                             logRecord
		clientAt, deletedAt             sql.NullInt64
		photoKey, photoStore, photoMime sql.NullString
		photoSHA, flags                 sql.NullString
		photoSize                       sql.NullInt64
		code, ua, ip                    sql.NullString
		serverTS, expiresAt             int64
		isLate                          int
	)
	if err := r.Scan(&rec.ID, &rec.UserID, &rec.OutletID, &rec.AttendanceDate, &rec.CheckType, &serverTS,
		&clientAt, &rec.Latitude, &rec.Longitude, &rec.AccuracyMeters, &rec.DistanceMeters,
		&rec.ShiftStart, &rec.GraceMinutes, &isLate, &rec.LateMinutes, &rec.CameraFacing,
		&photoKey, &photoStore, &photoMime, &photoSize, &photoSHA, &rec.PhotoStatus, &expiresAt,
		&deletedAt, &flags, &ua, &ip,
		&rec.ShiftLabel, &rec.ShiftEnd, &rec.CoverageShiftIDs,
		&rec.StaffName, &code, &rec.Email, &rec.OutletName, &rec.OutletCode, &rec.OutletTimezone); err != nil {
		return logRecord{}, err
	}
	rec.ServerTimestamp = time.Unix(serverTS, 0).UTC()
	rec.IsLate = isLate != 0
	rec.PhotoExpiresAt = time.Unix(expiresAt, 0).UTC()
	if clientAt.Valid {
		t := time.Unix(clientAt.Int64, 0).UTC()
		rec.ClientCapturedAt = &t
	}
	if deletedAt.Valid {
		t := time.Unix(deletedAt.Int64, 0).UTC()
		rec.PhotoDeletedAt = &t
	}
	rec.PhotoStorageKey = photoKey.String
	rec.PhotoStorage = photoStore.String
	rec.PhotoMime = photoMime.String
	rec.PhotoSize = int(photoSize.Int64)
	rec.PhotoSHA256 = photoSHA.String
	rec.EmployeeCode = code.String
	rec.UserAgent = ua.String
	rec.IPAddress = ip.String
	if flags.Valid && flags.String != "" && flags.String != "null" {
		_ = json.Unmarshal([]byte(flags.String), &rec.Flags)
	}
	if rec.Flags == nil {
		rec.Flags = []string{}
	}
	return rec, nil
}

func (rec logRecord) item() LogItem {
	loc := time.UTC
	if l, err := time.LoadLocation(rec.OutletTimezone); err == nil {
		loc = l
	}
	item := LogItem{
		ID:                 rec.ID,
		UserID:             rec.UserID,
		StaffName:          rec.StaffName,
		Email:              rec.Email,
		EmployeeCode:       rec.EmployeeCode,
		OutletID:           rec.OutletID,
		OutletName:         rec.OutletName,
		OutletCode:         rec.OutletCode,
		ShiftLabel:         rec.ShiftLabel,
		AttendanceDate:     rec.AttendanceDate,
		CheckType:          rec.CheckType,
		ServerTimestampUTC: FormatUTC(rec.ServerTimestamp),
		LocalTimeDisplay:   rec.ServerTimestamp.In(loc).Format("2006-01-02 15:04:05 MST"),
		IsLate:             rec.IsLate,
		LateMinutes:        rec.LateMinutes,
		DistanceMeters:     round1(rec.DistanceMeters),
		GPSAccuracyMeters:  round1(rec.AccuracyMeters),
		Latitude:           rec.Latitude,
		Longitude:          rec.Longitude,
		Flags:              rec.Flags,
		HasFlags:           len(rec.Flags) > 0,
		PhotoStatus:        rec.PhotoStatus,
		PhotoExpiresAt:     FormatUTC(rec.PhotoExpiresAt),
		CameraFacing:       rec.CameraFacing,
	}
	if rec.ClientCapturedAt != nil {
		item.ClientCapturedAtUTC = FormatUTC(*rec.ClientCapturedAt)
	}
	return item
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

type whereBuilder struct {
	clauses []string
	args    []any
}

func (w *whereBuilder) add(clause string, args ...any) {
	w.clauses = append(w.clauses, clause)
	w.args = append(w.args, args...)
}

func (w *whereBuilder) sql() string {
	if len(w.clauses) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.clauses, " AND ")
}

// LogFilter is the attendance log query shared by the admin table, the CSV
// export, the staff history endpoint and the manager-only console.
type LogFilter struct {
	DateFrom string
	DateTo   string
	OutletID string
	UserID   string
	// Status is ON_TIME or LATE (from is_late); empty means both.
	Status string
	// HasFlags: nil means both, true/false filter on a non-empty flags column.
	HasFlags *bool
}

func (f LogFilter) where() whereBuilder {
	var w whereBuilder
	if f.DateFrom != "" {
		w.add("l.attendance_date >= ?", f.DateFrom)
	}
	if f.DateTo != "" {
		w.add("l.attendance_date <= ?", f.DateTo)
	}
	if f.OutletID != "" {
		w.add("l.outlet_id = ?", f.OutletID)
	}
	if f.UserID != "" {
		w.add("l.user_id = ?", f.UserID)
	}
	switch strings.ToUpper(f.Status) {
	case "LATE":
		// is_late is only computed for arrivals; checkouts are always 0 and
		// must not show up under an "on time" filter.
		w.add("l.check_type = 'CHECK_IN'")
		w.add("l.is_late = 1")
	case "ON_TIME":
		w.add("l.check_type = 'CHECK_IN'")
		w.add("l.is_late = 0")
	}
	if f.HasFlags != nil {
		if *f.HasFlags {
			w.add("l.suspicious_flags IS NOT NULL AND l.suspicious_flags NOT IN ('', '[]', 'null')")
		} else {
			w.add("(l.suspicious_flags IS NULL OR l.suspicious_flags IN ('', '[]', 'null'))")
		}
	}
	return w
}

// Logs returns a page of attendance rows plus the total matching the filter.
func (s *Service) Logs(ctx context.Context, f LogFilter, limit, offset int) ([]LogItem, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	w := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+logFrom+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args := append(append([]any{}, w.args...), limit, offset)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+logColumns+logFrom+w.sql()+` ORDER BY l.server_timestamp_utc DESC, l.id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []LogItem{}
	for rows.Next() {
		rec, err := scanLog(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, rec.item())
	}
	return items, total, rows.Err()
}

// ForEachLog streams every row matching the filter in chronological order (for
// CSV export). No row limit: the caller is an authenticated admin.
func (s *Service) ForEachLog(ctx context.Context, f LogFilter, fn func(LogItem) error) error {
	w := f.where()
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+logColumns+logFrom+w.sql()+` ORDER BY l.attendance_date ASC, l.server_timestamp_utc ASC, l.id ASC`, w.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		rec, err := scanLog(rows)
		if err != nil {
			return err
		}
		if err := fn(rec.item()); err != nil {
			return err
		}
	}
	return rows.Err()
}

// History is the staff member's own attendance list.
func (s *Service) History(ctx context.Context, userID string, limit, offset int) ([]LogItem, int, error) {
	return s.Logs(ctx, LogFilter{UserID: userID}, limit, offset)
}

func (s *Service) logByID(ctx context.Context, id string) (logRecord, error) {
	rec, err := scanLog(s.db.QueryRowContext(ctx, `SELECT `+logColumns+logFrom+` WHERE l.id = ?`, id))
	if err == sql.ErrNoRows {
		return logRecord{}, errNotFound
	}
	return rec, err
}

// LogByID returns one attendance row for the manager-only console. Storage
// keys, hashes and other internals stay out of the returned LogItem.
func (s *Service) LogByID(ctx context.Context, id string) (LogItem, error) {
	rec, err := s.logByID(ctx, id)
	if err != nil {
		return LogItem{}, err
	}
	return rec.item(), nil
}
