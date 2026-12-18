package attendance

import (
	"fmt"
	"math"
	"time"
)

// HaversineMeters is the great-circle distance between two WGS84 points.
//
// Plain float64 arithmetic and the mean Earth radius (6371 km) — the same
// formula the spec states. A check-in is accepted or refused on this number
// alone, so it is one pure function with one test table rather than anything
// the handler computes.
func HaversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusMeters = 6371000
	toRad := func(deg float64) float64 { return deg * math.Pi / 180 }
	dLat := toRad(lat2 - lat1)
	dLon := toRad(lon2 - lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusMeters * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// ShiftWindow is the evaluated result for one instant at one outlet.
type ShiftWindow struct {
	AttendanceDate   string
	ShiftStart       time.Time
	WindowOpen       time.Time
	WindowClose      time.Time
	GraceDeadline    time.Time
	InWindow         bool
	IsLate           bool
	LateMinutes      int
	LocalTimeDisplay string
}

// ParseShiftStart reads "HH:MM" (or "HH:MM:SS") into hour, minute, second.
func ParseShiftStart(s string) (int, int, int, error) {
	var h, m, sec int
	n, err := fmt.Sscanf(s, "%d:%d:%d", &h, &m, &sec)
	if err != nil {
		// Try HH:MM, which is the form stored in the database.
		n, err = fmt.Sscanf(s, "%d:%d", &h, &m)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("shift start: want HH:MM, got %q", s)
		}
		sec = 0
	}
	if n < 2 {
		return 0, 0, 0, fmt.Errorf("shift start: want HH:MM, got %q", s)
	}
	if h < 0 || h > 23 || m < 0 || m > 59 || sec < 0 || sec > 59 {
		return 0, 0, 0, fmt.Errorf("shift start: out of range %q", s)
	}
	return h, m, sec, nil
}

// EvaluateShiftWindow is the timezone-safe lateness calculation.
//
// All instants are handled in the outlet's location; only the stored server
// timestamp is UTC. The shift start is "today" in the outlet's local calendar
// date, so a check-in at 07:59 local belongs to today's shift window opening at
// 08:00 and is refused — it is not silently credited to yesterday.
//
// Overnight shifts (a start time whose window crosses local midnight) are out
// of scope: the window is evaluated against the same local date as the fix.
func EvaluateShiftWindow(serverUTC time.Time, loc *time.Location, shiftStart string, graceMinutes, openBeforeMinutes, closeAfterMinutes int) (ShiftWindow, error) {
	h, m, sec, err := ParseShiftStart(shiftStart)
	if err != nil {
		return ShiftWindow{}, err
	}
	local := serverUTC.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), h, m, sec, 0, loc)
	out := ShiftWindow{
		ShiftStart:       start,
		WindowOpen:       start.Add(-time.Duration(openBeforeMinutes) * time.Minute),
		WindowClose:      start.Add(time.Duration(closeAfterMinutes) * time.Minute),
		GraceDeadline:    start.Add(time.Duration(graceMinutes) * time.Minute),
		LocalTimeDisplay: local.Format("2006-01-02 15:04:05 MST"),
	}
	out.InWindow = !local.Before(out.WindowOpen) && !local.After(out.WindowClose)
	out.IsLate = local.After(out.GraceDeadline)
	if out.IsLate {
		// Late minutes are measured from the shift start, not from the grace
		// deadline — the spec's example: 11:05:01 with grace 5 is "6 minutes
		// late", not one.
		late := math.Ceil(local.Sub(start).Minutes())
		if late < 1 {
			late = 1
		}
		out.LateMinutes = int(late)
	}
	out.AttendanceDate = local.Format("2006-01-02")
	return out, nil
}

// LocalDate returns the calendar date of t in loc, as YYYY-MM-DD.
func LocalDate(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("2006-01-02")
}

// FormatUTC renders an instant the way the API's receipt examples do.
func FormatUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
