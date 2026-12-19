package admin

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// The operator's day. One screen, one date, and the things somebody standing at
// the studio actually does: see which rooms are booked, check whether each
// room's Google Calendar is syncing, and close time off.
//
// The default view is a server-rendered room-lane timeline (one lane per room,
// 09:00–21:00 WIB) with cached Google busy ranges, breaks and closures drawn
// honestly behind the app's confirmed bookings. It is not a month grid: the
// person reading this is between sessions and a month of half-hour slots on a
// 390px phone is a wall. At narrow widths the same data switches to a
// chronological all-room agenda; ?view=daftar keeps the original day table for
// details and cancellation. No JavaScript is involved; navigation is plain GET.

// bookingDay lists a day's bookings, and reports whether the calendars are
// syncing. The default view is the room-lane calendar; ?view=daftar keeps the
// original day table for quick cancellation and detail checks.
func (c *Console) bookingDay(w http.ResponseWriter, r *http.Request, op string) {
	rawDay := r.URL.Query().Get("day")
	if rawDay == "" {
		rawDay = r.URL.Query().Get("date")
	}
	day, err := parseDay(rawDay)
	if err != nil {
		c.backToBookings(w, r, time.Now().In(wib), "Tanggal tidak valid.")
		return
	}
	if day.IsZero() {
		day = time.Now().In(wib)
	}
	view := normalizeBookingView(r.URL.Query().Get("view"))
	now := time.Now().In(wib)
	local := day.In(wib)
	dayISO := local.Format("2006-01-02")

	_, canManage, _, _, _ := c.operator(r)
	p := page{
		Title:        "Booking",
		Operator:     op,
		CanManage:    canManage,
		CSRF:         csrfToken(r),
		Day:          local,
		DayISO:       dayISO,
		PrevDay:      local.AddDate(0, 0, -1).Format("2006-01-02"),
		NextDay:      local.AddDate(0, 0, 1).Format("2006-01-02"),
		View:         view,
		ViewCalendar: view == bookingViewCalendar,
		PrevURL:      bookingsURL(local.AddDate(0, 0, -1).Format("2006-01-02"), view),
		NextURL:      bookingsURL(local.AddDate(0, 0, 1).Format("2006-01-02"), view),
		TodayURL:     bookingsURL(now.Format("2006-01-02"), view),
		CalendarURL:  bookingsURL(dayISO, bookingViewCalendar),
		ListURL:      bookingsURL(dayISO, bookingViewList),
		RefreshURL:   bookingsURL(dayISO, view),
		Week:         buildWeek(local, view, now),
		UpdatedLabel: now.Format("15:04"),
	}
	if msg := r.URL.Query().Get("ok"); msg != "" {
		p.Notice = msg
	}
	if msg := r.URL.Query().Get("err"); msg != "" {
		p.Error = msg
	}

	list, err := c.booking.Day(r.Context(), local)
	if err != nil {
		c.log.Error("admin: list bookings", "err", err)
		p.Error = "Gagal memuat booking."
		c.render(w, r, http.StatusInternalServerError, "bookings.html", p)
		return
	}

	// The service name, not its id. An operator reading "self-midi" has to
	// translate; "MIDI" is what is written on the price list and said out loud.
	serviceByID := map[string]booking.Service{}
	services, err := c.booking.Services(r.Context())
	if err == nil {
		for _, s := range services {
			serviceByID[s.ID] = s
		}
	} else {
		c.log.Error("admin: bookings services", "err", err)
	}

	resources, err := c.booking.CalendarResources(r.Context())
	if err != nil {
		c.log.Error("admin: bookings resources", "err", err)
	}
	dayFrom := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, wib)
	sched, err := c.booking.DayTimeline(r.Context(), local)
	if err != nil {
		c.log.Error("admin: bookings timeline", "err", err)
		sched = booking.DayTimeline{OpensAt: calendarDefaultOpen, ClosesAt: calendarDefaultShut}
	}
	busy, err := c.booking.BusyRanges(r.Context(), dayFrom, dayFrom.AddDate(0, 0, 1))
	if err != nil {
		c.log.Error("admin: bookings busy", "err", err)
	}
	p.Calendar = buildCalendarDay(local, now, resources, serviceByID, list, sched, busy)

	// The list view keeps the original day table; swap service ids for the
	// names printed on the price list after the calendar has read the services.
	for i := range list {
		if svc, ok := serviceByID[list[i].ServiceID]; ok {
			list[i].ServiceID = svc.Name
		}
	}
	p.Bookings = list

	// Surfaced on the page an operator opens daily rather than hidden in a log,
	// because the failure it reports is silent by design: a calendar that stopped
	// syncing leaves the booth selling slots the owner has blocked, and the only
	// symptom is a double booking weeks later.
	resourceNames := make(map[string]string, len(resources))
	for _, res := range resources {
		resourceNames[res.ID] = res.Name
	}
	if state, err := c.booking.SyncState(r.Context()); err == nil {
		for _, s := range state {
			row := calendarRow{Resource: s.ResourceID, Name: resourceNames[s.ResourceID], Calendar: s.CalendarID, Error: s.Error}
			if row.Name == "" {
				row.Name = s.ResourceID
			}
			if !s.FetchedAt.IsZero() {
				row.Synced = s.FetchedAt.In(wib).Format("2006-01-02 15:04")
				row.Stale = time.Since(s.FetchedAt) > 30*time.Minute
			}
			p.Calendars = append(p.Calendars, row)
		}
	} else {
		c.log.Error("admin: bookings sync state", "err", err)
	}
	// Health rows follow the same room order as the calendar lanes, not the
	// database's alphabetical resource order.
	roomOrder := make(map[string]int, len(resources))
	for i, res := range sortedCalendarRooms(resources) {
		roomOrder[res.ID] = i
	}
	sort.SliceStable(p.Calendars, func(i, j int) bool {
		oi, oki := roomOrder[p.Calendars[i].Resource]
		oj, okj := roomOrder[p.Calendars[j].Resource]
		if oki && okj && oi != oj {
			return oi < oj
		}
		if oki != okj {
			return oki
		}
		return p.Calendars[i].Resource < p.Calendars[j].Resource
	})
	p.SyncSummary, p.SyncIssues = summarizeCalendarHealth(p.Calendars)

	c.render(w, r, http.StatusOK, "bookings.html", p)
}

