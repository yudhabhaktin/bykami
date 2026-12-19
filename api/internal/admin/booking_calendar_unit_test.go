package admin

import (
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

func TestTanggalWIBUsesIndonesianNames(t *testing.T) {
	day := time.Date(2026, 12, 20, 9, 0, 0, 0, wib)
	if got, want := tanggalWIB(day), "Minggu, 20 Desember 2026"; got != want {
		t.Fatalf("tanggalWIB = %q, want %q", got, want)
	}
	if got, want := tanggalWIB(time.Date(2027, 8, 17, 9, 0, 0, 0, wib)), "Selasa, 17 Agustus 2027"; got != want {
		t.Fatalf("tanggalWIB = %q, want %q", got, want)
	}
}

func TestSubtractSpansMergesAndClips(t *testing.T) {
	base := []minuteSpan{{start: 0, end: 60}, {start: 50, end: 100}, {start: 120, end: 150}}
	cuts := []minuteSpan{{start: 10, end: 20}, {start: 15, end: 30}, {start: 130, end: 160}}
	got := subtractSpans(base, cuts)
	want := []minuteSpan{{start: 0, end: 10}, {start: 30, end: 100}, {start: 120, end: 130}}
	if len(got) != len(want) {
		t.Fatalf("subtractSpans = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("subtractSpans = %v, want %v", got, want)
		}
	}
	if left := subtractSpans([]minuteSpan{{start: 5, end: 15}}, []minuteSpan{{start: 0, end: 20}}); len(left) != 0 {
		t.Fatalf("fully covered span left %v", left)
	}
}

func TestBuildCalendarDayKeepsProportionalEventHeights(t *testing.T) {
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, wib)
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 12, 20, hour, minute, 0, 0, wib)
	}
	resources := []booking.Resource{{ID: "photobox-y2k", Name: "Photobox Y2K"}}
	services := map[string]booking.Service{
		"y2k":  {ID: "y2k", ResourceID: "photobox-y2k", Name: "Y2K", DurationMinutes: 10, BufferMinutes: 20},
		"mini": {ID: "mini", ResourceID: "photobox-y2k", Name: "MINI", DurationMinutes: 5, BufferMinutes: 25},
		"long": {ID: "long", ResourceID: "photobox-y2k", Name: "PANJANG", DurationMinutes: 40, BufferMinutes: 20},
	}
	all := []booking.Booking{
		{ID: "a", ResourceID: "photobox-y2k", ServiceID: "y2k", Name: "Rina", StartsAt: at(14, 0), EndsAt: at(14, 10), Headcount: 2, Status: "confirmed"},
		{ID: "b", ResourceID: "photobox-y2k", ServiceID: "mini", Name: "Budi", StartsAt: at(15, 0), EndsAt: at(15, 5), Headcount: 1, Status: "confirmed"},
		{ID: "c", ResourceID: "photobox-y2k", ServiceID: "long", Name: "Sari", StartsAt: at(16, 0), EndsAt: at(16, 40), Headcount: 2, Status: "confirmed"},
		{ID: "dead", ResourceID: "photobox-y2k", ServiceID: "y2k", Name: "Batal", StartsAt: at(17, 0), EndsAt: at(17, 10), Headcount: 2, Status: "cancelled"},
	}
	sched := booking.DayTimeline{OpensAt: 540, ClosesAt: 1260}
	busy := []booking.CalendarBusyRange{{ResourceID: "photobox-y2k", StartsAt: at(14, 0), EndsAt: at(15, 0)}}
	cal := buildCalendarDay(day, day, resources, services, all, sched, busy)
	if len(cal.Rooms) != 1 || len(cal.Rooms[0].Events) != 3 {
		t.Fatalf("events = %d, want 3 confirmed events", len(cal.Rooms[0].Events))
	}
	byID := map[string]calendarEvent{}
	for _, ev := range cal.Rooms[0].Events {
		byID[ev.ID] = ev
	}
	if got := byID["a"]; got.HeightPx != 20 || got.TopPx != 600 || !got.Compact || got.Tiny || got.ShowMeta {
		t.Errorf("10m event = top %d height %d compact=%v tiny=%v meta=%v, want top 600 height 20 compact only", got.TopPx, got.HeightPx, got.Compact, got.Tiny, got.ShowMeta)
	}
	if got := byID["b"]; got.HeightPx != 10 || got.TopPx != 720 || !got.Compact || !got.Tiny || got.ShowMeta {
		t.Errorf("5m event = top %d height %d compact=%v tiny=%v meta=%v, want top 720 height 10 tiny", got.TopPx, got.HeightPx, got.Compact, got.Tiny, got.ShowMeta)
	}
	if got := byID["c"]; got.HeightPx != 80 || got.TopPx != 840 || got.Compact || got.ShowMeta != true {
		t.Errorf("40m event = top %d height %d compact=%v meta=%v, want top 840 height 80 with meta", got.TopPx, got.HeightPx, got.Compact, got.ShowMeta)
	}
	// The cached group range represents a manual owner event, not the booking's
	// mirrored event (the worker drops those by id). It stays whole even while
	// overlapping the 14:00 booking, and the booking is marked as a conflict.
	if len(cal.Groups) != 1 || len(cal.Groups[0].Busy) != 1 {
		t.Fatalf("group busy blocks = %d, want 1", len(cal.Groups[0].Busy))
	}
	if b := cal.Groups[0].Busy[0]; b.TopPx != 600 || b.HeightPx != 120 || b.TimeRange != "14:00–15:00" {
		t.Errorf("group busy = %+v, want top 600 height 120 14:00–15:00", b)
	}
	if got := byID["a"]; !got.Conflict || got.ConflictNote != "Bentrok Google" {
		t.Errorf("overlapping booking = conflict %v note %q, want Bentrok Google", got.Conflict, got.ConflictNote)
	}
}

