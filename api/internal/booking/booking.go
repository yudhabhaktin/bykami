// Package booking sells slots at the studio.
//
// It replaces two YouCanBook.me calendars. The shape of what it offers was taken
// from those pages rather than invented: a 30-minute grid from 09:00 to 21:00
// every day, sessions of 10 to 40 minutes inside it, a break for Dzuhur that
// moves to 11:30 on Friday, and a break for Maghrib at 17:30 that does not move.
//
// Two decisions carry the package.
//
// A booking is confirmed the instant it is written, and payment is not part of
// it. The studio's own tagline is BOOKING TANPA DP and the architecture record
// keeps it: with optional prepay there is no slot to hold while a customer
// scans a QR, no timeout racing a webhook, and no reconciliation — which is
// where self-built booking systems keep their worst bugs.
//
// Double booking is prevented by the database and not by this code. Availability
// is read, shown to a customer, and acted on seconds or minutes later, so any
// check performed here is a statement about the past. booking_slots holds one
// row per half hour a session occupies with a primary key on
// (resource_id, starts_at), inserted in the booking's own transaction, so the
// second of two simultaneous requests for one room loses on a constraint rather
// than on timing. Everything this package checks before inserting exists to
// produce a good error message, not to deliver the guarantee.
package booking

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// WIB is the only timezone the studio operates in. Opening hours and breaks are
// stored as minutes past local midnight, and local means this — a server that
// reasons about 09:00 in UTC opens the studio at four in the afternoon.
var WIB = time.FixedZone("WIB", 7*60*60)

// slotMinutes is the granularity a customer chooses a time on, and the unit
// booking_slots reserves.
//
// Thirty because that is the grid the studio already sold on and the interval
// its customers are used to seeing, not because any session is that long — a
// photobox session is ten minutes. Sessions shorter than the grid still take a
// whole slot, which is what the old booking pages did and what makes the room
// ready for the next group.
const slotMinutes = 30

const (
	defaultNotice = 30 * time.Minute
	defaultWindow = 31 * 24 * time.Hour
)

var (
	// ErrNoService means the service id is not one this studio sells, or has been
	// deactivated since the page was loaded.
	ErrNoService = errors.New("booking: no such service")
	// ErrChatOnly means the package is agreed over WhatsApp and has no slots to
	// offer. Returned by both Availability and Book rather than only by the page,
	// because the page is not the only thing that can post to the API.
	ErrChatOnly = errors.New("booking: that package is arranged by chat")
	// ErrNoBooking means no booking has that id, or the phone number given does
	// not match the one that made it.
	ErrNoBooking = errors.New("booking: no such booking")
	// ErrSlotTaken means somebody else has the room. Returned when the database
	// refuses the write, which is the only authority on this.
	ErrSlotTaken = errors.New("booking: that time is already taken")
	// ErrNotBookable means the time is not one the studio offers at all: outside
	// opening hours, inside a break, or blacked out.
	ErrNotBookable = errors.New("booking: the studio is not open then")
	// ErrNotOnTheGrid means the start time is not a half-hour boundary. Rejected
	// rather than rounded, because rounding a request silently books a customer
	// at a time they did not choose.
	ErrNotOnTheGrid = errors.New("booking: start time is not on the half hour")
	// ErrTooSoon means the slot is inside the minimum notice, including any slot
	// already in the past.
	ErrTooSoon = errors.New("booking: that time is too soon")
	// ErrTooFar means the slot is past the end of the booking window.
	ErrTooFar = errors.New("booking: that time is too far ahead")
	// ErrHeadcount means the group does not fit the package it was booked on.
	ErrHeadcount = errors.New("booking: that package is not for that many people")
	// ErrBackdropRequired means the package offers a choice of wall and the
	// request made none. Refused rather than defaulted to the first one: a
	// background nobody picked is one the operator hangs and the customer did not
	// ask for, which is the failure this whole feature exists to stop.
	ErrBackdropRequired = errors.New("booking: that package needs a background chosen")
	// ErrBackdropUnknown means the wall is not one this package is shot against —
	// including the case of naming one at all for a package that offers none.
	ErrBackdropUnknown = errors.New("booking: that background is not offered with that package")
	// ErrBadCalendarID means the value is not the shape of a Google Calendar id.
	ErrBadCalendarID = errors.New("booking: not a calendar id")
	// ErrNotCalendarResource means the resource has no online-bookable service, so
	// it has no calendar to poll or share. Chat-only rows (Fotografer) are agreed
	// over WhatsApp and must stay out of the calendar checklist and mapping flow.
	ErrNotCalendarResource = errors.New("booking: resource has no online booking calendar")
	// ErrNotReschedulable means a Google-side move cannot be applied without
	// breaking the booking grid or the room's open hours.
	ErrNotReschedulable = errors.New("booking: calendar move is not reschedulable")
)

