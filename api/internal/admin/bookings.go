package admin

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// The operator's day. One screen, one date, and the things somebody standing at
// the studio actually does: see which rooms are booked and check whether each
// room's Google Calendar is syncing. Closures (libur, perbaikan) are manual
// events in Google Calendar; the console no longer keeps its own blackout form.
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

	cred, _ := c.current(r)
	s := c.scopeOf(cred)
	canManage := cred.CanManage

	resources, err := c.booking.CalendarResources(r.Context())
	if err != nil {
		c.log.Error("admin: bookings resources", "err", err)
	}
	allRooms := sortedCalendarRooms(slices.DeleteFunc(resources, func(room booking.Resource) bool { return !s.allows(room.OutletID) }))
	visibleRooms, filterActive, selectedIDs := selectedRooms(r, allRooms)

	p := page{
		Title:         "Booking",
		Operator:      op,
		CanManage:     canManage,
		CSRF:          csrfToken(r),
		Day:           local,
		DayISO:        dayISO,
		PrevDay:       local.AddDate(0, 0, -1).Format("2006-01-02"),
		NextDay:       local.AddDate(0, 0, 1).Format("2006-01-02"),
		View:          view,
		ViewCalendar:  view == bookingViewCalendar,
		PrevURL:       bookingsURL(local.AddDate(0, 0, -1).Format("2006-01-02"), view, selectedIDs...),
		NextURL:       bookingsURL(local.AddDate(0, 0, 1).Format("2006-01-02"), view, selectedIDs...),
		TodayURL:      bookingsURL(now.Format("2006-01-02"), view, selectedIDs...),
		CalendarURL:   bookingsURL(dayISO, bookingViewCalendar, selectedIDs...),
		ListURL:       bookingsURL(dayISO, bookingViewList, selectedIDs...),
		RefreshURL:    bookingsURL(dayISO, view, selectedIDs...),
		FilterAllURL:  bookingsURL(dayISO, view),
		SelectedRooms: selectedIDs,
		FilterActive:  filterActive,
		FilterSummary: roomFilterSummary(allRooms, visibleRooms, filterActive),
		Week:          buildWeek(local, view, now, selectedIDs...),
		UpdatedLabel:  now.Format("15:04"),
	}
	if msg := r.URL.Query().Get("ok"); msg != "" {
		p.Notice = msg
	}
	if msg := r.URL.Query().Get("err"); msg != "" {
		p.Error = msg
	}

	if cred.Scoped && len(allRooms) == 0 {
		p.Notice = "Belum ada ruang booking yang ditautkan ke outlet Anda. Minta manajer menautkan ruang di halaman Outlet."
	}
	list, err := c.booking.Day(r.Context(), local)
	if err != nil {
		c.log.Error("admin: list bookings", "err", err)
		p.Error = "Gagal memuat booking."
		c.render(w, r, http.StatusInternalServerError, "bookings.html", p)
		return
	}

	if cred.Scoped || filterActive {
		allowed := make(map[string]bool, len(visibleRooms))
		for _, res := range visibleRooms {
			allowed[res.ID] = true
		}
		filtered := make([]booking.Booking, 0, len(list))
		for _, b := range list {
			if allowed[b.ResourceID] {
				filtered = append(filtered, b)
			}
		}
		list = filtered
	}

	// The service name, not its id. An operator reading "self-midi" has to
	// translate; "MIDI" is what is written on the price list and said out loud.
	serviceByID := map[string]booking.Service{}
	services, err := c.booking.Services(r.Context())
	if err == nil {
		for _, svc := range services {
			serviceByID[svc.ID] = svc
		}
	} else {
		c.log.Error("admin: bookings services", "err", err)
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
	p.Calendar = buildCalendarDay(local, now, visibleRooms, serviceByID, list, sched, busy)

	// The list view keeps the original day table; swap service ids for the
	// names printed on the price list after the calendar has read the services.
	for i := range list {
		if svc, ok := serviceByID[list[i].ServiceID]; ok {
			list[i].ServiceID = svc.Name
		}
	}
	p.Bookings = list

	checked := make(map[string]bool, len(visibleRooms))
	for _, res := range visibleRooms {
		checked[res.ID] = true
	}
	p.FilterGroups = buildRoomFilterGroups(allRooms, checked, filterActive, dayISO, view)

	// Surfaced on the page an operator opens daily rather than hidden in a log,
	// because the failure it reports is silent by design: a calendar that stopped
	// syncing leaves the booth selling slots the owner has blocked, and the only
	// symptom is a double booking weeks later. Health covers every room even when
	// the visible lanes are filtered, so a hidden broken calendar cannot hide.
	stateByID := map[string]booking.Sync{}
	if state, err := c.booking.SyncState(r.Context()); err == nil {
		for _, st := range state {
			stateByID[st.ResourceID] = st
		}
	} else {
		c.log.Error("admin: bookings sync state", "err", err)
	}
	for _, res := range allRooms {
		st := stateByID[res.ID]
		row := calendarRow{
			Resource: res.ID, Name: res.Name, Calendar: res.GoogleCalendarID,
			GoogleAccount: res.GoogleAccount, Error: st.Error,
		}
		if !st.FetchedAt.IsZero() {
			row.Synced = st.FetchedAt.In(wib).Format("2006-01-02 15:04")
			row.Stale = time.Since(st.FetchedAt) > 30*time.Minute
		}
		p.Calendars = append(p.Calendars, row)
	}
	p.HealthGroups = buildHealthGroups(allRooms, p.Calendars)
	p.SyncSummary, p.SyncIssues = summarizeCalendarHealth(p.HealthGroups)

	c.render(w, r, http.StatusOK, "bookings.html", p)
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
	cred, _ := c.current(r)
	var b booking.Booking
	if cred.Scoped {
		s := c.scopeOf(cred)
		item, getErr := c.booking.Get(r.Context(), id)
		rooms, roomErr := c.booking.CalendarResources(r.Context())
		if getErr != nil || roomErr != nil || !slices.ContainsFunc(rooms, func(room booking.Resource) bool { return room.ID == item.ResourceID && s.allows(room.OutletID) }) {
			c.backToBookings(w, r, day, "Booking tidak ditemukan.")
			return
		}
		b, err = c.booking.CancelAtOutlets(r.Context(), id, cred.Outlets)
	} else {
		b, err = c.booking.Cancel(r.Context(), id, "")
	}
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
	c.redirect(w, r, bookingsURL(day.In(wib).Format("2006-01-02"), requestBookingView(r), r.Form["room"]...)+
		"&ok="+urlQueryEscape(fmt.Sprintf("Booking %s dibatalkan.", b.Name)))
}

func (c *Console) backToBookings(w http.ResponseWriter, r *http.Request, day time.Time, msg string) {
	c.redirect(w, r, bookingsURL(day.In(wib).Format("2006-01-02"), requestBookingView(r))+"&err="+urlQueryEscape(msg))
}
