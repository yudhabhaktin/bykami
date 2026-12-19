package admin_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// fakeCalendar stands in for Google. It also implements booking.Principal, which
// is what lets the settings page print the address calendars must be shared with.
type fakeCalendar struct {
	mu     sync.Mutex
	calls  int
	failOn string
}

func (f *fakeCalendar) ServiceAccount() string {
	return "booking@bykami.iam.gserviceaccount.com"
}

func (f *fakeCalendar) FreeBusy(_ context.Context, calendarID string, _, _ time.Time) ([]booking.Busy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failOn != "" && calendarID == f.failOn {
		// The wording Google actually returns for a calendar that was never
		// shared, which is the failure this page exists to make legible.
		return nil, errNotShared
	}
	return nil, nil
}

func (f *fakeCalendar) Insert(context.Context, string, booking.Event) (string, error) {
	return "evt_1", nil
}
func (f *fakeCalendar) Delete(context.Context, string, string) error { return nil }

func (f *fakeCalendar) freeBusyCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type notSharedError struct{}

func (notSharedError) Error() string {
	return `calendar "x@group.calendar.google.com": notFound — check it is shared`
}

var errNotShared = notSharedError{}

func TestSettingsShowsTheAddressToShareCalendarsWith(t *testing.T) {
	cal := &fakeCalendar{}
	f := newFixtureCal(t, cal)
	seedBookingCatalogue(t, f.db)

	cookie := f.signIn(t)
	body := f.get(t, "/settings", cookie).Body.String()

	// The one step of the setup that happens inside Google and cannot be done from
	// here. Without it printed on the page, an operator would have to read a JSON
	// file on the server to find out what to type.
	if !strings.Contains(body, "booking@bykami.iam.gserviceaccount.com") {
		t.Error("the settings page does not print the service-account address")
	}
	if !strings.Contains(body, "Make changes to events") {
		t.Error("the page does not say which permission to grant")
	}
	// Every resource is listed, connected or not.
	for _, want := range []string{"photobox", "self-photo", "belum terhubung"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not mention %q", want)
		}
	}
	// And Cloudflare is told to keep its hands off it. Email Address Obfuscation
	// turns any address in the HTML into a placeholder plus a decode script, and
	// the console's CSP names no script-src, so the script never runs: the
	// operator reads "[email protected]" and the address above is unreachable. This
	// was live on admin.bykami.id before the opt-out went in.
	if !strings.Contains(body, "<!--email_off-->booking@bykami.iam.gserviceaccount.com<!--/email_off-->") {
		t.Error("the service-account address is not wrapped against Cloudflare email obfuscation")
	}
}

func TestSettingsSaysWhenThereIsNoCredential(t *testing.T) {
	// The deployed state today, and a different failure from an unshared calendar:
	// there is nothing to share the calendar *with* yet.
	f := newFixtureCal(t, nil)
	seedBookingCatalogue(t, f.db)

	cookie := f.signIn(t)
	body := f.get(t, "/settings", cookie).Body.String()

	if !strings.Contains(body, "BYKAMI_GOOGLE_CREDENTIALS") {
		t.Error("the page does not name the variable that is missing")
	}
	// And it says booking still works, because it does — that is the whole point
	// of the busy ranges being a cache.
	if !strings.Contains(body, "Booking tetap berjalan") {
		t.Error("the page does not reassure that booking still works without Google")
	}
	// No sync button, because there is nothing to sync with.
	if strings.Contains(body, "Tes sinkron sekarang") {
		t.Error("a sync button was offered with no credential configured")
	}
}

