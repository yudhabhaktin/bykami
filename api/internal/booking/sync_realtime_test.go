package booking

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestBookingAndCancellationNudgeTheWorkerImmediately(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()

	cal := &fakeCalendar{busy: map[string][]Busy{}}
	w := NewWorker(d, cal, slog.New(slog.NewJSONHandler(io.Discard, nil)), time.Hour, "Jajag")
	if w == nil {
		t.Fatal("NewWorker returned nil")
	}
	d.SetOnChange(w.Nudge)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go w.Run(runCtx)
	waitFor(t, "initial sync", func() bool { return cal.freeBusyCalls() >= 3 })

	b, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 0), 2))
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	waitFor(t, "booking mirrored on nudge", func() bool { return len(cal.events()) == 1 })
	if got := cal.events()[0].calendarID; got != "photobox@group.calendar.google.com" {
		t.Errorf("mirrored to %q", got)
	}

	if _, err := d.Cancel(ctx, b.ID, ""); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	waitFor(t, "cancelled event withdrawn on nudge", func() bool { return cal.deleteCalls() == 1 })
}

func TestRepointingARoomMovesUpcomingBookingsAndDeletesTheOldEvent(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()

	b, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 0), 2))
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if err := d.AttachEvent(ctx, b.ID, "photobox@group.calendar.google.com", "evt_old"); err != nil {
		t.Fatalf("attach old event: %v", err)
	}
	if _, err := db.Exec(
		`UPDATE booking_resources SET google_calendar_id = ? WHERE id = 'photobox'`,
		"new-room@group.calendar.google.com"); err != nil {
		t.Fatalf("repoint: %v", err)
	}

	cal := &fakeCalendar{busy: map[string][]Busy{}}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}

	evs := cal.events()
	if len(evs) != 1 || evs[0].calendarID != "new-room@group.calendar.google.com" {
		t.Fatalf("inserted = %+v, want one event on the new room calendar", evs)
	}
	if len(cal.deleted) != 1 || cal.deleted[0] != "evt_old" {
		t.Errorf("deleted = %v, want the old calendar event removed", cal.deleted)
	}
	got, err := d.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.GCalEventID != "evt_1" || got.GCalCalendarID != "new-room@group.calendar.google.com" {
		t.Errorf("booking event = (%q, %q), want new event and room calendar",
			got.GCalEventID, got.GCalCalendarID)
	}
}

func TestSetGoogleCalendarSharesOneCalendarBetweenRoomsAndAllowsMove(t *testing.T) {
	d, _ := newDesk(t)
	ctx := context.Background()

	// The studio runs two shared account calendars: several rooms point at the
	// same primary calendar on purpose.
	if err := d.SetGoogleCalendar(ctx, "photobox", "studio@gmail.com", "studio@gmail.com"); err != nil {
		t.Fatalf("set photobox: %v", err)
	}
	if err := d.SetGoogleCalendar(ctx, "self-photo", "studio@gmail.com", "studio@gmail.com"); err != nil {
		t.Fatalf("sharing one calendar between rooms: %v", err)
	}
	for _, id := range []string{"photobox", "self-photo"} {
		res, err := d.Resource(ctx, id)
		if err != nil {
			t.Fatalf("resource %s: %v", id, err)
		}
		if res.GoogleCalendarID != "studio@gmail.com" || res.GoogleAccount != "studio@gmail.com" {
			t.Errorf("%s mapping = (%q, %q), want shared studio calendar", id, res.GoogleCalendarID, res.GoogleAccount)
		}
	}

	// Moving a room to the booth account is allowed; the worker moves its future
	// mirrored events on the next pass.
	if err := d.SetGoogleCalendar(ctx, "photobox", "booth@gmail.com", "booth@gmail.com"); err != nil {
		t.Fatalf("reassigning room to another account: %v", err)
	}
	res, err := d.Resource(ctx, "photobox")
	if err != nil {
		t.Fatalf("resource: %v", err)
	}
	if res.GoogleCalendarID != "booth@gmail.com" || res.GoogleAccount != "booth@gmail.com" {
		t.Errorf("moved mapping = (%q, %q), want booth calendar", res.GoogleCalendarID, res.GoogleAccount)
	}
}