func TestBuildCalendarDayDrawsClosuresAndBreaksWithLabels(t *testing.T) {
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, wib)
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 12, 20, hour, minute, 0, 0, wib)
	}
	sched := booking.DayTimeline{
		OpensAt: 540, ClosesAt: 1260,
		Breaks: []booking.TimelineBreak{{StartsAt: at(12, 0), EndsAt: at(12, 30), Reason: "Dzuhur"}},
		Closures: []booking.TimelineClosure{
			{StartsAt: at(12, 0), EndsAt: at(13, 0), Reason: "Libur Idulfitri"},
			{ResourceID: "photobox-vintage", StartsAt: at(19, 0), EndsAt: at(20, 0), Reason: "Servis"},
		},
	}
	resources := []booking.Resource{{ID: "photobox-y2k", Name: "Photobox Y2K"}, {ID: "photobox-vintage", Name: "Photobox Vintage"}}
	cal := buildCalendarDay(day, day, resources, nil, nil, sched, nil)
	if len(cal.Breaks) != 1 || cal.Breaks[0].Label != "Dzuhur" {
		t.Fatalf("breaks = %+v, want one Dzuhur band", cal.Breaks)
	}
	if len(cal.Closures) != 1 || cal.Closures[0].Label != "Tutup · Libur Idulfitri" {
		t.Fatalf("whole-studio closures = %+v, want Tutup · Libur Idulfitri", cal.Closures)
	}
	if len(cal.Rooms[0].Closures) != 0 || len(cal.Rooms[1].Closures) != 1 || cal.Rooms[1].Closures[0].Label != "Tutup · Servis" {
		t.Fatalf("room closures = y2k %v vintage %v, want only Vintage", cal.Rooms[0].Closures, cal.Rooms[1].Closures)
	}
	kinds := map[string]int{}
	for _, group := range cal.Agenda {
		for _, item := range group.Items {
			kinds[item.Kind]++
		}
	}
	if kinds["closure"] != 2 || kinds["break"] != 1 {
		t.Errorf("agenda kinds = %v, want 2 closures + 1 break", kinds)
	}
}

func TestSortedCalendarRoomsOrdersTwoSharedGroups(t *testing.T) {
	resources := []booking.Resource{
		{ID: "self-photo", Name: "Self photo", GoogleCalendarID: "kamistudiobykami@gmail.com", GoogleAccount: "kamistudiobykami@gmail.com"},
		{ID: "photobox-lighting", Name: "Photobox LIGHTING", GoogleCalendarID: "boothbykami@gmail.com", GoogleAccount: "boothbykami@gmail.com"},
		{ID: "photobox-y2k", Name: "Photobox Y2K", GoogleCalendarID: "kamistudiobykami@gmail.com", GoogleAccount: "kamistudiobykami@gmail.com"},
		{ID: "photobox-vintage", Name: "Photobox Vintage", GoogleCalendarID: "boothbykami@gmail.com", GoogleAccount: "boothbykami@gmail.com"},
		{ID: "photobox-maroon", Name: "Photobox Maroon", GoogleCalendarID: "boothbykami@gmail.com", GoogleAccount: "boothbykami@gmail.com"},
		{ID: "extra", Name: "Tanpa kalender"},
	}
	got := sortedCalendarRooms(resources)
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	want := []string{"photobox-vintage", "photobox-maroon", "photobox-lighting", "photobox-y2k", "self-photo", "extra"}
	if len(ids) != len(want) {
		t.Fatalf("sorted = %v", ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("sorted = %v, want booth lanes, studio lanes, then unlinked: %v", ids, want)
		}
	}
}
