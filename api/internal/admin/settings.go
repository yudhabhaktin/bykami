package admin

import (
	"net/http"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// Connecting the studio's Google Calendars.
//
// There are two Google accounts, each with one primary calendar shared by the
// rooms that belong to it: boothbykami@gmail.com for the three photobox booths
// and kamistudiobykami@gmail.com for Y2K and Self photo. The console's job is
// to make the sharing step legible and to save which rooms use which account.
//
// Three things have to be true before booking knows when the owner is busy: the
// service-account key is in the environment, each account's calendar is shared
// with that service account, and each room points at its account's calendar.
// Only the last is a thing a console can set; the first is a file on the server
// and the second happens inside Google. So this page sets the third and makes
// the rest legible: it prints the service-account address to share with, and it
// has a button that runs a real sync and shows what Google said.

// syncBudget bounds the on-demand sync. Comfortably inside the server's 30-second
// write timeout even when every calendar is unreachable.
const syncBudget = 12 * time.Second

func (c *Console) settings(w http.ResponseWriter, r *http.Request, op string) {
	_, canManage, _, _, _ := c.operator(r)
	p := page{
		Title:     "Pengaturan",
		Operator:  op,
		CanManage: canManage,
		CSRF:      csrfToken(r),
	}
	if msg := r.URL.Query().Get("ok"); msg != "" {
		p.Notice = msg
	}
	if msg := r.URL.Query().Get("err"); msg != "" {
		p.Error = msg
	}

	// Empty when no credential is configured, which is a different failure from a
	// calendar that is not shared and has to read differently on the page: there
	// is nothing to share the calendar *with* yet.
	if c.calendar != nil {
		p.ServiceAccount = c.calendar.ServiceAccount()
	}
	p.GoogleOAuth = c.connect != nil
	p.GoogleConnect = c.connect != nil && c.calendar != nil

	resources, err := c.booking.CalendarResources(r.Context())
	if err != nil {
		c.log.Error("admin: list resources", "err", err)
		p.Error = "Gagal memuat daftar ruang."
		c.render(w, r, http.StatusInternalServerError, "settings.html", p)
		return
	}

	state, err := c.booking.SyncState(r.Context())
	if err != nil {
		c.log.Error("admin: sync state", "err", err)
	}
	synced := make(map[string]booking.Sync, len(state))
	for _, s := range state {
		synced[s.ResourceID] = s
	}

	connected := 0
	for _, res := range sortedCalendarRooms(resources) {
		row := calendarRow{
			Resource: res.ID, Name: res.Name, Calendar: res.GoogleCalendarID,
			GoogleAccount: res.GoogleAccount,
		}
		if res.GoogleCalendarID != "" {
			connected++
		}
		if s, ok := synced[res.ID]; ok {
			row.Error = s.Error
			if !s.FetchedAt.IsZero() {
				row.Synced = s.FetchedAt.In(wib).Format("2006-01-02 15:04")
				row.Stale = time.Since(s.FetchedAt) > 30*time.Minute
			}
		}
		p.Calendars = append(p.Calendars, row)
	}
	p.HealthGroups = buildHealthGroups(resources, p.Calendars)
	p.GoogleCalendarLinked = len(resources) > 0 && connected == len(resources)

	c.render(w, r, http.StatusOK, "settings.html", p)
}

// settingsSync runs one sync on demand and sends the operator back to the table,
// where each calendar's result is already displayed.
//
// The button exists because the alternative is waiting to find out whether a
// calendar was shared correctly, and reading a journal to find out why not.
func (c *Console) settingsSync(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	if c.calendar == nil {
		c.backToSettings(w, r, "Google Calendar belum dikonfigurasi di server.")
		return
	}

	if err := c.calendar.SyncNow(r.Context(), syncBudget); err != nil {
		c.log.Error("admin: sync now", "operator", op, "err", err)
		c.backToSettings(w, r, "Sinkronisasi gagal dijalankan.")
		return
	}

	c.log.Info("admin: sync run by hand", "operator", op)
	c.redirect(w, r, "/settings?ok="+urlQueryEscape(
		"Sinkronisasi dijalankan. Lihat status tiap ruang di bawah."))
}

func (c *Console) backToSettings(w http.ResponseWriter, r *http.Request, msg string) {
	c.redirect(w, r, "/settings?err="+urlQueryEscape(msg))
}