func TestOperatorCanConnectACalendar(t *testing.T) {
	g := newFakeGoogle(t)
	f := newFixtureConnect(t, &fakeCalendar{}, g.connect(t))
	seedBookingCatalogue(t, f.db)

	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/settings", cookie).Body.String())
	grant := grantFor(t, f, cookie, csrf)
	page := f.getGrant(t, "/settings/google", cookie, grant).Body.String()

	w := f.postGrant(t, "/settings/google/connect", url.Values{
		"csrf": {csrfFrom(t, page)}, "rooms": {"photobox", "self-photo"},
	}, cookie, grant)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save = %d, want 303: %s", w.Code, w.Body)
	}

	for _, id := range []string{"photobox", "self-photo"} {
		var gotCal, gotAccount string
		if err := f.db.QueryRow(
			`SELECT google_calendar_id, google_account FROM booking_resources WHERE id = ?`, id).Scan(&gotCal, &gotAccount); err != nil {
			t.Fatalf("read back %s: %v", id, err)
		}
		if gotCal != "studio@gmail.com" || gotAccount != "studio@gmail.com" {
			t.Errorf("%s stored (%q, %q), want the shared studio primary", id, gotCal, gotAccount)
		}
	}
	if !strings.Contains(f.get(t, "/settings", cookie).Body.String(), "studio@gmail.com") {
		t.Error("the saved account calendar is not shown back on settings")
	}
}

func TestConnectRejectsUnknownAndChatOnlyRooms(t *testing.T) {
	g := newFakeGoogle(t)
	f := newFixtureConnect(t, &fakeCalendar{}, g.connect(t))
	seedBookingCatalogue(t, f.db)
	if _, err := f.db.Exec(`INSERT INTO booking_resources (id, name, created_at) VALUES ('fotografer', 'Fotografer', unixepoch())`); err != nil {
		t.Fatal(err)
	}
	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/settings", cookie).Body.String())
	grant := grantFor(t, f, cookie, csrf)
	page := f.getGrant(t, "/settings/google", cookie, grant).Body.String()

	for _, room := range []string{"tidak-ada", "fotografer"} {
		w := f.postGrant(t, "/settings/google/connect", url.Values{
			"csrf": {csrfFrom(t, page)}, "rooms": {room},
		}, cookie, grant)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("connect %s = %d, want 303", room, w.Code)
		}
		if loc := w.Header().Get("Location"); !strings.Contains(loc, "Ruang+tidak+ditemukan") {
			t.Errorf("connect %s redirect = %q, want unknown-room error", room, loc)
		}
	}
	if rules := g.sharesFor("studio@gmail.com"); len(rules) != 0 {
		t.Errorf("an invalid room shared the calendar anyway: %+v", rules)
	}
	var stored string
	f.db.QueryRow(`SELECT google_calendar_id FROM booking_resources WHERE id = 'fotografer'`).Scan(&stored)
	if stored != "" {
		t.Errorf("chat-only resource calendar was stored: %q", stored)
	}
}

func TestMovingARoomToAnotherAccountClearsItsSyncCache(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	desk := booking.New(f.db, 0)

	at := tomorrowAt(14)
	if err := desk.ReplaceBusy(t.Context(), "photobox", at, at.Add(2*time.Hour),
		[]booking.Busy{{StartsAt: at, EndsAt: at.Add(time.Hour)}}); err != nil {
		t.Fatalf("replace busy: %v", err)
	}
	if _, err := desk.Book(t.Context(), booking.Request{
		ServiceID: "photobox-y2k", StartsAt: at, Headcount: 2,
		Name: "Siti", Phone: "+628****1111",
	}); err == nil {
		t.Fatal("the seeded busy range did not block the slot")
	}

	if err := desk.SetGoogleCalendar(t.Context(), "photobox", "studio@gmail.com", "studio@gmail.com"); err != nil {
		t.Fatalf("move account: %v", err)
	}
	if _, err := desk.Book(t.Context(), booking.Request{
		ServiceID: "photobox-y2k", StartsAt: at, Headcount: 2,
		Name: "Siti", Phone: "+628****1111",
	}); err != nil {
		t.Errorf("moving the room to another account left its old cached busy ranges behind: %v", err)
	}
}

