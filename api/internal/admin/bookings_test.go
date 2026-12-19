package admin_test

import (
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// seedBookingCatalogue writes just enough of the studio for the console to have
// something to show: two resources so the blackout form has a choice to make, one
// package, and a day the studio is open.
func seedBookingCatalogue(t *testing.T, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO booking_resources (id, name, google_calendar_id, created_at)
		 VALUES ('photobox', 'Photobox', 'pb@group.calendar.google.com', unixepoch()),
		        ('self-photo', 'Self photo', '', unixepoch())`,
		`INSERT INTO catalog_groups (id, parent_id, name, note, order_index, created_at) VALUES
		 ('self-photo', NULL, 'Self Photo', '', 0, unixepoch()),
		 ('self-basic', 'self-photo', 'Basic', '', 0, unixepoch()),
		 ('self-motif', 'self-photo', 'Motif', '', 1, unixepoch()),
		 ('photobox', NULL, 'Photobox', 'Harga photobox berlaku per orang.', 1, unixepoch()),
		 ('pas-foto', NULL, 'Pas Foto', '', 2, unixepoch()),
		 ('outdoor', NULL, 'Foto & Video', '', 3, unixepoch()),
		 ('outdoor-studio', 'outdoor', 'Di studio', '', 0, unixepoch()),
		 ('outdoor-luar', 'outdoor', 'Luar studio', 'Untuk sesi outdoor, tanyakan harga sesuai kebutuhanmu lewat WhatsApp.', 1, unixepoch())`,
		`INSERT INTO catalog_packages
		   (id, group_id, name, description, prints_included, order_index, created_at, updated_at) VALUES
		 ('photobox-y2k', 'photobox', 'Y2K', '2 strip print 2R tiap orang', 2, 0, unixepoch(), unixepoch()),
		 ('self-midi', 'self-basic', 'MIDI', 'Untuk grup kecil', 2, 1, unixepoch(), unixepoch())`,
		`INSERT INTO booking_services
		   (id, resource_id, name, service_line, price_idr, price_per_person,
		    duration_minutes, buffer_minutes, headcount_min, headcount_max,
		    package_id, price_display, created_at)
		 VALUES ('photobox-y2k', 'photobox', 'Y2K', 'photobox', 30000, 1, 10, 20, 1, 5,
		         'photobox-y2k', 'shown', unixepoch()),
		        ('self-midi', 'self-photo', 'MIDI', 'self-photo', 70000, 0, 20, 10, 1, 4,
		         'self-midi', 'shown', unixepoch())`,
		// One package that asks which wall to hang and one that does not, because
		// the day view has to print both without the second reading as a blank
		// somebody forgot to fill in.
		`INSERT INTO booking_backdrops (id, name, created_at)
		 VALUES ('duck-egg', 'Duck Egg', unixepoch())`,
		`INSERT INTO booking_service_backdrops (service_id, backdrop_id, order_index)
		 VALUES ('self-midi', 'duck-egg', 0)`,
		`INSERT INTO booking_hours (weekday, opens_at, closes_at)
		 VALUES (0,540,1260),(1,540,1260),(2,540,1260),(3,540,1260),(4,540,1260),(5,540,1260),(6,540,1260)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed booking: %v", err)
		}
	}
}

// tomorrowAt is a bookable instant whatever time the suite runs at.
func tomorrowAt(hour int) time.Time {
	wib := time.FixedZone("WIB", 7*60*60)
	d := time.Now().In(wib).AddDate(0, 0, 1)
	return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, wib)
}

func bookOne(t *testing.T, db *sql.DB, name string, at time.Time) booking.Booking {
	t.Helper()
	desk := booking.New(db, 0)
	b, err := desk.Book(t.Context(), booking.Request{
		ServiceID: "photobox-y2k",
		StartsAt:  at,
		Headcount: 2,
		Name:      name,
		Phone:     "+6281299998888",
	})
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	return b
}

func TestBookingDayShowsWhoIsComing(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(14)
	bookOne(t, f.db, "Rina Wulandari", at)

	cookie := f.signIn(t)
	day := at.Format("2006-01-02")
	w := f.get(t, "/bookings?day="+day, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("bookings = %d, want 200: %s", w.Code, w.Body)
	}
	body := w.Body.String()

	for _, want := range []string{"Rina Wulandari", "14:00", "Y2K"} {
		if !strings.Contains(body, want) {
			t.Errorf("the day view does not show %q", want)
		}
	}
	// The package's name, not its id. An operator reading "photobox-y2k" has to
	// translate; "Y2K" is what is on the price list and what gets said out loud.
	if strings.Contains(body, "photobox-y2k") {
		t.Error("the day view shows a service id where a name belongs")
	}
	// The times are stored in UTC. A template that printed them without
	// converting would tell an operator this session starts at seven in the
	// morning.
	if strings.Contains(body, "07:00") {
		t.Error("a booking time was rendered in UTC")
	}
}

