package booking

import (
	"context"
	"errors"
	"testing"
	"time"
)

// occurrenceCalendar is a fake that answers the newer occurrence-list path, so
// tests can cover the shared-account calendar behavior real Google uses.
type occurrenceCalendar struct {
	*fakeCalendar
	occ      map[string][]Occurrence
	occErr   error
	occCalls int
}

func (o *occurrenceCalendar) Occurrences(_ context.Context, calendarID string, _, _ time.Time) ([]Occurrence, error) {
	o.occCalls++
	if o.occErr != nil {
		return nil, o.occErr
	}
	return o.occ[calendarID], nil
}

// Two rooms on one Google account share one calendar. A mirrored booking for
// one room must not block its sibling; manual owner events still block every
// room on the account, including one that overlaps an app booking (which
// free/busy's merged ranges would have hidden).
func TestSharedAccountCalendarFiltersAppEventsAndKeepsManualBlocks(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()
	if _, err := db.Exec(`UPDATE booking_resources
		SET google_calendar_id = 'shared@gmail.com', google_account = 'shared@gmail.com'
		WHERE id IN ('photobox', 'self-photo')`); err != nil {
		t.Fatalf("share calendar: %v", err)
	}

	at := wib(2026, 8, 12, 14, 0)
	booking, err := d.Book(ctx, request("photobox-y2k", at, 3))
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	// The fake writes evt_1. The poll lists it as an occurrence at the reserved
	// slot alongside a manual owner block.
	cal := &occurrenceCalendar{
		fakeCalendar: &fakeCalendar{},
		occ: map[string][]Occurrence{
			"shared@gmail.com": {
				{ID: "evt_1", StartsAt: at, EndsAt: at.Add(30 * time.Minute)},
				{ID: "manual_block", StartsAt: at.Add(time.Hour), EndsAt: at.Add(2 * time.Hour)},
			},
		},
	}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if cal.occCalls == 0 {
		t.Fatal("worker used free/busy instead of occurrences on a calendar that supports it")
	}
	if cal.freeBusyCalls() != 0 {
		t.Errorf("worker called free/busy %d times, want 0 with an occurrence lister", cal.freeBusyCalls())
	}
	if got := cal.events(); len(got) != 1 || got[0].event.Summary == "" {
		t.Fatalf("mirrored events = %d, want the one booking", len(got))
	}
	var storedEvent, storedCal string
	if err := db.QueryRow(`SELECT gcal_event_id, gcal_calendar_id FROM bookings WHERE id = ?`, booking.ID).Scan(&storedEvent, &storedCal); err != nil {
		t.Fatal(err)
	}
	if storedEvent != "evt_1" || storedCal != "shared@gmail.com" {
		t.Fatalf("attached event = (%q, %q), want evt_1 on shared calendar", storedEvent, storedCal)
	}

	type span struct{ from, to int64 }
	rows, err := db.Query(`SELECT starts_at, ends_at FROM booking_calendar_busy
		WHERE resource_id IN ('photobox', 'self-photo') ORDER BY starts_at, resource_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []span
	for rows.Next() {
		var sp span
		if err := rows.Scan(&sp.from, &sp.to); err != nil {
			t.Fatal(err)
		}
		got = append(got, sp)
	}
	if len(got) != 2 {
		t.Fatalf("cached busy spans = %+v, want only manual_block on each of two rooms (no evt_1)", got)
	}
	for i, sp := range got {
		if sp.from == at.Unix() && sp.to == at.Add(30*time.Minute).Unix() {
			t.Errorf("span %d is the app-mirrored booking and should have been dropped: %+v", i, sp)
		}
	}

	// Self photo keeps selling 14:00 even though its sibling's booking is on the
	// same calendar.
	found := false
	for _, start := range starts(day(d, t, "self-mini", at)) {
		if start == "14:00" {
			found = true
		}
	}
	if !found {
		t.Error("sibling room's 14:00 slot was closed by a booking on the same shared calendar")
	}
	// But the manual owner block at 15:00 applies to it too.
	for _, start := range starts(day(d, t, "self-mini", at)) {
		if start == "15:00" || start == "15:30" {
			t.Errorf("manual owner block on the shared calendar left self-photo %s for sale", start)
		}
	}
}

// A manual owner event that overlaps a mirrored app booking must survive the
// filter as its own range; free/busy would have merged both into one anonymous
// range and subtracting the booking would have erased the manual block too.
func TestSharedCalendarKeepsManualEventOverlappingAnAppBooking(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()
	if _, err := db.Exec(`UPDATE booking_resources SET google_calendar_id = 'shared@gmail.com', google_account = 'shared@gmail.com' WHERE id = 'photobox'`); err != nil {
		t.Fatal(err)
	}
	at := wib(2026, 8, 12, 14, 0)
	if _, err := d.Book(ctx, request("photobox-y2k", at, 3)); err != nil {
		t.Fatalf("book: %v", err)
	}
	cal := &occurrenceCalendar{
		fakeCalendar: &fakeCalendar{},
		occ: map[string][]Occurrence{
			"shared@gmail.com": {
				{ID: "evt_1", StartsAt: at, EndsAt: at.Add(30 * time.Minute)},
				{ID: "manual_overlap", StartsAt: at.Add(10 * time.Minute), EndsAt: at.Add(25 * time.Minute)},
			},
		},
	}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	var from, to int64
	if err := db.QueryRow(`SELECT starts_at, ends_at FROM booking_calendar_busy WHERE resource_id = 'photobox'`).Scan(&from, &to); err != nil {
		t.Fatalf("busy row: %v", err)
	}
	if from != at.Add(10*time.Minute).Unix() || to != at.Add(25*time.Minute).Unix() {
		t.Errorf("cached busy = %d–%d, want manual overlap %d–%d preserved and evt_1 dropped",
			from, to, at.Add(10*time.Minute).Unix(), at.Add(25*time.Minute).Unix())
	}
}

func TestSharedCalendarOccurrenceFailureKeepsTheCache(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()
	if _, err := db.Exec(`UPDATE booking_resources SET google_calendar_id = 'shared@gmail.com', google_account = 'shared@gmail.com' WHERE id = 'photobox'`); err != nil {
		t.Fatal(err)
	}
	at := wib(2026, 8, 12, 14, 0)
	cal := &occurrenceCalendar{
		fakeCalendar: &fakeCalendar{},
		occ:          map[string][]Occurrence{"shared@gmail.com": {{ID: "manual", StartsAt: at, EndsAt: at.Add(time.Hour)}}},
	}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	cal.occErr = errors.New("notFound — check it is shared")
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	var errText string
	if err := db.QueryRow(`SELECT error FROM booking_calendar_sync WHERE resource_id = 'photobox'`).Scan(&errText); err != nil {
		t.Fatal(err)
	}
	if errText == "" {
		t.Error("occurrence failure was not recorded on the sync row")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM booking_calendar_busy WHERE resource_id = 'photobox'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("cached busy ranges = %d, want the previous manual block kept on a failed poll", count)
	}
}