// readingCalendar adds GetEvent to the fakeCalendar so the worker can notice
// that the owner deleted or moved an app-mirrored event in Google Calendar.
type readingCalendar struct {
	*fakeCalendar
	states map[string]EventState
	errs   map[string]error
}

func (r *readingCalendar) GetEvent(_ context.Context, calendarID, eventID string) (EventState, error) {
	key := calendarID + "/" + eventID
	if err, ok := r.errs[key]; ok {
		return EventState{}, err
	}
	if st, ok := r.states[key]; ok {
		return st, nil
	}
	return EventState{}, ErrEventGone
}

func TestDeletingAMirroredEventInGoogleCancelsTheBooking(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()

	b, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 0), 2))
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if err := d.AttachEvent(ctx, b.ID, "photobox@group.calendar.google.com", "evt_1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	cal := &readingCalendar{
		fakeCalendar: &fakeCalendar{busy: map[string][]Busy{}},
		errs: map[string]error{
			"photobox@group.calendar.google.com/evt_1": ErrEventGone,
		},
	}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}

	got, err := d.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != "cancelled" || got.CancelledAt.IsZero() {
		t.Errorf("booking = (%q, %v), want cancelled with a time", got.Status, got.CancelledAt)
	}
	if got.GCalEventID != "" || got.GCalCalendarID != "" {
		t.Errorf("cancelled-from-google booking kept event refs (%q, %q)", got.GCalEventID, got.GCalCalendarID)
	}
	var slots int
	if err := db.QueryRow(`SELECT COUNT(*) FROM booking_slots WHERE booking_id = ?`, b.ID).Scan(&slots); err != nil {
		t.Fatal(err)
	}
	if slots != 0 {
		t.Errorf("booking still holds %d slot rows", slots)
	}
}

func TestMovingAMirroredEventInGoogleReschedulesTheBooking(t *testing.T) {
	d, db := newDesk(t)
	connect(t, db)
	ctx := context.Background()

	b, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 0), 2))
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if err := d.AttachEvent(ctx, b.ID, "photobox@group.calendar.google.com", "evt_1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	moved := wib(2026, 8, 12, 16, 0)
	cal := &readingCalendar{
		fakeCalendar: &fakeCalendar{busy: map[string][]Busy{}},
		states: map[string]EventState{
			"photobox@group.calendar.google.com/evt_1": {
				Status: "confirmed", StartsAt: moved, EndsAt: moved.Add(10 * time.Minute),
			},
		},
	}
	if err := newWorker(t, d, cal).Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}

	got, err := d.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.StartsAt.Equal(moved) {
		t.Errorf("start = %s, want %s", got.StartsAt, moved)
	}
	if got.GCalEventID != "evt_1" {
		t.Errorf("event id = %q, want the existing event kept", got.GCalEventID)
	}
	var atOld, atNew int
	if err := db.QueryRow(`SELECT COUNT(*) FROM booking_slots WHERE booking_id = ? AND starts_at = ?`,
		b.ID, wib(2026, 8, 12, 14, 0).Unix()).Scan(&atOld); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM booking_slots WHERE booking_id = ? AND starts_at = ?`,
		b.ID, moved.Unix()).Scan(&atNew); err != nil {
		t.Fatal(err)
	}
	if atOld != 0 || atNew != 1 {
		t.Errorf("slots old=%d new=%d, want 0 and 1", atOld, atNew)
	}
}

func TestCalendarDefaultPollIsOneMinute(t *testing.T) {
	if DefaultInterval != time.Minute {
		t.Errorf("DefaultInterval = %s, want 1m", DefaultInterval)
	}
}