func TestSyncNowReportsWhatGoogleSaid(t *testing.T) {
	cal := &fakeCalendar{failOn: "boothbykami@gmail.com"}
	f := newFixtureCal(t, cal)
	seedBookingCatalogue(t, f.db)
	// One account calendar shared, one not — the ordinary halfway state of a
	// first setup.
	if _, err := f.db.Exec(`UPDATE booking_resources SET google_calendar_id = 'boothbykami@gmail.com', google_account = 'boothbykami@gmail.com' WHERE id = 'photobox'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE booking_resources SET google_calendar_id = 'kamistudiobykami@gmail.com', google_account = 'kamistudiobykami@gmail.com' WHERE id = 'self-photo'`); err != nil {
		t.Fatal(err)
	}

	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/settings", cookie).Body.String())

	if w := f.post(t, "/settings/sync", url.Values{"csrf": {csrf}}, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("sync = %d, want 303: %s", w.Code, w.Body)
	}
	if cal.freeBusyCalls() < 2 {
		t.Errorf("the button made %d freeBusy calls, want one per room reading a calendar", cal.freeBusyCalls())
	}

	body := f.get(t, "/settings", cookie).Body.String()
	// The whole reason the button exists: the operator finds out now, in words
	// Google chose, instead of in five minutes from a journal.
	if !strings.Contains(body, "notFound") {
		t.Error("the failing calendar's reason is not shown on the page")
	}
	if !strings.Contains(body, "aktif") {
		t.Error("the working calendar is not shown as active")
	}
}

func TestSyncNowNeedsACredential(t *testing.T) {
	f := newFixtureCal(t, nil)
	seedBookingCatalogue(t, f.db)

	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/settings", cookie).Body.String())

	// The button is not rendered, but the route must not panic on a nil worker if
	// somebody posts to it anyway.
	w := f.post(t, "/settings/sync", url.Values{"csrf": {csrf}}, cookie)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sync with no credential = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "err=") {
		t.Errorf("Location = %q, want an error", loc)
	}
}

func TestSettingsRoutesNeedAnOperatorAndACSRFToken(t *testing.T) {
	cal := &fakeCalendar{}
	f := newFixtureCal(t, cal)
	seedBookingCatalogue(t, f.db)

	if w := f.get(t, "/settings", ""); w.Code != http.StatusSeeOther {
		t.Errorf("settings served to a stranger: %d", w.Code)
	}

	cookie := f.signIn(t)
	for _, path := range []string{"/settings/sync", "/settings/google/connect"} {
		if w := f.post(t, path, url.Values{"rooms": {"photobox"}}, cookie); w.Code != http.StatusForbidden {
			t.Errorf("%s without a CSRF token = %d, want 403", path, w.Code)
		}
	}

	// Unchanged, not empty: the fixture seeds photobox with a calendar already, and
	// asserting emptiness here would have passed for the wrong reason.
	var got string
	f.db.QueryRow(`SELECT google_calendar_id FROM booking_resources WHERE id = 'photobox'`).Scan(&got)
	if got != "pb@group.calendar.google.com" {
		t.Errorf("a tokenless request changed a calendar to %q", got)
	}
}