// The whole reason the choice is stored. An operator reads this page between
// sessions and has a few minutes to hang a roll; a booking that does not say
// which one is a booking they find out about when the customer walks in.
func TestBookingDayShowsTheBackgroundToPrepare(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(15)

	desk := booking.New(f.db, 0)
	if _, err := desk.Book(t.Context(), booking.Request{
		ServiceID:  "self-midi",
		StartsAt:   at,
		Headcount:  3,
		Name:       "Sari Handayani",
		Phone:      "+6281299997777",
		BackdropID: "duck-egg",
	}); err != nil {
		t.Fatalf("book: %v", err)
	}
	// A package with no choice, on the other resource so the two do not collide.
	bookOne(t, f.db, "Rina Wulandari", at)

	cookie := f.signIn(t)
	body := f.get(t, "/bookings?day="+at.Format("2006-01-02"), cookie).Body.String()

	// The name, not the id — the operator hangs "Duck Egg", nobody says "duck-egg".
	if !strings.Contains(body, "Duck Egg") {
		t.Error("the day view does not say which background to prepare")
	}
	if strings.Contains(body, "duck-egg") {
		t.Error("the day view shows a backdrop id where a name belongs")
	}
}

func TestBookingDayReportsCalendarHealth(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	desk := booking.New(f.db, 0)

	if err := desk.RecordSyncFailure(t.Context(), "photobox", "notFound — check it is shared"); err != nil {
		t.Fatalf("record failure: %v", err)
	}

	cookie := f.signIn(t)
	body := f.get(t, "/bookings", cookie).Body.String()

	// The whole point of this row: a calendar that stopped syncing is otherwise
	// silent, and the first symptom is two groups at one door.
	if !strings.Contains(body, "notFound") {
		t.Error("a failed calendar sync is not reported to the operator")
	}
	if !strings.Contains(body, "belum terhubung") {
		t.Error("a resource with no calendar is not shown as unconnected")
	}
}

func TestOperatorCanCancelWithoutTheCustomersNumber(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(15)
	b := bookOne(t, f.db, "Budi", at)

	cookie := f.signIn(t)
	day := at.Format("2006-01-02")
	csrf := csrfFrom(t, f.get(t, "/bookings?day="+day+"&view=daftar", cookie).Body.String())

	w := f.post(t, "/bookings/"+b.ID+"/cancel",
		url.Values{"csrf": {csrf}, "day": {day}}, cookie)
	// 303 and never a rendered page, so a refresh cannot resubmit the
	// cancellation.
	if w.Code != http.StatusSeeOther {
		t.Fatalf("cancel = %d, want 303: %s", w.Code, w.Body)
	}

	got, err := booking.New(f.db, 0).Get(t.Context(), b.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != "cancelled" {
		t.Errorf("status = %q, want cancelled", got.Status)
	}

	// And the slot is free again, which is the reason an operator does this at all.
	if _, err := booking.New(f.db, 0).Book(t.Context(), booking.Request{
		ServiceID: "photobox-y2k", StartsAt: at, Headcount: 2,
		Name: "Siti", Phone: "+6281200001111",
	}); err != nil {
		t.Errorf("rebooking the cancelled slot: %v", err)
	}
}

// Tutup jadwal was removed once Google Calendar became the one place for
// closures. The route and the form are gone on both views; nobody can create
// app-only blackouts from the console any more.
func TestTutupJadwalIsGoneFromBookings(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(14)
	cookie := f.signIn(t)
	day := at.Format("2006-01-02")

	csrf := csrfFrom(t, f.get(t, "/settings", cookie).Body.String())
	for _, view := range []string{"kalender", "daftar"} {
		body := f.get(t, "/bookings?day="+day+"&view="+view, cookie).Body.String()
		for _, gone := range []string{"Tutup jadwal", "tutup-jadwal", `action="/bookings/block"`, `id="block-day"`} {
			if strings.Contains(body, gone) {
				t.Errorf("%s view still contains %q", view, gone)
			}
		}
	}

	w := f.post(t, "/bookings/block", url.Values{
		"csrf": {csrf}, "day": {day}, "from": {"14:00"}, "to": {"15:00"}, "reason": {"Perbaikan lampu"},
	}, cookie)
	if w.Code == http.StatusSeeOther {
		t.Fatalf("POST /bookings/block still redirected; Tutup jadwal route is still registered")
	}
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /bookings/block = %d, want route gone (404/405)", w.Code)
	}
	if _, err := booking.New(f.db, 0).Book(t.Context(), booking.Request{
		ServiceID: "photobox-y2k", StartsAt: at, Headcount: 2,
		Name: "Siti", Phone: "+628****1111",
	}); err != nil {
		t.Errorf("removed block route still closed the slot: %v", err)
	}
	var blackouts int
	f.db.QueryRow(`SELECT COUNT(*) FROM booking_blackouts`).Scan(&blackouts)
	if blackouts != 0 {
		t.Errorf("removed block route wrote %d blackouts", blackouts)
	}
}

func TestBookingRoutesNeedAnOperatorAndACSRFToken(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	at := tomorrowAt(16)
	b := bookOne(t, f.db, "Budi", at)

	// Signed out entirely. staffOnly sends a stranger to the login page rather
	// than rendering the day behind it.
	w := f.get(t, "/bookings", "")
	if w.Code != http.StatusSeeOther {
		t.Errorf("the day view was served to a stranger: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want the login page", loc)
	}
	if strings.Contains(w.Body.String(), "Budi") {
		t.Error("a customer's name leaked to a signed-out request")
	}

	cookie := f.signIn(t)
	// Signed in, but no token — the same shape as every other mutation here.
	if w := f.post(t, "/bookings/"+b.ID+"/cancel", url.Values{"day": {at.Format("2006-01-02")}}, cookie); w.Code != http.StatusForbidden {
		t.Errorf("cancel without a CSRF token = %d, want 403", w.Code)
	}

	got, _ := booking.New(f.db, 0).Get(t.Context(), b.ID)
	if got.Status != "confirmed" {
		t.Error("a tokenless request cancelled a booking")
	}
}
