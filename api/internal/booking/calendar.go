package booking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Busy is a range the owner's calendar says a resource is unavailable.
type Busy struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// Sync is what the last calendar poll managed, per resource.
type Sync struct {
	ResourceID string
	CalendarID string
	FetchedAt  time.Time
	Error      string
}

// Resources lists what exists, connected calendar or not. The calendar worker
// polls from this; the console reads it to show what is connected.
func (d *Desk) Resources(ctx context.Context) ([]Resource, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, name, google_calendar_id, google_account,COALESCE(outlet_id,'') FROM booking_resources
		 WHERE active = 1 ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("booking: resources: %w", err)
	}
	defer rows.Close()

	out := make([]Resource, 0, 8)
	for rows.Next() {
		var r Resource
		if err := rows.Scan(&r.ID, &r.Name, &r.GoogleCalendarID, &r.GoogleAccount, &r.OutletID); err != nil {
			return nil, fmt.Errorf("booking: resources: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CalendarResources lists the active resources that actually have an online
// bookable package. Fotografer is chat-only: it has no time slots, so polling a
// Google calendar for it would invent busy ranges for times it never sells, and
// requiring a calendar for it would leave the console's readiness checklist
// permanently unfinished. The resource list, calendar worker, settings checklist,
// health table and Google mapping all share this boundary.
func (d *Desk) CalendarResources(ctx context.Context) ([]Resource, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT r.id, r.name, r.google_calendar_id, r.google_account,COALESCE(outlet_id,'') FROM booking_resources r
		 WHERE r.active = 1
		   AND EXISTS (
		     SELECT 1 FROM booking_services s
		     WHERE s.resource_id = r.id AND s.active = 1 AND s.booking_mode = 'web'
		   )
		 ORDER BY r.id`)
	if err != nil {
		return nil, fmt.Errorf("booking: calendar resources: %w", err)
	}
	defer rows.Close()

	out := make([]Resource, 0, 8)
	for rows.Next() {
		var r Resource
		if err := rows.Scan(&r.ID, &r.Name, &r.GoogleCalendarID, &r.GoogleAccount, &r.OutletID); err != nil {
			return nil, fmt.Errorf("booking: calendar resources: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IsCalendarResource reports whether one resource accepts calendar sync.
func (d *Desk) IsCalendarResource(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := d.db.QueryRowContext(ctx,
		`SELECT EXISTS (
		   SELECT 1 FROM booking_resources r
		   WHERE r.id = ? AND r.active = 1
		     AND EXISTS (
		       SELECT 1 FROM booking_services s
		       WHERE s.resource_id = r.id AND s.active = 1 AND s.booking_mode = 'web'
		     )
		 )`, id).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("booking: calendar resource: %w", err)
	}
	return ok, nil
}

// MirroredEventIDs lists the event ids that this app wrote into one calendar.
// The worker subtracts them from listed calendar events so shared account
// calendars do not turn one room's booking into busy time for its siblings.
// Cancelled rows keep their event id until withdrawal deletes it; those events
// are about to disappear and must not block anything while they wait.
func (d *Desk) MirroredEventIDs(ctx context.Context, calendarID string) (map[string]bool, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT gcal_event_id FROM bookings
		 WHERE gcal_event_id IS NOT NULL AND gcal_event_id <> ''
		   AND gcal_calendar_id = ?`, calendarID)
	if err != nil {
		return nil, fmt.Errorf("booking: mirrored event ids: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("booking: mirrored event ids: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ReplaceBusy swaps in a fresh set of busy ranges for one resource.
//
// Wholesale rather than incremental, in one transaction. A range the owner
// deleted from their calendar has no tombstone to sync, so the only way to stop
// blocking it is to stop holding it — and doing that as delete-then-insert
// inside a transaction means availability never observes a resource with no
// busy ranges at all, which would briefly offer times that are taken.
func (d *Desk) ReplaceBusy(ctx context.Context, resourceID string, from, to time.Time, busy []Busy) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM booking_calendar_busy WHERE resource_id = ?`, resourceID); err != nil {
		return fmt.Errorf("booking: clear busy: %w", err)
	}
	for _, b := range busy {
		// A zero-length or backwards range is not worth a constraint violation;
		// Google emits neither, but a calendar API is not a thing to be trusting
		// about and one bad range must not discard a good poll.
		if !b.EndsAt.After(b.StartsAt) {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO booking_calendar_busy (resource_id, starts_at, ends_at) VALUES (?, ?, ?)`,
			resourceID, b.StartsAt.Unix(), b.EndsAt.Unix()); err != nil {
			return fmt.Errorf("booking: store busy: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO booking_calendar_sync (resource_id, fetched_at, window_from, window_to, error)
		 VALUES (?, ?, ?, ?, '')
		 ON CONFLICT (resource_id) DO UPDATE SET
		   fetched_at = excluded.fetched_at,
		   window_from = excluded.window_from,
		   window_to = excluded.window_to,
		   error = ''`,
		resourceID, d.now().UTC().Unix(), from.Unix(), to.Unix()); err != nil {
		return fmt.Errorf("booking: record sync: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// RecordSyncFailure notes that a poll failed, leaving the cached ranges alone.
//
// The cache is not cleared, which is the entire point of it being a cache: the
// ranges are the best answer available and stay in service until a poll replaces
// them. What changes is that an operator can now see the failure, instead of
// inferring it from a calendar that stopped changing.
func (d *Desk) RecordSyncFailure(ctx context.Context, resourceID, message string) error {
	if _, err := d.db.ExecContext(ctx,
		`INSERT INTO booking_calendar_sync (resource_id, error) VALUES (?, ?)
		 ON CONFLICT (resource_id) DO UPDATE SET error = excluded.error`,
		resourceID, message); err != nil {
		return fmt.Errorf("booking: record sync failure: %w", err)
	}
	return nil
}

// SyncState reports what each resource's calendar last did.
func (d *Desk) SyncState(ctx context.Context) ([]Sync, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT r.id, r.google_calendar_id,
		        COALESCE(s.fetched_at, 0), COALESCE(s.error, '')
		 FROM booking_resources r
		 LEFT JOIN booking_calendar_sync s ON s.resource_id = r.id
		 WHERE r.active = 1
		   AND EXISTS (
		     SELECT 1 FROM booking_services sv
		     WHERE sv.resource_id = r.id AND sv.active = 1 AND sv.booking_mode = 'web'
		   )
		 ORDER BY r.id`)
	if err != nil {
		return nil, fmt.Errorf("booking: sync state: %w", err)
	}
	defer rows.Close()

	out := make([]Sync, 0, 8)
	for rows.Next() {
		var s Sync
		var ts int64
		if err := rows.Scan(&s.ResourceID, &s.CalendarID, &ts, &s.Error); err != nil {
			return nil, fmt.Errorf("booking: sync state: %w", err)
		}
		if ts > 0 {
			s.FetchedAt = time.Unix(ts, 0).UTC()
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Unmirrored lists confirmed bookings that are not in the owner's calendar yet.
//
// This is the retry queue, and it is a query rather than a table because the
// condition already exists in the data: a confirmed booking with no event id has
// not been mirrored. A separate queue would be a second copy of that fact, free
// to disagree with it.
//
// Past bookings are skipped. An event written into last Tuesday helps nobody, and
// retrying it forever is a worker that never drains.
func (d *Desk) Unmirrored(ctx context.Context, limit int) ([]Booking, error) {
	rows, err := d.db.QueryContext(ctx,
		selectBooking+` WHERE b.status = 'confirmed'
		   AND b.starts_at > ?
		   AND (
		     b.gcal_event_id IS NULL OR b.gcal_event_id = ''
		     OR (COALESCE((SELECT r.google_calendar_id FROM booking_resources r WHERE r.id = b.resource_id), '') <> ''
		         AND b.gcal_calendar_id <> ''
		         AND b.gcal_calendar_id <> COALESCE(
		           (SELECT r.google_calendar_id FROM booking_resources r WHERE r.id = b.resource_id), ''))
		   )
		 ORDER BY b.starts_at LIMIT ?`,
		d.now().UTC().Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("booking: unmirrored: %w", err)
	}
	defer rows.Close()

	out := make([]Booking, 0, limit)
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AttachEvent records that a booking now exists in the owner's calendar, and
// on which calendar. The calendar id is what makes a later room re-pointing and
// cancellation safe.
func (d *Desk) AttachEvent(ctx context.Context, bookingID, calendarID, eventID string) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE bookings SET gcal_event_id = ?, gcal_calendar_id = ? WHERE id = ?`,
		eventID, calendarID, bookingID); err != nil {
		return fmt.Errorf("booking: attach event: %w", err)
	}
	return nil
}

// UpcomingMirrored lists confirmed future bookings that carry a calendar event,
// for the worker's reconciliation of admin-side deletions and moves.
func (d *Desk) UpcomingMirrored(ctx context.Context, limit int) ([]Booking, error) {
	rows, err := d.db.QueryContext(ctx,
		selectBooking+` WHERE b.status = 'confirmed'
		   AND b.gcal_event_id IS NOT NULL AND b.gcal_event_id <> ''
		   AND b.starts_at > ?
		 ORDER BY b.starts_at LIMIT ?`,
		d.now().UTC().Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("booking: upcoming mirrored: %w", err)
	}
	defer rows.Close()

	out := make([]Booking, 0, limit)
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Cancelled lists bookings that were cancelled but whose calendar event is still
// standing, so the worker can take it back out. The event id is cleared by
// ForgetEvent once it is gone.
func (d *Desk) Cancelled(ctx context.Context, limit int) ([]Booking, error) {
	rows, err := d.db.QueryContext(ctx,
		selectBooking+` WHERE status = 'cancelled'
		   AND gcal_event_id IS NOT NULL
		 ORDER BY cancelled_at LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("booking: cancelled: %w", err)
	}
	defer rows.Close()

	out := make([]Booking, 0, limit)
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ForgetEvent drops the link to a calendar event that no longer exists.
func (d *Desk) ForgetEvent(ctx context.Context, bookingID string) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE bookings SET gcal_event_id = NULL, gcal_calendar_id = '' WHERE id = ?`, bookingID); err != nil {
		return fmt.Errorf("booking: forget event: %w", err)
	}
	return nil
}

// SetCalendar points a resource at a Google Calendar, or at nothing, without
// changing which Google account manages the room. Kept for tests and internal
// migrations; the console's settings flow uses SetGoogleCalendar.
//
// The id is only shape-checked here. Whether it exists and whether it has been
// shared with the service account are questions only Google can answer, and it
// answers them on the next poll. Multiple rooms may share one calendar: the
// studio deliberately runs two account calendars, one for the booth rooms and
// one for the studio rooms.
func (d *Desk) SetCalendar(ctx context.Context, resourceID, calendarID string) error {
	return d.setCalendar(ctx, resourceID, calendarID, "")
}

// SetGoogleCalendar binds a room to a Google account's shared calendar from the
// console's Google connect flow. The account is recorded as the manager; moving
// a room to another account is allowed (the worker moves its future mirrored
// events), and several rooms on one account point at the same calendar id.
func (d *Desk) SetGoogleCalendar(ctx context.Context, resourceID, calendarID, account string) error {
	account = strings.TrimSpace(account)
	if calendarID != "" && account == "" {
		return fmt.Errorf("booking: set google calendar: account is required")
	}
	return d.setCalendar(ctx, resourceID, calendarID, account)
}

func (d *Desk) setCalendar(ctx context.Context, resourceID, calendarID, account string) error {
	calendarID = strings.TrimSpace(calendarID)

	ok, err := d.IsCalendarResource(ctx, resourceID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotCalendarResource, resourceID)
	}

	// A calendar id is an email address or the `…@group.calendar.google.com` form
	// of one. Rejecting a value with no "@" catches the mistake somebody actually
	// makes — pasting the calendar's *name*, or the URL from the browser bar —
	// where the symptom would otherwise be a sync that fails for a week.
	if calendarID != "" && !strings.Contains(calendarID, "@") {
		return fmt.Errorf("%w: %q — a calendar id looks like an address, "+
			"e.g. abc123@group.calendar.google.com", ErrBadCalendarID, calendarID)
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM booking_resources WHERE id = ?`, resourceID,
	).Scan(&exists); err != nil {
		return fmt.Errorf("booking: read resource: %w", err)
	}
	if exists == 0 {
		return fmt.Errorf("booking: no resource %q", resourceID)
	}

	if account != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE booking_resources SET google_calendar_id = ?, google_account = ? WHERE id = ?`,
			calendarID, account, resourceID); err != nil {
			return fmt.Errorf("booking: set calendar: %w", err)
		}
	} else {
		res, err := tx.ExecContext(ctx,
			`UPDATE booking_resources SET google_calendar_id = ? WHERE id = ?`,
			calendarID, resourceID)
		if err != nil {
			return fmt.Errorf("booking: set calendar: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("booking: set calendar: %w", err)
		} else if n == 0 {
			return fmt.Errorf("booking: no resource %q", resourceID)
		}
	}

	// The cached ranges belong to the old calendar and say nothing about the new
	// one. Left in place they would block times the new calendar has free, and a
	// detached resource would stay blocked by a calendar nobody is reading — so
	// the sync row is reset and the next poll repopulates from scratch.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM booking_calendar_busy WHERE resource_id = ?`, resourceID); err != nil {
		return fmt.Errorf("booking: clear busy: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM booking_calendar_sync WHERE resource_id = ?`, resourceID); err != nil {
		return fmt.Errorf("booking: clear sync: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	d.notifyChange()
	return nil
}

// Resource reads one by id, for the worker that needs its calendar.
func (d *Desk) Resource(ctx context.Context, id string) (Resource, error) {
	var r Resource
	err := d.db.QueryRowContext(ctx,
		`SELECT id, name, google_calendar_id, google_account,COALESCE(outlet_id,'') FROM booking_resources WHERE id = ?`, id,
	).Scan(&r.ID, &r.Name, &r.GoogleCalendarID, &r.GoogleAccount, &r.OutletID)
	if errors.Is(err, sql.ErrNoRows) {
		return Resource{}, fmt.Errorf("booking: no resource %q", id)
	}
	if err != nil {
		return Resource{}, fmt.Errorf("booking: resource: %w", err)
	}
	return r, nil
}

// Blackout closes a range, for the operator's console.
func (d *Desk) Blackout(ctx context.Context, resourceID string, from, to time.Time, reason string) error {
	if !to.After(from) {
		return fmt.Errorf("booking: blackout ends before it starts")
	}
	if _, err := d.db.ExecContext(ctx,
		`INSERT INTO booking_blackouts (id, resource_id, starts_at, ends_at, reason, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		newID(), nullIfEmpty(resourceID), from.Unix(), to.Unix(), reason,
		d.now().UTC().Unix()); err != nil {
		return fmt.Errorf("booking: blackout: %w", err)
	}
	return nil
}

// SetResourceOutlets replaces one outlet's room selection. Checking a room
// moves it from its old outlet. A stale selection rolls back the whole edit.
func (d *Desk) SetResourceOutlets(ctx context.Context, outletID string, ids []string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var found bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM outlets WHERE id=?)", outletID).Scan(&found); err != nil {
		return err
	}
	if !found {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, "UPDATE booking_resources SET outlet_id=NULL WHERE outlet_id=?", outletID); err != nil {
		return err
	}
	for _, id := range ids {
		res, err := tx.ExecContext(ctx, "UPDATE booking_resources SET outlet_id=? WHERE id=? AND active=1", outletID, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return sql.ErrNoRows
		}
	}
	return tx.Commit()
}
