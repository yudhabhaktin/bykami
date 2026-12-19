package attendance

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"sort"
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
// clock. Only staff assigned to a shift that actually runs today count.
// "Not checked in yet" counts them without a check-in; "missing" lists a
// staff member once the grace deadline of their earliest shift today has
// passed without a check-in (so a shift-2-only worker is not missing at
// 11:00).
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
		localNow := now.In(loc)
		attDate := localNow.Format("2006-01-02")
		weekday := isoWeekday(localNow)

		// Shifts running today and their grace deadlines.
		running := []Shift{}
		deadlineByShift := map[string]time.Time{}
		openBefore := o.CheckinOpenBeforeMinutes
		for _, sh := range o.Shifts {
			if !sh.IsActive || !maskForDay(sh.Days, weekday) {
				continue
			}
			win, err := EvaluateCoverageWindow(now, loc, sh.StartTime, sh.EndTime, sh.GraceMinutes, openBefore)
			if err != nil {
				return Dashboard{}, err
			}
			running = append(running, sh)
			deadlineByShift[sh.ID] = win.GraceDeadline
		}
		runningByID := map[string]Shift{}
		for _, sh := range running {
			runningByID[sh.ID] = sh
		}

		// Assigned, active staff with at least one running shift today;
		// each person's deadline is the earliest of those shifts.
		type staff struct {
			id, name, code, email string
			deadline              time.Time
		}
		staffByID := map[string]*staff{}
		if len(running) > 0 {
			rows, err := s.db.QueryContext(ctx, `
				SELECT ss.shift_id, u.id, u.full_name, COALESCE(u.employee_code, ''), u.email
				  FROM attendance_shift_staff ss
				  JOIN attendance_shifts s ON s.id = ss.shift_id
				  JOIN attendance_users u ON u.id = ss.user_id
				 WHERE s.outlet_id = ? AND s.is_active = 1 AND u.status = 'ACTIVE'
				 ORDER BY LOWER(u.full_name), u.email, u.id`, o.ID)
			if err != nil {
				return Dashboard{}, err
			}
			for rows.Next() {
				var shiftID, id, name, code, email string
				if err := rows.Scan(&shiftID, &id, &name, &code, &email); err != nil {
					rows.Close()
					return Dashboard{}, err
				}
				if _, ok := runningByID[shiftID]; !ok {
					continue
				}
				dl := deadlineByShift[shiftID]
				p, ok := staffByID[id]
				if !ok {
					staffByID[id] = &staff{id: id, name: name, code: code, email: email, deadline: dl}
				} else if dl.Before(p.deadline) {
					p.deadline = dl
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return Dashboard{}, err
			}
			rows.Close()
		}
		assigned := make([]*staff, 0, len(staffByID))
		for _, p := range staffByID {
			assigned = append(assigned, p)
		}
		sort.SliceStable(assigned, func(i, j int) bool {
			a, b := strings.ToLower(assigned[i].name), strings.ToLower(assigned[j].name)
			if a != b {
				return a < b
			}
			return assigned[i].email < assigned[j].email
		})

		// Today's check-ins for this outlet.
		checkinRows, err := s.db.QueryContext(ctx, `
			SELECT user_id, is_late FROM attendance_logs
			 WHERE outlet_id = ? AND attendance_date = ? AND check_type = 'CHECK_IN'`,
			o.ID, attDate)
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
			AttendanceDate:   attDate,
			TotalAssigned:    len(assigned),
			PastGrace:        false,
			Missing:          []MissingStaff{},
			LocalTimeDisplay: localNow.Format("2006-01-02 15:04:05 MST"),
		}
		earliest := time.Time{}
		hasDeadline := false
		for _, p := range assigned {
			if len(running) > 0 {
				// p.deadline is always set when running is non-empty.
				if !hasDeadline || p.deadline.Before(earliest) {
					earliest, hasDeadline = p.deadline, true
				}
			}
			isLate, present := checkins[p.id]
			if !present {
				card.NotCheckedIn++
				if now.After(p.deadline) {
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
		sortMissing(card.Missing)
		card.PastGrace = len(card.Missing) > 0
		if hasDeadline {
			card.GraceDeadlineUTC = FormatUTC(earliest)
		}
		out.Outlets = append(out.Outlets, card)
	}
	return out, nil
}

// sortMissing orders the missing list like the staff list.
func sortMissing(m []MissingStaff) {
	sort.SliceStable(m, func(i, j int) bool {
		a, b := strings.ToLower(m[i].FullName), strings.ToLower(m[j].FullName)
		if a != b {
			return a < b
		}
		return m[i].Email < m[j].Email
	})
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
func (s *Service) ExportCSV(ctx context.Context, f LogFilter, w io.Writer) error {
	bw := bufio.NewWriter(w)
	if _, err := bw.WriteString("\ufeff"); err != nil {
		return err
	}
	cw := csv.NewWriter(bw)
	header := []string{
		"Date", "Check Type", "Staff Name", "Employee Code", "Email", "Outlet Code", "Outlet Name", "Shift",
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
			csvText(it.ShiftLabel),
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
