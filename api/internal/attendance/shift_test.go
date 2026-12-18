package attendance

import (
	"math"
	"testing"
	"time"
)

func TestHaversineMeters(t *testing.T) {
	if got := HaversineMeters(-7.7928, 110.3656, -7.7928, 110.3656); got != 0 {
		t.Fatalf("same point = %v m, want 0", got)
	}

	// One degree of latitude is ~111.195 km on the mean-radius sphere. Use
	// offsets in the 50-1000 m range the acceptance criteria name.
	baseLat, baseLng := -7.7928, 110.3656
	const metersPerDegLat = 6371000 * math.Pi / 180
	for _, meters := range []float64{50, 74, 76, 100, 500, 1000} {
		offset := meters / metersPerDegLat
		got := HaversineMeters(baseLat, baseLng, baseLat+offset, baseLng)
		if math.Abs(got-meters) > 1.0 {
			t.Errorf("%.0f m offset gave %.3f m", meters, got)
		}
	}

	// A diagonal pair where both terms contribute.
	got := HaversineMeters(-6.2, 106.8, -6.21, 106.81)
	if got < 1400 || got > 1600 {
		t.Errorf("~1.5 km diagonal gave %.1f m", got)
	}
}

func jakarta(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestEvaluateShiftWindow(t *testing.T) {
	loc := jakarta(t)
	at := func(h, m, s int) time.Time {
		return time.Date(2026, 12, 18, h, m, s, 0, loc).UTC()
	}
	cases := []struct {
		name     string
		when     time.Time
		grace    int
		open     int
		close    int
		inWindow bool
		isLate   bool
		late     int
	}{
		{"10:55 WIB on time", at(10, 55, 0), 5, 180, 360, true, false, 0},
		{"11:05:00 WIB exactly at grace deadline", at(11, 5, 0), 5, 180, 360, true, false, 0},
		{"11:05:01 WIB past grace", at(11, 5, 1), 5, 180, 360, true, true, 6},
		{"11:32 WIB late 32", at(11, 32, 0), 5, 180, 360, true, true, 32},
		{"07:59:59 WIB before the 08:00 opening", at(7, 59, 59), 5, 180, 360, false, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sw, err := EvaluateShiftWindow(tc.when, loc, "11:00", tc.grace, tc.open, tc.close)
			if err != nil {
				t.Fatal(err)
			}
			if sw.InWindow != tc.inWindow || sw.IsLate != tc.isLate || sw.LateMinutes != tc.late {
				t.Errorf("got inWindow=%v isLate=%v late=%d, want %v %v %d",
					sw.InWindow, sw.IsLate, sw.LateMinutes, tc.inWindow, tc.isLate, tc.late)
			}
			if sw.AttendanceDate != "2026-12-18" {
				t.Errorf("attendance date = %s", sw.AttendanceDate)
			}
		})
	}
}

func TestEvaluateShiftWindowGraceZero(t *testing.T) {
	loc := jakarta(t)
	when := time.Date(2026, 12, 18, 11, 0, 1, 0, loc).UTC()
	sw, err := EvaluateShiftWindow(when, loc, "11:00", 0, 180, 360)
	if err != nil {
		t.Fatal(err)
	}
	if !sw.IsLate || sw.LateMinutes != 1 {
		t.Fatalf("one second after start with no grace: late=%v minutes=%d", sw.IsLate, sw.LateMinutes)
	}
}

func TestParseShiftStart(t *testing.T) {
	h, m, s, err := ParseShiftStart("11:00")
	if err != nil || h != 11 || m != 0 || s != 0 {
		t.Fatalf("11:00 → %d:%d:%d err=%v", h, m, s, err)
	}
	if _, _, _, err := ParseShiftStart("25:00"); err == nil {
		t.Fatal("25:00 accepted")
	}
	if _, _, _, err := ParseShiftStart("nonsense"); err == nil {
		t.Fatal("nonsense accepted")
	}
}
