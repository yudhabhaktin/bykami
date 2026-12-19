package booking

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// TimelineBreak is a recurring in-day break (Dzuhur, Jumatan, Maghrib) placed
// on a particular local day, with the reason kept so the console can label it
// instead of drawing an unexplained gap.
type TimelineBreak struct {
	StartsAt time.Time
	EndsAt   time.Time
	Reason   string
}

// TimelineClosure is a one-off blackout touching a local day. ResourceID is
// empty when the whole studio is closed. The console clips and lays these out.
type TimelineClosure struct {
	ResourceID string
	StartsAt   time.Time
	EndsAt     time.Time
	Reason     string
}

// DayTimeline is what the operator's calendar draws behind its events: the
// opening window for the local weekday, recurring breaks, and one-off
// closures. Bookings and cached Google busy ranges are returned separately.
type DayTimeline struct {
	OpensAt  int // minutes past local midnight
	ClosesAt int
	Breaks   []TimelineBreak
	Closures []TimelineClosure
}

// DayTimeline reads the schedule layer for one local day. It does not decide
// whether a slot is free; that remains schedule's job. A missing weekday row
// falls back to the studio's long-standing 09:00–21:00 window, which is what a
// fresh database that has not been seeded yet used to show.
func (d *Desk) DayTimeline(ctx context.Context, day time.Time) (DayTimeline, error) {
	local := day.In(WIB)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, WIB)
	end := start.AddDate(0, 0, 1)
	out := DayTimeline{OpensAt: 540, ClosesAt: 1260}

	var opens, closes int
	err := d.db.QueryRowContext(ctx,
		`SELECT opens_at, closes_at FROM booking_hours WHERE weekday = ?`,
		int(start.Weekday())).Scan(&opens, &closes)
	switch {
	case err == nil:
		if opens >= 0 && closes > opens && closes <= 1440 {
			out.OpensAt, out.ClosesAt = opens, closes
		}
	case err == sql.ErrNoRows:
		// leave the default window
	default:
		return DayTimeline{}, fmt.Errorf("booking: timeline hours: %w", err)
	}

	breaks, err := d.breaks(ctx)
	if err != nil {
		return DayTimeline{}, err
	}
	for _, b := range breaks {
		if b.weekday != nil && *b.weekday != start.Weekday() {
			continue
		}
		from := start.Add(time.Duration(b.starts) * time.Minute)
		to := start.Add(time.Duration(b.ends) * time.Minute)
		if to.After(from) {
			out.Breaks = append(out.Breaks, TimelineBreak{StartsAt: from, EndsAt: to, Reason: b.reason})
		}
	}

	rows, err := d.db.QueryContext(ctx,
		`SELECT resource_id, starts_at, ends_at, COALESCE(reason, '')
		 FROM booking_blackouts
		 WHERE starts_at < ? AND ends_at > ?
		 ORDER BY starts_at, id`, end.Unix(), start.Unix())
	if err != nil {
		return DayTimeline{}, fmt.Errorf("booking: timeline closures: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var resource sql.NullString
		var from, to int64
		var reason string
		if err := rows.Scan(&resource, &from, &to, &reason); err != nil {
			return DayTimeline{}, fmt.Errorf("booking: timeline closures: %w", err)
		}
		if to <= from {
			continue
		}
		rid := ""
		if resource.Valid {
			rid = resource.String
		}
		out.Closures = append(out.Closures, TimelineClosure{
			ResourceID: rid,
			StartsAt:   time.Unix(from, 0).UTC(),
			EndsAt:     time.Unix(to, 0).UTC(),
			Reason:     reason,
		})
	}
	if err := rows.Err(); err != nil {
		return DayTimeline{}, fmt.Errorf("booking: timeline closures: %w", err)
	}
	return out, nil
}

// CalendarBusyRange is one cached owner-calendar busy range (FreeBusy) for a
// room. Only the window is known; Google does not supply event titles here, so
// the console must not invent any.
type CalendarBusyRange struct {
	ResourceID string
	StartsAt   time.Time
	EndsAt     time.Time
}

// BusyRanges lists cached Google busy ranges overlapping a local window.
func (d *Desk) BusyRanges(ctx context.Context, from, to time.Time) ([]CalendarBusyRange, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT resource_id, starts_at, ends_at
		 FROM booking_calendar_busy
		 WHERE ends_at > ? AND starts_at < ?
		 ORDER BY resource_id, starts_at`, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("booking: calendar busy ranges: %w", err)
	}
	defer rows.Close()

	var out []CalendarBusyRange
	for rows.Next() {
		var r CalendarBusyRange
		var a, b int64
		if err := rows.Scan(&r.ResourceID, &a, &b); err != nil {
			return nil, fmt.Errorf("booking: calendar busy ranges: %w", err)
		}
		if b <= a {
			continue
		}
		r.StartsAt = time.Unix(a, 0).UTC()
		r.EndsAt = time.Unix(b, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
