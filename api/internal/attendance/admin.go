package attendance

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"
)

// MissingStaff is one assigned staff member who has not checked in yet after
// the grace deadline.
type MissingStaff struct {
	UserID       string `json:"user_id"`
	FullName     string `json:"full_name"`
	EmployeeCode string `json:"employee_code"`
	Email        string `json:"email"`
}

// DashboardOutlet is one outlet's card on the today overview.
type DashboardOutlet struct {
	OutletID         string         `json:"outlet_id"`
	Code             string         `json:"code"`
	Name             string         `json:"name"`
	AttendanceDate   string         `json:"attendance_date"`
	TotalAssigned    int            `json:"total_assigned"`
	PresentOnTime    int            `json:"present_on_time"`
	Late             int            `json:"late"`
	NotCheckedIn     int            `json:"not_checked_in"`
	PastGrace        bool           `json:"past_grace"`
	Missing          []MissingStaff `json:"missing"`
	GraceDeadlineUTC string         `json:"grace_deadline_utc"`
	LocalTimeDisplay string         `json:"local_time_display"`
}

// Dashboard is the admin's Today overview.
type Dashboard struct {
	GeneratedAt string            `json:"generated_at"`
	Outlets     []DashboardOutlet `json:"outlets"`
}

// DashboardToday computes each active outlet's summary against the server
// clock. "Not checked in yet" counts assigned active staff without a check-in;
// "missing" lists them once the grace deadline has passed.
func (s *Service) DashboardToday(ctx context.Context) (Dashboard, error) {
	now := s.now()
	out := Dashboard{GeneratedAt: FormatUTC(now), Outlets: []DashboardOutlet{}}
	outlets, err := s.ListOutlets(ctx)
	if err != nil {
		return Dashboard{}, err
	}
	for _, o := range outlets {
		if !o.IsActive {
			continue
		}
		loc, err := s.location(o.Timezone)
		if err != nil {
			return Dashboard{}, err
		}
		sw, err := EvaluateShiftWindow(now, loc, o.ShiftStartTime, o.GraceMinutes,
			o.CheckinOpenBeforeMinutes, o.CheckinCloseAfterMinutes)
		if err != nil {
			return Dashboard{}, err
		}

		// Assigned, active staff.
		rows, err := s.db.QueryContext(ctx, `
			SELECT u.id, u.full_name, COALESCE(u.employee_code, ''), u.email
			  FROM attendance_outlet_assignments a
			  JOIN attendance_users u ON u.id = a.user_id
			 WHERE a.outlet_id = ? AND u.status = 'ACTIVE'
			 ORDER BY LOWER(u.full_name), u.email`, o.ID)
		if err != nil {
			return Dashboard{}, err
		}
		type staff struct{ id, name, code, email string }
		var assigned []staff
		for rows.Next() {
			var p staff
			if err := rows.Scan(&p.id, &p.name, &p.code, &p.email); err != nil {
				rows.Close()
				return Dashboard{}, err
			}
			assigned = append(assigned, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Dashboard{}, err
		}
		rows.Close()

		// Today's check-ins for this outlet.
		checkinRows, err := s.db.QueryContext(ctx, `
			SELECT user_id, is_late FROM attendance_logs
			 WHERE outlet_id = ? AND attendance_date = ? AND check_type = 'CHECK_IN'`,
			o.ID, sw.AttendanceDate)
		if err != nil {
			return Dashboard{}, err
		}
		checkins := map[string]bool{}
		for checkinRows.Next() {
			var uid string
			var isLate int
			if err := checkinRows.Scan(&uid, &isLate); err != nil {
				checkinRows.Close()
				return Dashboard{}, err
			}
			checkins[uid] = isLate != 0
		}
		if err := checkinRows.Err(); err != nil {
			checkinRows.Close()
			return Dashboard{}, err
		}
		checkinRows.Close()

		card := DashboardOutlet{
			OutletID:         o.ID,
			Code:             o.Code,
			Name:             o.Name,
			AttendanceDate:   sw.AttendanceDate,
			TotalAssigned:    len(assigned),
			PastGrace:        now.After(sw.GraceDeadline),
			Missing:          []MissingStaff{},
			GraceDeadlineUTC: FormatUTC(sw.GraceDeadline),
			LocalTimeDisplay: sw.LocalTimeDisplay,
		}
		for _, p := range assigned {
			isLate, present := checkins[p.id]
			if !present {
				card.NotCheckedIn++
				if card.PastGrace {
					card.Missing = append(card.Missing, MissingStaff{
						UserID: p.id, FullName: p.name, EmployeeCode: p.code, Email: p.email,
					})
				}
				continue
			}
			if isLate {
				card.Late++
			} else {
				card.PresentOnTime++
			}
		}
		out.Outlets = append(out.Outlets, card)
	}
	return out, nil
}

// csvText neutralizes a cell a spreadsheet application would treat as a
// formula. Staff names and emails come from Google profiles and admin edits;
// CSV quoting alone does not stop Excel/LibreOffice evaluating a leading
// =, +, - or @.
func csvText(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// ExportCSV streams the filtered attendance log as Excel-friendly UTF-8 CSV
// (with a BOM). It never includes storage paths, hashes, tokens or user agents.
func (s *Service) ExportCSV(ctx context.Context, f logFilter, w io.Writer) error {
	bw := bufio.NewWriter(w)
	if _, err := bw.WriteString("\ufeff"); err != nil {
		return err
	}
	cw := csv.NewWriter(bw)
	header := []string{
		"Date", "Check Type", "Staff Name", "Employee Code", "Email", "Outlet Code", "Outlet Name",
		"Time (local)", "Status", "Late Minutes", "Distance (m)", "GPS Accuracy (m)",
		"Suspicious Flags", "Photo Status", "Photo Expires At",
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	err := s.ForEachLog(ctx, f, func(it LogItem) error {
		status := "ON_TIME"
		if it.IsLate {
			status = "LATE"
		}
		if it.CheckType == CheckOut {
			status = "CHECK_OUT"
		}
		rec := []string{
			it.AttendanceDate,
			it.CheckType,
			csvText(it.StaffName),
			csvText(it.EmployeeCode),
			csvText(it.Email),
			csvText(it.OutletCode),
			csvText(it.OutletName),
			it.LocalTimeDisplay,
			status,
			fmt.Sprintf("%d", it.LateMinutes),
			fmt.Sprintf("%.1f", it.DistanceMeters),
			fmt.Sprintf("%.1f", it.GPSAccuracyMeters),
			csvText(strings.Join(it.Flags, "|")),
			it.PhotoStatus,
			it.PhotoExpiresAt,
		}
		return cw.Write(rec)
	})
	cw.Flush()
	if err != nil {
		return err
	}
	if err := cw.Error(); err != nil {
		return err
	}
	return bw.Flush()
}

// LocalTimeDisplay formats an instant in an outlet's timezone. Used by tests
// and ops output.
func LocalTimeDisplay(t time.Time, timezone string) string {
	loc := time.UTC
	if l, err := time.LoadLocation(timezone); err == nil {
		loc = l
	}
	return t.In(loc).Format("2006-01-02 15:04:05 MST")
}