// Resource is something that can be occupied at one instant — a photobox, a
// self-photo room, a photographer with a camera bag.
type Resource struct {
	OutletID         string
	ID               string
	Name             string
	GoogleCalendarID string
	// GoogleAccount is the owner account this room's calendar belongs to. Empty
	// on a fresh seed until the console's Google connect flow claims it.
	GoogleAccount string
}

// Service is one sellable session.
type Service struct {
	ID string
	// PackageID is the brand-level catalogue package this offer sells. Today
	// every package id equals the service id; keeping the two separate is what
	// lets a second outlet add another offer row for the same package later.
	PackageID    string
	GroupID      string
	ResourceID   string
	ResourceName string
	// Name and Description come from the catalogue package, not the legacy
	// booking_services columns (which stay in the table until the phase 2 drop).
	Name        string
	ServiceLine string
	Description string
	// PrintsIncluded is nil where the package promises no print count (the
	// videographer and studio photographer packages).
	PrintsIncluded *int

	PriceIDR int64
	// PricePerPerson says whether PriceIDR is per head or for the group. The
	// photobox and Pas Foto Formal are per head; everything else is not.
	PricePerPerson bool
	// PriceDisplay is "shown" or "quote". Quote is only legal for chat offers,
	// and its price is an internal reference that is never published.
	PriceDisplay string
	// PriceStatus is derived from catalog_changes and price_display:
	// verified/unverified for shown prices, quote for quote rows.
	PriceStatus string

	DurationMinutes int
	BufferMinutes   int
	HeadcountMin    int
	HeadcountMax    int
	OrderIndex      int
	Active          bool

	// BookingMode is ModeWeb or ModeChat. See ErrChatOnly.
	BookingMode string

	// Backdrops is the walls this package may be shot against, in the order the
	// package presents them. Empty means the question does not arise — a photobox
	// booth's backdrop is built into the booth — and a customer is then asked
	// nothing rather than being shown a picker with one entry.
	Backdrops []Backdrop
}

// Backdrop is a wall a session can be shot against: a paper roll the operator
// hangs, or one of the patterned walls the motif room is dressed in.
type Backdrop struct {
	ID   string
	Name string
}

// How a package is sold. A photographer session is quoted rather than booked, so
// it is listed and priced but offers no slots — see 0007_chat_only_services.
const (
	ModeWeb  = "web"
	ModeChat = "chat"
)

// span is how long the room is unavailable for: the session plus its changeover,
// rounded up to the grid. A ten-minute session with no buffer still costs a slot.
func (s Service) span() time.Duration {
	total := s.DurationMinutes + s.BufferMinutes
	slots := (total + slotMinutes - 1) / slotMinutes
	if slots < 1 {
		slots = 1
	}
	return time.Duration(slots) * slotMinutes * time.Minute
}

// Slot is a time a customer may choose.
type Slot struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// Grid is what the booking page shows for a service range: starts that are
// free, and starts that would otherwise be on offer but are occupied by an
// existing confirmed booking on the same resource. Closed hours, breaks,
// blackouts and the owner's private calendar blocks are never listed as
// booked; they are simply absent.
type Grid struct {
	Free   []Slot
	Booked []Slot
}