// summarizeCalendarHealth builds the one-line status shown above the grid and
// tells the template whether the details should start open. Empty calendars,
// recorded sync errors and stale polls are all worth opening for.
func summarizeCalendarHealth(rows []calendarRow) (string, bool) {
	if len(rows) == 0 {
		return "", false
	}
	connected, issues := 0, 0
	for _, row := range rows {
		if row.Calendar != "" {
			connected++
		} else {
			issues++
		}
		if row.Error != "" {
			issues++
		}
		if row.Stale {
			issues++
		}
		// A room can have a calendar id stored and still never have completed a
		// poll yet; that is waiting, not healthy, so the disclosure opens.
		if row.Calendar != "" && row.Synced == "" && row.Error == "" {
			issues++
		}
	}
	if issues == 0 {
		return fmt.Sprintf("%d/%d kalender ruang terhubung", connected, len(rows)), false
	}
	return fmt.Sprintf("%d/%d kalender ruang terhubung · %d perlu diperiksa", connected, len(rows), issues), true
}

// bookingCancel releases a slot on the customer's behalf.
//
// No phone number is checked here, unlike the customer's own cancellation: the
// operator has already been authenticated and is standing in front of whoever is
// asking. Every one is logged with the operator's number, the same as a loyalty
// adjustment, because this is money the studio is choosing not to take.
func (c *Console) bookingCancel(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}

	day, err := parseDay(r.FormValue("day"))
	if err != nil || day.IsZero() {
		day = time.Now().In(wib)
	}

	id := r.PathValue("id")
	b, err := c.booking.Cancel(r.Context(), id, "")
	switch {
	case err == nil:
	case errors.Is(err, booking.ErrNoBooking):
		c.backToBookings(w, r, day, "Booking tidak ditemukan.")
		return
	default:
		c.log.Error("admin: cancel booking", "operator", op, "booking", id, "err", err)
		c.backToBookings(w, r, day, "Gagal membatalkan booking.")
		return
	}

	c.log.Info("admin: booking cancelled", "operator", op, "booking", b.ID,
		"phone", b.Phone, "starts_at", b.StartsAt)
	c.redirect(w, r, bookingsURL(day.In(wib).Format("2006-01-02"), requestBookingView(r))+
		"&ok="+urlQueryEscape(fmt.Sprintf("Booking %s dibatalkan.", b.Name)))
}

// bookingBlock closes a range of a day, or the whole day.
//
// Hours are taken as HH:MM in WIB and the end is exclusive, because a blackout is
// a span rather than a set of days — the inclusive-date translation that frame
// seasons need does not apply, and pretending otherwise would close an extra half
// hour nobody asked to close.
func (c *Console) bookingBlock(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}

	day, err := parseDay(r.FormValue("day"))
	if err != nil || day.IsZero() {
		c.backToBookings(w, r, time.Now().In(wib), "Tanggal tidak valid.")
		return
	}

	from, to := strings.TrimSpace(r.FormValue("from")), strings.TrimSpace(r.FormValue("to"))
	start, end := day, day.AddDate(0, 0, 1)
	if from != "" || to != "" {
		start, err = atClock(day, from)
		if err != nil {
			c.backToBookings(w, r, day, "Jam mulai tidak valid. Gunakan format 14:00.")
			return
		}
		end, err = atClock(day, to)
		if err != nil {
			c.backToBookings(w, r, day, "Jam selesai tidak valid. Gunakan format 14:00.")
			return
		}
	}
	if !end.After(start) {
		c.backToBookings(w, r, day, "Jam selesai harus setelah jam mulai.")
		return
	}

	// Empty means every resource, which is what "closed today" means and is the
	// entry an operator reaches for most.
	resource := r.FormValue("resource")
	reason := strings.TrimSpace(r.FormValue("reason"))

	if err := c.booking.Blackout(r.Context(), resource, start, end, reason); err != nil {
		c.log.Error("admin: blackout", "operator", op, "err", err)
		c.backToBookings(w, r, day, "Gagal menutup jadwal.")
		return
	}

	c.log.Info("admin: schedule blocked", "operator", op, "resource", resource,
		"from", start, "to", end, "reason", reason)
	c.redirect(w, r, bookingsURL(day.In(wib).Format("2006-01-02"), requestBookingView(r))+
		"&ok="+urlQueryEscape("Jadwal ditutup."))
}

// atClock reads HH:MM against a local day. An empty time means midnight, so a
// half-open form — a start with no end — closes the rest of the day.
func atClock(day time.Time, hhmm string) (time.Time, error) {
	local := day.In(wib)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, wib)
	if hhmm == "" {
		return midnight.AddDate(0, 0, 1), nil
	}
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return time.Time{}, err
	}
	return midnight.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute), nil
}

func (c *Console) backToBookings(w http.ResponseWriter, r *http.Request, day time.Time, msg string) {
	c.redirect(w, r, bookingsURL(day.In(wib).Format("2006-01-02"), requestBookingView(r))+"&err="+urlQueryEscape(msg))
}