func TestSettingsLeavesChatOnlyResourcesOutOfGoogleCalendar(t *testing.T) {
	g := newFakeGoogle(t)
	f := newFixtureConnect(t, &fakeCalendar{}, g.connect(t))
	seedBookingCatalogue(t, f.db)

	if _, err := f.db.Exec(`INSERT INTO booking_resources (id, name, created_at)
		VALUES ('fotografer', 'Fotografer', unixepoch())`); err != nil {
		t.Fatalf("seed chat resource: %v", err)
	}
	if _, err := f.db.Exec(`INSERT INTO catalog_packages
		(id, group_id, name, description, order_index, created_at, updated_at)
		VALUES ('foto-chat', 'outdoor-luar', 'Fotografer Studio',
		        'Sesi foto dengan fotografer di studio', 0, unixepoch(), unixepoch())`); err != nil {
		t.Fatalf("seed chat package: %v", err)
	}
	if _, err := f.db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, duration_minutes,
		 headcount_min, headcount_max, booking_mode, package_id, price_display, created_at)
		VALUES ('foto-chat', 'fotografer', 'Fotografer Studio', 'outdoor-photographer',
		        0, 60, 1, 30, 'chat', 'foto-chat', 'quote', unixepoch())`); err != nil {
		t.Fatalf("seed chat service: %v", err)
	}
	// Connect the two rooms that actually sell online time slots.
	if _, err := f.db.Exec(`UPDATE booking_resources SET google_calendar_id = ?, google_account = ?
		WHERE id = 'self-photo'`, "studio@gmail.com", "studio@gmail.com"); err != nil {
		t.Fatalf("connect self-photo: %v", err)
	}
	if _, err := f.db.Exec(`UPDATE booking_resources SET google_calendar_id = ?, google_account = ?
		WHERE id = 'photobox'`, "studio@gmail.com", "studio@gmail.com"); err != nil {
		t.Fatalf("connect photobox: %v", err)
	}

	cookie := f.signIn(t)
	body := f.get(t, "/settings", cookie).Body.String()
	if strings.Contains(body, "Fotografer") {
		t.Error("chat-only Fotografer is rendered as a calendar room")
	}
	if !strings.Contains(body, "sudah terhubung") {
		t.Error("room calendars stay reported as unfinished while only a chat-only resource is left")
	}

	csrf := csrfFrom(t, body)
	grant := grantFor(t, f, cookie, csrf)
	page := f.getGrant(t, "/settings/google", cookie, grant).Body.String()
	if strings.Contains(page, "Fotografer") || strings.Contains(page, `value="fotografer"`) {
		t.Error("chat-only Fotografer is offered on the Google mapping screen")
	}
	w := f.postGrant(t, "/settings/google/connect",
		url.Values{"csrf": {csrfFrom(t, page)}, "rooms": {"fotografer"}}, cookie, grant)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("post chat-only room = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "Ruang+tidak+ditemukan") {
		t.Errorf("Location = %q, want unknown-room explanation", loc)
	}
	var stored string
	f.db.QueryRow(`SELECT google_calendar_id FROM booking_resources WHERE id = 'fotografer'`).Scan(&stored)
	if stored != "" {
		t.Errorf("chat-only room calendar was stored: %q", stored)
	}
}

func TestTheConsoleUsesTheLandingMark(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(t)
	body := f.get(t, "/settings", cookie).Body.String()
	if !strings.Contains(body, `class="brand-mark" src="/icon.svg"`) {
		t.Error("the console header does not use the landing mark icon.svg")
	}
	if strings.Contains(body, "/logo.png") {
		t.Error("the old logo.png lockup is still rendered in the header")
	}
	if !strings.Contains(body, `class="brand-name">studio by KAMI</span>`) {
		t.Error("the brand lockup does not show the full studio by KAMI wordmark")
	}
}

func TestTheAccountMenuHoldsIdentityAndLogout(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(t)
	body := f.get(t, "/settings", cookie).Body.String()

	for _, want := range []string{
		`<details class="account">`,
		`aria-label="Akun saya"`,
		`title="Akun saya"`,
		`class="account-panel"`,
		`Masuk sebagai`,
		operatorLabel,
		`action="/logout"`,
		`class="quiet account-exit"`,
		`Keluar`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the account menu is missing %q", want)
		}
	}
	for _, gone := range []string{"operator-name", "logout-form"} {
		if strings.Contains(body, gone) {
			t.Errorf("the old header account markup %q is still rendered", gone)
		}
	}

	// Signed-out pages never render another operator's account disclosure.
	login := f.get(t, "/", "").Body.String()
	if strings.Contains(login, `class="account"`) || strings.Contains(login, "Keluar") {
		t.Error("a signed-out page rendered the account menu")
	}
}