// Booking is a confirmed session, or one that was cancelled.
type Booking struct {
	ID         string
	ResourceID string
	ServiceID  string
	// UserID is the customer's account when the phone number resolved to one.
	// Empty is normal: booking asks for no login.
	UserID string

	StartsAt  time.Time
	EndsAt    time.Time
	Headcount int
	// PriceIDR, PricePerPerson and TotalIDR are the snapshot agreed at booking
	// time. A later price edit changes the offer, never these rows.
	PriceIDR       int64
	PricePerPerson bool
	TotalIDR       int64

	Name  string
	Phone string
	Email string
	Notes string

	// BackdropID is the wall to hang before this session, and Backdrop is its
	// name. Both empty where the package offers no choice, which is most of the
	// catalogue and every booking taken before backdrops existed.
	//
	// The name is read through the join rather than copied onto the row, unlike
	// Name and Phone above: those record who turned up and must not change when a
	// customer corrects their spelling, whereas this records which roll to hang
	// and the roll is the same roll whatever it is called this month.
	BackdropID string
	Backdrop   string

	Status string
	// GCalEventID is empty until the booking has been mirrored into the owner's
	// Google Calendar. Empty is not a failed booking — see internal/gcal.
	GCalEventID string
	// GCalCalendarID is the calendar GCalEventID lives in. It lets a room be
	// re-pointed to a dedicated calendar without orphaning the old event, and a
	// cancellation delete from the calendar that actually holds the event.
	GCalCalendarID string

	CreatedAt   time.Time
	CancelledAt time.Time
}

// Request is what a customer submitted. Phone must already be E.164 —
// internal/phone owns that, and two spellings of one number are two customers.
type Request struct {
	ServiceID string
	StartsAt  time.Time
	Headcount int
	Name      string
	Phone     string
	Email     string
	Notes     string
	UserID    string
	// BackdropID is required when the package offers a choice and refused when it
	// does not. See ErrBackdropRequired and ErrBackdropUnknown.
	BackdropID string
}

// Desk is the booking desk: what is free, and who has what.
type Desk struct {
	db *sql.DB
	// onChange is called outside the transaction after a booking or calendar
	// change commits, so the sync worker can be nudged without the HTTP handlers
	// knowing that a worker exists. Nil in tests and when no calendar is set up.
	onChangeMu sync.RWMutex
	onChange   func()
	// Injected so tests can sit at a fixed instant. Availability is defined
	// relative to now, so a test that used the real clock would pass in the
	// morning and fail after nine at night.
	now func() time.Time
	// notice is how far ahead of now the first bookable slot is.
	notice time.Duration
	// window is how far ahead the calendar is open at all.
	window time.Duration
}

// New builds a desk. A zero window takes the default, following the same
// convention as internal/instagram: a caller that has nothing to say about a
// knob should not have to know its value.
func New(db *sql.DB, window time.Duration) *Desk {
	if window <= 0 {
		window = defaultWindow
	}
	return &Desk{db: db, now: time.Now, notice: defaultNotice, window: window}
}

// SetOnChange registers a callback invoked after a booking or mapping change
// commits. It must be cheap and non-blocking: the worker's Nudge is both.
func (d *Desk) SetOnChange(fn func()) {
	d.onChangeMu.Lock()
	d.onChange = fn
	d.onChangeMu.Unlock()
}

func (d *Desk) notifyChange() {
	d.onChangeMu.RLock()
	fn := d.onChange
	d.onChangeMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Services lists what is on sale, grouped by resource and in display order.
func (d *Desk) Services(ctx context.Context) ([]Service, error) {
	out, err := d.serviceRows(ctx)
	if err != nil {
		return nil, err
	}

	// After serviceRows has returned, and deliberately not inside its loop. The
	// pool is capped at one connection — see store.Open — so a query issued while
	// another statement's rows are still open waits for a connection that only
	// closing those rows can free.
	//
	// One query for the whole catalogue rather than one per package: the list is
	// a dozen rows and the join is a dozen more, the page reads it on every visit,
	// and a query per service is the shape that gets slow quietly.
	walls, err := d.backdrops(ctx, "")
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Backdrops = walls[out[i].ID]
	}
	return out, nil
}

func (d *Desk) serviceRows(ctx context.Context) ([]Service, error) {
	rows, err := d.db.QueryContext(ctx,
		serviceSelect+`
		 JOIN booking_resources r ON r.id = s.resource_id
		 WHERE s.active = 1 AND r.active = 1
		 ORDER BY COALESCE(pg.order_index, g.order_index),
		          CASE WHEN pg.id IS NULL THEN 0 ELSE 1 END,
		          g.order_index, p.order_index, p.id, s.id`)
	if err != nil {
		return nil, fmt.Errorf("booking: services: %w", err)
	}
	defer rows.Close()

	out := make([]Service, 0, 16)
	for rows.Next() {
		s, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// backdrops reads what each package may be shot against. An empty serviceID asks
// about the whole catalogue.
//
// Withdrawn walls are filtered here rather than deleted, so a package stops
// offering one the moment it is deactivated while the bookings that already
// chose it still read back a name.
func (d *Desk) backdrops(ctx context.Context, serviceID string) (map[string][]Backdrop, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT sb.service_id, k.id, k.name
		 FROM booking_service_backdrops sb
		 JOIN booking_backdrops k ON k.id = sb.backdrop_id
		 WHERE k.active = 1 AND (? = '' OR sb.service_id = ?)
		 ORDER BY sb.service_id, sb.order_index, k.id`, serviceID, serviceID)
	if err != nil {
		return nil, fmt.Errorf("booking: backdrops: %w", err)
	}
	defer rows.Close()

	out := make(map[string][]Backdrop, 16)
	for rows.Next() {
		var service string
		var b Backdrop
		if err := rows.Scan(&service, &b.ID, &b.Name); err != nil {
			return nil, fmt.Errorf("booking: backdrops: %w", err)
		}
		out[service] = append(out[service], b)
	}
	return out, rows.Err()
}

// Service reads one, whether or not it is still on sale — a booking made
// yesterday has to stay readable after the package is withdrawn.
func (d *Desk) Service(ctx context.Context, id string) (Service, error) {
	row := d.db.QueryRowContext(ctx,
		serviceSelect+` WHERE s.id = ?`, id)
	s, err := scanService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Service{}, ErrNoService
	}
	if err != nil {
		return Service{}, err
	}

	walls, err := d.backdrops(ctx, id)
	if err != nil {
		return Service{}, err
	}
	s.Backdrops = walls[id]
	return s, nil
}

// Book writes a confirmed booking, or explains why it could not.
//
// The order is deliberate: everything cheap and knowable is checked first so the
// customer gets a specific message, then the insert runs and the database has
// the final word on whether the room was free. A caller must treat ErrSlotTaken
// as ordinary — it is what losing a race looks like, and on a Saturday evening it
// will happen.
func (d *Desk) Book(ctx context.Context, req Request) (Booking, error) {
	svc, err := d.Service(ctx, req.ServiceID)
	if err != nil {
		return Booking{}, err
	}
	// Before anything else is checked, because a chat package has no slot to
	// take and no agreed price to take it against.
	if svc.BookingMode == ModeChat {
		return Booking{}, fmt.Errorf("%w: %s", ErrChatOnly, svc.Name)
	}

	start := req.StartsAt.UTC().Truncate(time.Second)
	if start.Truncate(slotMinutes*time.Minute) != start {
		return Booking{}, ErrNotOnTheGrid
	}
	if req.Headcount < svc.HeadcountMin || req.Headcount > svc.HeadcountMax {
		return Booking{}, fmt.Errorf("%w: %s takes %d–%d",
			ErrHeadcount, svc.Name, svc.HeadcountMin, svc.HeadcountMax)
	}

	now := d.now().UTC()
	if start.Before(now.Add(d.notice)) {
		return Booking{}, ErrTooSoon
	}
	if start.After(now.Add(d.window)) {
		return Booking{}, ErrTooFar
	}

	// Checked here rather than trusted from the client for the same reason the
	// schedule is: the request names a wall, and a stale page still offering a
	// backdrop the studio has withdrawn would otherwise book a session against
	// paper that is no longer in the building.
	backdrop, err := chooseBackdrop(svc, req.BackdropID)
	if err != nil {
		return Booking{}, err
	}

	span := svc.span()
	points := gridPoints(start, span)

	// Opening hours, breaks and blackouts are read here rather than trusted from
	// the client, because the request carries a time and nothing else — a stale
	// page, or a crafted POST, would otherwise book the studio at four in the
	// morning.
	sched, err := d.schedule(ctx, svc.ResourceID, start, start.Add(span))
	if err != nil {
		return Booking{}, err
	}
	if !sched.open(start, span) {
		return Booking{}, ErrNotBookable
	}
	for _, p := range points {
		if sched.blocked[p.Unix()] {
			return Booking{}, ErrSlotTaken
		}
	}

	b := Booking{
		ID:         newID(),
		ResourceID: svc.ResourceID,
		ServiceID:  svc.ID,
		UserID:     req.UserID,
		StartsAt:   start,
		// The session, not the slot. What the customer is told they have, which
		// for a photobox is ten minutes of a thirty-minute reservation.
		EndsAt:     start.Add(time.Duration(svc.DurationMinutes) * time.Minute),
		Headcount:  req.Headcount,
		Name:       req.Name,
		Phone:      req.Phone,
		Email:      req.Email,
		Notes:      req.Notes,
		BackdropID: backdrop.ID,
		Backdrop:   backdrop.Name,
		Status:     "confirmed",
		CreatedAt:  now.Truncate(time.Second),
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return Booking{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	// Snapshot the price inside the same transaction as the booking row, so a
	// manager editing the price at the same instant cannot leave the booking
	// with one price and its snapshot with another.
	var unitPrice int64
	var pricePerPerson int
	if err := tx.QueryRowContext(ctx,
		`SELECT price_idr, price_per_person FROM booking_services WHERE id = ?`,
		svc.ID).Scan(&unitPrice, &pricePerPerson); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Booking{}, ErrNoService
		}
		return Booking{}, fmt.Errorf("booking: price snapshot: %w", err)
	}
	b.PriceIDR = unitPrice
	b.PricePerPerson = pricePerPerson != 0
	b.TotalIDR = unitPrice
	if b.PricePerPerson {
		b.TotalIDR = unitPrice * int64(b.Headcount)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO bookings
		   (id, resource_id, service_id, user_id, starts_at, ends_at, headcount,
		    name, phone, email, notes, backdrop_id, status, created_at,
		    price_idr, price_per_person, total_idr)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'confirmed', ?, ?, ?, ?)`,
		b.ID, b.ResourceID, b.ServiceID, nullIfEmpty(b.UserID),
		b.StartsAt.Unix(), b.EndsAt.Unix(), b.Headcount,
		b.Name, b.Phone, b.Email, b.Notes, nullIfEmpty(b.BackdropID),
		b.CreatedAt.Unix(), b.PriceIDR, pricePerPerson, b.TotalIDR); err != nil {
		return Booking{}, fmt.Errorf("booking: insert: %w", err)
	}

	// The reservation itself. Every half hour the session touches, in the same
	// transaction, so a collision on any one of them takes the whole booking
	// down rather than leaving a half-reserved session behind.
	for _, p := range points {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO booking_slots (resource_id, starts_at, booking_id) VALUES (?, ?, ?)`,
			b.ResourceID, p.Unix(), b.ID)
		if err != nil {
			if store.IsConstraint(err) {
				return Booking{}, ErrSlotTaken
			}
			return Booking{}, fmt.Errorf("booking: reserve: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		// SQLite reports a losing writer here as well as on the insert above,
		// depending on where the conflict was noticed.
		if store.IsConstraint(err) {
			return Booking{}, ErrSlotTaken
		}
		return Booking{}, fmt.Errorf("booking: commit: %w", err)
	}
	d.notifyChange()
	return b, nil
}

// Get reads a booking by id.
func (d *Desk) Get(ctx context.Context, id string) (Booking, error) {
	row := d.db.QueryRowContext(ctx, selectBooking+` WHERE b.id = ?`, id)
	b, err := scanBooking(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNoBooking
	}
	return b, err
}

// Cancel releases the room and keeps the record.
//
// The phone number is the credential, because it is the only thing the booking
// form collected and the customer has it in hand. Passing an empty phone is the
// operator path — the console has already authenticated whoever is asking.
func (d *Desk) Cancel(ctx context.Context, id, phone string) (Booking, error) {
	return d.cancel(ctx, id, phone, nil)
}

// CancelAtOutlets repeats the room check inside the cancellation transaction
// so a concurrent move or deactivation cannot authorize a stale request.
func (d *Desk) CancelAtOutlets(ctx context.Context, id string, outlets []string) (Booking, error) {
	if len(outlets) == 0 {
		return Booking{}, ErrNoBooking
	}
	return d.cancel(ctx, id, "", outlets)
}

func (d *Desk) cancel(ctx context.Context, id, phone string, outlets []string) (Booking, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return Booking{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	row := tx.QueryRowContext(ctx, selectBooking+` WHERE b.id = ?`, id)
	b, err := scanBooking(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNoBooking
	}
	if err != nil {
		return Booking{}, err
	}
	if outlets != nil {
		var outlet string
		err := tx.QueryRowContext(ctx, `SELECT outlet_id FROM booking_resources r WHERE id=? AND active=1 AND outlet_id IS NOT NULL
 AND EXISTS(SELECT 1 FROM booking_services WHERE resource_id=r.id AND active=1 AND booking_mode='web')`, b.ResourceID).Scan(&outlet)
		if errors.Is(err, sql.ErrNoRows) {
			return Booking{}, ErrNoBooking
		}
		if err != nil {
			return Booking{}, err
		}
		if !slices.Contains(outlets, outlet) {
			return Booking{}, ErrNoBooking
		}
	}
	// Wrong number reads as no such booking. Confirming that an id exists to
	// somebody who cannot produce its phone number turns a guessed id into a
	// disclosure that the studio has a customer.
	if phone != "" && b.Phone != phone {
		return Booking{}, ErrNoBooking
	}
	if b.Status == "cancelled" {
		return b, nil
	}

	at := d.now().UTC().Truncate(time.Second)
	if _, err := tx.ExecContext(ctx,
		`UPDATE bookings SET status = 'cancelled', cancelled_at = ? WHERE id = ?`,
		at.Unix(), id); err != nil {
		return Booking{}, fmt.Errorf("booking: cancel: %w", err)
	}
	// Frees the room. The booking row stays, so a dispute about a slot that was
	// taken and given back is still answerable.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM booking_slots WHERE booking_id = ?`, id); err != nil {
		return Booking{}, fmt.Errorf("booking: release: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Booking{}, fmt.Errorf("booking: commit: %w", err)
	}

	b.Status = "cancelled"
	b.CancelledAt = at
	d.notifyChange()
	return b, nil
}

// CancelFromGoogle cancels a booking whose mirrored event the owner deleted in
// Google Calendar. The calendar is the admin's working surface, so removing the
// event there is an intentional cancellation and must free the app slot.
//
// The event is already gone; clearing both calendar columns keeps the withdraw
// queue from trying to delete it again.
func (d *Desk) CancelFromGoogle(ctx context.Context, id string) (Booking, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return Booking{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	row := tx.QueryRowContext(ctx, selectBooking+` WHERE b.id = ?`, id)
	b, err := scanBooking(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNoBooking
	}
	if err != nil {
		return Booking{}, err
	}
	if b.Status == "cancelled" {
		return b, nil
	}

	at := d.now().UTC().Truncate(time.Second)
	if _, err := tx.ExecContext(ctx,
		`UPDATE bookings SET status = 'cancelled', cancelled_at = ?,
		        gcal_event_id = NULL, gcal_calendar_id = '' WHERE id = ?`,
		at.Unix(), id); err != nil {
		return Booking{}, fmt.Errorf("booking: cancel from google: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM booking_slots WHERE booking_id = ?`, id); err != nil {
		return Booking{}, fmt.Errorf("booking: release: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Booking{}, fmt.Errorf("booking: commit: %w", err)
	}
	b.Status = "cancelled"
	b.CancelledAt = at
	b.GCalEventID = ""
	b.GCalCalendarID = ""
	return b, nil
}

// RescheduleFromGoogle moves a confirmed booking to the new start time the
// owner dragged its Google Calendar event to. The session duration stays the
// booking's own — resizing an event is not a new package — and the move must
// land on the room's booking grid without colliding with another booking or a
// break, blackout or shared busy range.
func (d *Desk) RescheduleFromGoogle(ctx context.Context, id string, startsAt time.Time) (Booking, error) {
	b, err := d.Get(ctx, id)
	if err != nil {
		return Booking{}, err
	}
	if b.Status != "confirmed" {
		return Booking{}, fmt.Errorf("%w: booking is %s", ErrNotReschedulable, b.Status)
	}
	newStart := startsAt.UTC().Truncate(time.Second)
	if newStart.Equal(b.StartsAt.UTC().Truncate(time.Second)) {
		return b, nil
	}
	if newStart.Truncate(slotMinutes*time.Minute) != newStart {
		return Booking{}, fmt.Errorf("%w: %s is off the booking grid",
			ErrNotReschedulable, newStart.In(WIB).Format("15:04"))
	}
	if newStart.Before(d.now().UTC()) {
		return Booking{}, fmt.Errorf("%w: it would move into the past", ErrNotReschedulable)
	}

	svc, err := d.Service(ctx, b.ServiceID)
	if err != nil {
		return Booking{}, err
	}
	span := svc.span()
	newEnd := newStart.Add(b.EndsAt.Sub(b.StartsAt))
	points := gridPoints(newStart, span)

	// Closed ranges only: the booking's own old slots are expected to overlap a
	// nearby move and are removed inside the transaction below. A collision with
	// another booking is caught by the booking_slots unique key.
	sched, err := d.schedule(ctx, b.ResourceID, newStart, newStart.Add(span))
	if err != nil {
		return Booking{}, err
	}
	if !sched.open(newStart, span) {
		return Booking{}, fmt.Errorf("%w: outside the room's open hours", ErrNotReschedulable)
	}
	for _, p := range points {
		if sched.closed[p.Unix()] {
			return Booking{}, fmt.Errorf("%w: the new time is closed or blocked", ErrNotReschedulable)
		}
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return Booking{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM bookings WHERE id = ?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Booking{}, ErrNoBooking
		}
		return Booking{}, err
	}
	if status != "confirmed" {
		return Booking{}, fmt.Errorf("%w: booking is %s", ErrNotReschedulable, status)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM booking_slots WHERE booking_id = ?`, id); err != nil {
		return Booking{}, fmt.Errorf("booking: reschedule release: %w", err)
	}
	for _, p := range points {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO booking_slots (resource_id, starts_at, booking_id) VALUES (?, ?, ?)`,
			b.ResourceID, p.Unix(), id)
		if err != nil {
			if store.IsConstraint(err) {
				return Booking{}, fmt.Errorf("%w: the new time conflicts with another booking", ErrNotReschedulable)
			}
			return Booking{}, fmt.Errorf("booking: reschedule reserve: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE bookings SET starts_at = ?, ends_at = ? WHERE id = ? AND status = 'confirmed'`,
		newStart.Unix(), newEnd.Unix(), id); err != nil {
		return Booking{}, fmt.Errorf("booking: reschedule: %w", err)
	}
	if err := tx.Commit(); err != nil {
		if store.IsConstraint(err) {
			return Booking{}, fmt.Errorf("%w: the new time conflicts with another booking", ErrNotReschedulable)
		}
		return Booking{}, fmt.Errorf("booking: commit: %w", err)
	}
	b.StartsAt = newStart
	b.EndsAt = newEnd
	return b, nil
}

// Day lists every booking touching a local day, for the operator's console.
// Cancelled ones are included: an operator looking at a quiet afternoon needs to
// see that it was busy and emptied.
func (d *Desk) Day(ctx context.Context, day time.Time) ([]Booking, error) {
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, WIB)
	to := from.AddDate(0, 0, 1)

	rows, err := d.db.QueryContext(ctx,
		selectBooking+` WHERE b.starts_at >= ? AND b.starts_at < ? ORDER BY b.starts_at, b.id`,
		from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("booking: day: %w", err)
	}
	defer rows.Close()

	out := make([]Booking, 0, 32)
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ByPhone lists a customer's own bookings, newest first.
func (d *Desk) ByPhone(ctx context.Context, phone string, limit int) ([]Booking, error) {
	rows, err := d.db.QueryContext(ctx,
		selectBooking+` WHERE b.phone = ? ORDER BY b.starts_at DESC LIMIT ?`, phone, limit)
	if err != nil {
		return nil, fmt.Errorf("booking: by phone: %w", err)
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

// chooseBackdrop matches a requested wall against what the package offers.
//
// Three outcomes rather than two, because "you have to pick one" and "that is
// not one of them" are different mistakes and the customer can only fix the
// first. A package with nothing to offer refuses a request that names a wall
// anyway: it means the client is working from a catalogue this server does not
// recognise, and silently dropping the value would put a backdrop on the
// customer's screen that never reached the operator's.
func chooseBackdrop(svc Service, id string) (Backdrop, error) {
	if len(svc.Backdrops) == 0 {
		if id != "" {
			return Backdrop{}, fmt.Errorf("%w: %s", ErrBackdropUnknown, svc.Name)
		}
		return Backdrop{}, nil
	}
	if id == "" {
		return Backdrop{}, fmt.Errorf("%w: %s", ErrBackdropRequired, svc.Name)
	}
	for _, b := range svc.Backdrops {
		if b.ID == id {
			return b, nil
		}
	}
	return Backdrop{}, fmt.Errorf("%w: %s", ErrBackdropUnknown, svc.Name)
}

// The alias and the left join are what let a booking carry the name of its wall
// without a second round trip. Every column is qualified because `id`, `name`
// and `status` all exist on both sides of that join.
const selectBooking = `
	SELECT b.id, b.resource_id, b.service_id, COALESCE(b.user_id, ''),
	       b.starts_at, b.ends_at, b.headcount,
	       COALESCE(b.price_idr, 0), COALESCE(b.price_per_person, 0), COALESCE(b.total_idr, 0),
	       b.name, b.phone, b.email, b.notes,
	       COALESCE(b.backdrop_id, ''), COALESCE(k.name, ''),
	       b.status, COALESCE(b.gcal_event_id, ''), COALESCE(b.gcal_calendar_id, ''),
	       b.created_at, b.cancelled_at
	FROM bookings b
	LEFT JOIN booking_backdrops k ON k.id = b.backdrop_id`

// scanner is what Query rows and QueryRow both satisfy, so one scan helper
// serves the list and the single read.
type scanner interface{ Scan(dest ...any) error }

func scanBooking(s scanner) (Booking, error) {
	var b Booking
	var starts, ends, created int64
	var cancelled sql.NullInt64
	var perPerson int
	if err := s.Scan(&b.ID, &b.ResourceID, &b.ServiceID, &b.UserID,
		&starts, &ends, &b.Headcount,
		&b.PriceIDR, &perPerson, &b.TotalIDR,
		&b.Name, &b.Phone, &b.Email, &b.Notes,
		&b.BackdropID, &b.Backdrop,
		&b.Status, &b.GCalEventID, &b.GCalCalendarID,
		&created, &cancelled); err != nil {
		return Booking{}, err
	}
	b.StartsAt = time.Unix(starts, 0).UTC()
	b.EndsAt = time.Unix(ends, 0).UTC()
	b.CreatedAt = time.Unix(created, 0).UTC()
	if cancelled.Valid {
		b.CancelledAt = time.Unix(cancelled.Int64, 0).UTC()
	}
	b.PricePerPerson = perPerson != 0
	return b, nil
}

func scanService(s scanner) (Service, error) {
	var svc Service
	var perPerson, active int
	var prints sql.NullInt64
	if err := s.Scan(&svc.ID, &svc.PackageID, &svc.GroupID, &svc.ResourceID, &svc.ResourceName,
		&svc.Name, &svc.ServiceLine, &svc.Description, &prints,
		&svc.PriceIDR, &perPerson, &svc.PriceDisplay, &svc.PriceStatus,
		&svc.DurationMinutes, &svc.BufferMinutes,
		&svc.HeadcountMin, &svc.HeadcountMax, &svc.OrderIndex, &svc.BookingMode,
		&active); err != nil {
		return Service{}, err
	}
	svc.PricePerPerson = perPerson != 0
	if prints.Valid {
		n := int(prints.Int64)
		svc.PrintsIncluded = &n
	}
	svc.Active = active != 0
	return svc, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on any supported platform; if it does, the
		// process has no business minting identifiers.
		panic("booking: entropy unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}
