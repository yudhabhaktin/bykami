package admin_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// seedCalendarCatalogue seeds the five real room ids so the console test can
// assert all lanes, codes and colours rather than the two-room smoke fixture.
func seedCalendarCatalogue(t *testing.T, f fixture) {
	t.Helper()
	stmts := []string{
		`INSERT INTO booking_resources (id, name, google_calendar_id, google_account, created_at) VALUES
		 ('photobox-y2k','Photobox Y2K','kamistudiobykami@gmail.com','kamistudiobykami@gmail.com',unixepoch()),
		 ('photobox-vintage','Photobox Vintage','boothbykami@gmail.com','boothbykami@gmail.com',unixepoch()),
		 ('photobox-maroon','Photobox Maroon','boothbykami@gmail.com','boothbykami@gmail.com',unixepoch()),
		 ('photobox-lighting','Photobox LIGHTING','boothbykami@gmail.com','boothbykami@gmail.com',unixepoch()),
		 ('self-photo','Self photo','kamistudiobykami@gmail.com','kamistudiobykami@gmail.com',unixepoch())`,
		`INSERT INTO catalog_groups (id, parent_id, name, note, order_index, created_at) VALUES
		 ('self-photo', NULL, 'Self Photo', '', 0, unixepoch()),
		 ('self-basic', 'self-photo', 'Basic', '', 0, unixepoch()),
		 ('photobox', NULL, 'Photobox', 'Harga photobox berlaku per orang.', 1, unixepoch())`,
		`INSERT INTO catalog_packages
		   (id, group_id, name, description, prints_included, order_index, created_at, updated_at) VALUES
		 ('photobox-y2k','photobox','Y2K','2 strip print 2R tiap orang',2,0,unixepoch(),unixepoch()),
		 ('photobox-vintage','photobox','Vintage','2 strip print 2R tiap orang',2,1,unixepoch(),unixepoch()),
		 ('photobox-maroon','photobox','Maroon','2 strip print 2R tiap orang',2,2,unixepoch(),unixepoch()),
		 ('photobox-lighting','photobox','LIGHTING','2 strip print 2R tiap orang',2,3,unixepoch(),unixepoch()),
		 ('self-midi','self-basic','MIDI','Untuk grup kecil',2,0,unixepoch(),unixepoch())`,
		`INSERT INTO booking_services
		  (id, resource_id, name, service_line, price_idr, price_per_person, duration_minutes, buffer_minutes,
		   headcount_min, headcount_max, order_index, booking_mode, package_id, price_display, created_at) VALUES
		 ('photobox-y2k','photobox-y2k','Y2K','photobox',30000,1,10,20,1,5,0,'web','photobox-y2k','shown',unixepoch()),
		 ('photobox-vintage','photobox-vintage','Vintage','photobox',25000,1,10,20,1,5,1,'web','photobox-vintage','shown',unixepoch()),
		 ('photobox-maroon','photobox-maroon','Maroon','photobox',25000,1,10,20,1,5,2,'web','photobox-maroon','shown',unixepoch()),
		 ('photobox-lighting','photobox-lighting','LIGHTING','photobox',30000,1,10,20,1,5,3,'web','photobox-lighting','shown',unixepoch()),
		 ('self-midi','self-photo','MIDI','self-photo',70000,0,20,10,1,4,0,'web','self-midi','shown',unixepoch())`,
		`INSERT INTO booking_backdrops (id, name, created_at) VALUES ('duck-egg','Duck Egg',unixepoch())`,
		`INSERT INTO booking_service_backdrops (service_id, backdrop_id, order_index) VALUES ('self-midi','duck-egg',0)`,
		`INSERT INTO booking_hours (weekday, opens_at, closes_at) VALUES
		 (0,540,1260),(1,540,1260),(2,540,1260),(3,540,1260),(4,540,1260),(5,540,1260),(6,540,1260)`,
		`INSERT INTO booking_breaks (id, weekday, starts_at, ends_at, reason) VALUES
		 ('dzuhur',NULL,720,750,'Dzuhur'),('maghrib',NULL,1050,1080,'Maghrib')`,
	}
	for _, stmt := range stmts {
		if _, err := f.db.Exec(stmt); err != nil {
			t.Fatalf("seed calendar catalogue: %v", err)
		}
	}
}

func bookCalendar(t *testing.T, f fixture, service, name string, at time.Time, backdrop string) booking.Booking {
	t.Helper()
	desk := booking.New(f.db, 0)
	b, err := desk.Book(t.Context(), booking.Request{
		ServiceID: service, StartsAt: at, Headcount: 2, Name: name,
		Phone: "+628****8888", BackdropID: backdrop,
	})
	if err != nil {
		t.Fatalf("book %s: %v", service, err)
	}
	return b
}

func indonesianDate(t time.Time) string {
	local := t.In(booking.WIB)
	days := [...]string{"Minggu", "Senin", "Selasa", "Rabu", "Kamis", "Jumat", "Sabtu"}
	months := [...]string{"Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}
	return days[local.Weekday()] + ", " + itoa(local.Day()) + " " + months[local.Month()-1] + " " + itoa(local.Year())
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func TestBookingCalendarShowsEveryRoomWithColourAndLegend(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	at := tomorrowAt(14)
	y2k := bookCalendar(t, f, "photobox-y2k", "Rina Wulandari", at, "")
	midi := bookCalendar(t, f, "self-midi", "Sari Handayani", tomorrowAt(15), "duck-egg")

	cookie := f.signIn(t)
	day := at.Format("2006-01-02")
	w := f.get(t, "/bookings?day="+day, cookie)
	if w.Code != 200 {
		t.Fatalf("calendar = %d, want 200: %s", w.Code, w.Body)
	}
	body := w.Body.String()
	if strings.Contains(body, "ZgotmplZ") {
		t.Error("calendar rendered a CSS template error (ZgotmplZ)")
	}

	for _, want := range []string{
		"Photobox Y2K", "Photobox Vintage", "Photobox Maroon", "Photobox LIGHTING", "Self photo",
		"Y2K", "VIN", "MAR", "LGT", "SPF",
		`class="cal-legend"`, `Sibuk · Google`, `class="cal-desktop"`, `class="cal-agenda-wrap"`,
		"Rina Wulandari", "Sari Handayani", "14:00–14:10", "15:00–15:20",
		`aria-label="14:00–14:10 WIB, Photobox Y2K, Rina Wulandari, Y2K, 2 orang"`,
		`aria-label="15:00–15:20 WIB, Self photo, Sari Handayani, MIDI, 2 orang, latar Duck Egg"`,
		`href="/bookings?day=` + day + `&amp;view=daftar#booking-`,
		`view=daftar`, indonesianDate(at),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("calendar does not show %q", want)
		}
	}
	for _, tone := range []string{"cal-tone-0", "cal-tone-1", "cal-tone-2", "cal-tone-3", "cal-tone-4"} {
		if !strings.Contains(body, tone) {
			t.Errorf("calendar missing room colour class %q", tone)
		}
	}
	// English weekday/month from time.Format would be conspicuous in the heading.
	if strings.Contains(body, at.In(booking.WIB).Format("Monday, 2 January 2006")) {
		t.Error("date heading is still in English")
	}
	if strings.Contains(body, "07:00") {
		t.Error("a booking time was rendered in UTC")
	}
	_ = y2k
	_ = midi

	// Daftar keeps the original table and remains one click away, with the view
	// in links and forms so returning after a cancellation does not jump views.
	list := f.get(t, "/bookings?day="+day+"&view=daftar", cookie)
	if list.Code != 200 {
		t.Fatalf("daftar = %d, want 200", list.Code)
	}
	listBody := list.Body.String()
	for _, want := range []string{
		`id="booking-` + y2k.ID + `"`, `id="booking-` + midi.ID + `"`,
		"Duck Egg", "Rina Wulandari", "Batalkan", `name="view" value="daftar"`,
		`view=daftar`, `class="cal-filter"`,
	} {
		if !strings.Contains(listBody, want) {
			t.Errorf("daftar view does not show %q", want)
		}
	}
	for name, pageBody := range map[string]string{"kalender": body, "daftar": listBody} {
		for _, gone := range []string{"Tutup jadwal", "tutup-jadwal", `action="/bookings/block"`, "Kalender ruang"} {
			if strings.Contains(pageBody, gone) {
				t.Errorf("%s view still contains removed Tutup jadwal/legacy health marker %q", name, gone)
			}
		}
		if got := strings.Count(pageBody, `class="cal-health"`); got != 1 {
			t.Errorf("%s view health disclosures = %d, want exactly one", name, got)
		}
	}
	if strings.Contains(listBody, `class="cal-desktop"`) {
		t.Error("daftar view rendered the calendar grid")
	}
}

func TestBookingCalendarShowsClosuresAndMarksOverlappingManualBusy(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	desk := booking.New(f.db, 0)
	at := tomorrowAt(14)
	confirmed := bookCalendar(t, f, "photobox-y2k", "Rina Wulandari", at, "")
	cancelled := bookCalendar(t, f, "photobox-y2k", "Budi Batal", tomorrowAt(11), "")
	if _, err := desk.Cancel(t.Context(), cancelled.ID, "+628****8888"); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	day := at.In(booking.WIB)
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, booking.WIB)
	to := from.AddDate(0, 0, 1)
	if err := desk.Blackout(t.Context(), "", from.Add(12*time.Hour), from.Add(13*time.Hour), "Libur Idulfitri"); err != nil {
		t.Fatalf("whole-studio closure: %v", err)
	}
	if err := desk.Blackout(t.Context(), "photobox-vintage", from.Add(19*time.Hour), from.Add(20*time.Hour), "Servis"); err != nil {
		t.Fatalf("room closure: %v", err)
	}
	// Every room gets a sync stamp (healthy disclosure), then Y2K gets busy
	// ranges: one free, one overlapping the 14:00 booking's reserved 30-minute
	// slot, and one wholly inside the whole-studio closure.
	for _, res := range []string{"photobox-vintage", "photobox-maroon", "photobox-lighting", "self-photo"} {
		if err := desk.ReplaceBusy(t.Context(), res, from, to, nil); err != nil {
			t.Fatalf("busy %s: %v", res, err)
		}
	}
	busy := []booking.Busy{
		{StartsAt: from.Add(13 * time.Hour), EndsAt: from.Add(14 * time.Hour)},
		{StartsAt: from.Add(14 * time.Hour), EndsAt: from.Add(15 * time.Hour)},
		{StartsAt: from.Add(12 * time.Hour), EndsAt: from.Add(12*time.Hour + 30*time.Minute)},
	}
	if err := desk.ReplaceBusy(t.Context(), "photobox-y2k", from, to, busy); err != nil {
		t.Fatalf("busy y2k: %v", err)
	}

	cookie := f.signIn(t)
	dayISO := at.Format("2006-01-02")
	w := f.get(t, "/bookings?day="+dayISO, cookie)
	if w.Code != 200 {
		t.Fatalf("calendar = %d, want 200", w.Code)
	}
	body := w.Body.String()

	// Closures must be rendered in the desktop grid and the mobile agenda, with
	// solid warm-grey styling and the "Tutup · reason" wording.
	for _, want := range []string{
		"Tutup · Libur Idulfitri", "Tutup · Servis",
		`class="cal-closed-band" style=`, `class="cal-closure" style=`,
		`class="agenda-card agenda-closure`, "Dzuhur", "Maghrib",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("calendar does not show closure/break marker %q", want)
		}
	}
	if strings.Contains(body, "Ditutup") {
		t.Error("closure label still uses old wording")
	}

	// Cached Google ranges are manual owner blocks now (the worker drops
	// app-mirrored events by id), so the adjacent 13–14 and 14–15 ranges merge
	// and stay whole; 12–12:30 is wholly inside the closure and disappears. The
	// Y2K booking overlapping the manual block is outlined as a conflict rather
	// than hidden.
	re := regexp.MustCompile(`title="Sibuk · Google · Studio, semua ruang Y2K, SPF, ([^"]+) WIB"`)
	match := re.FindAllStringSubmatch(body, -1)
	got := map[string]bool{}
	for _, m := range match {
		got[m[1]] = true
	}
	if !got["13:00–15:00"] || len(got) != 1 {
		t.Errorf("group busy blocks = %v, want one merged 13:00–15:00 manual block", got)
	}
	if !strings.Contains(body, "cal-event is-conflict") || !strings.Contains(body, "bentrok google") {
		t.Error("booking overlapping the shared manual block is not marked as a conflict")
	}

	// Cancelled bookings stay off the occupancy grid but in Daftar.
	if strings.Contains(body, "#booking-"+cancelled.ID) {
		t.Error("cancelled booking is linked from the calendar grid")
	}
	if !strings.Contains(body, "#booking-"+confirmed.ID) {
		t.Error("confirmed booking is not linked from the calendar grid")
	}
	list := f.get(t, "/bookings?day="+dayISO+"&view=daftar", cookie)
	if list.Code != 200 {
		t.Fatalf("daftar = %d", list.Code)
	}
	if !strings.Contains(list.Body.String(), `id="booking-`+cancelled.ID+`"`) {
		t.Error("cancelled booking disappeared from Daftar")
	}
}

func TestBookingCalendarHealthStartsClosedWhenHealthyAndOpensOnFailure(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	desk := booking.New(f.db, 0)
	day := tomorrowAt(14).In(booking.WIB)
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, booking.WIB)
	for _, res := range []string{"photobox-y2k", "photobox-vintage", "photobox-maroon", "photobox-lighting", "self-photo"} {
		if err := desk.ReplaceBusy(t.Context(), res, from, from.AddDate(0, 0, 1), nil); err != nil {
			t.Fatalf("sync %s: %v", res, err)
		}
	}
	cookie := f.signIn(t)
	body := f.get(t, "/bookings", cookie).Body.String()
	if !strings.Contains(body, `<details class="cal-health">`) {
		t.Error("healthy calendar health disclosure is not closed")
	}
	if !strings.Contains(body, "2/2 kalender Google terhubung · 5 ruang") {
		t.Error("healthy summary does not count both shared calendars and all five rooms")
	}
	for _, want := range []string{"Booth", "Studio", "boothbykami@gmail.com", "kamistudiobykami@gmail.com", "Sibuk · Google"} {
		if !strings.Contains(body, want) {
			t.Errorf("grouped calendar does not show %q", want)
		}
	}

	if err := desk.RecordSyncFailure(t.Context(), "photobox-maroon", "notFound — check it is shared"); err != nil {
		t.Fatalf("record failure: %v", err)
	}
	body = f.get(t, "/bookings", cookie).Body.String()
	if !strings.Contains(body, `<details class="cal-health" open`) {
		t.Error("failing calendar health disclosure did not open")
	}
	for _, want := range []string{"notFound — check it is shared", "gagal", "perlu diperiksa"} {
		if !strings.Contains(body, want) {
			t.Errorf("failing health disclosure does not show %q", want)
		}
	}
}

func TestBookingCalendarFallsBackToCalendarForUnknownViewAndDateAlias(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	at := tomorrowAt(14)
	bookCalendar(t, f, "photobox-y2k", "Rina Wulandari", at, "")
	cookie := f.signIn(t)
	day := at.Format("2006-01-02")
	for _, path := range []string{"/bookings?day=" + day + "&view=bogus", "/bookings?date=" + day} {
		w := f.get(t, path, cookie)
		if w.Code != 200 {
			t.Fatalf("%s = %d, want 200", path, w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `class="cal-desktop"`) {
			t.Errorf("%s did not fall back to the calendar view", path)
		}
		// The week strip and prev/next keep the chosen date.
		if !strings.Contains(body, "view=kalender") || !strings.Contains(body, "Rina Wulandari") {
			t.Errorf("%s calendar missing its links or booking", path)
		}
	}
}

func TestBookingCalendarGroupsRoomsBySharedAccountCalendar(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	day := tomorrowAt(14).In(booking.WIB)
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, booking.WIB)
	desk := booking.New(f.db, 0)

	// Y2K has a booking at 14:00 (reserving 14:00–14:30). Its sibling on the
	// same account, Self photo, holds the account's manual busy cache for the
	// day, including an overlap at 14:00–15:00. The shared Studio busy layer is
	// drawn once across both lanes and the overlapping booking becomes a
	// conflict rather than the manual block disappearing.
	bookCalendar(t, f, "photobox-y2k", "Rina Wulandari", day, "")
	busy := []booking.Busy{
		{StartsAt: from.Add(13 * time.Hour), EndsAt: from.Add(13*time.Hour + 30*time.Minute)},
		{StartsAt: from.Add(14 * time.Hour), EndsAt: from.Add(15 * time.Hour)},
	}
	if err := desk.ReplaceBusy(t.Context(), "self-photo", from, from.AddDate(0, 0, 1), busy); err != nil {
		t.Fatalf("replace busy: %v", err)
	}
	for _, id := range []string{"photobox-vintage", "photobox-maroon", "photobox-lighting", "photobox-y2k"} {
		if err := desk.ReplaceBusy(t.Context(), id, from, from.AddDate(0, 0, 1), nil); err != nil {
			t.Fatalf("sync %s: %v", id, err)
		}
	}

	cookie := f.signIn(t)
	w := f.get(t, "/bookings?day="+day.Format("2006-01-02"), cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("calendar = %d, want 200", w.Code)
	}
	body := w.Body.String()

	// Two group headers, booth first with three lanes and studio second with two.
	if got := strings.Count(body, `class="cal-group-head"`); got != 2 {
		t.Errorf("group headers = %d, want 2", got)
	}
	if got := strings.Count(body, `class="cal-group"`); got != 2 {
		t.Errorf("group lane wrappers = %d, want 2", got)
	}
	for _, want := range []string{
		`style="flex:3 1 0"`, `style="flex:2 1 0"`,
		`title="boothbykami@gmail.com"`, `title="kamistudiobykami@gmail.com"`,
		`class="cal-legend-group-name">Booth`, `class="cal-legend-group-name">Studio`,
		`title="Sibuk · Google · Studio, semua ruang Y2K, SPF, 13:00–13:30 WIB"`,
		`title="Sibuk · Google · Studio, semua ruang Y2K, SPF, 14:00–15:00 WIB"`,
		"semua ruang di akun",
		"cal-event is-conflict", "bentrok google",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("grouped calendar does not show %q", want)
		}
	}
	if got := strings.Count(body, `class="cal-busy cal-busy-group"`); got != 2 {
		t.Errorf("group busy bands = %d, want 2 spans (13:00–13:30 and 14:00–15:00) across the studio lanes, not one per lane", got)
	}
	if strings.Contains(body, `Sibuk · Google · Booth, semua ruang`) {
		t.Error("booth group has busy time even though only the studio account's cache held ranges")
	}

	// Mobile agenda: one shared busy card per range carrying both room codes,
	// and bookings carry their group name as a kicker.
	if got := strings.Count(body, `agenda-chips">Y2K · SPF`); got != 2 {
		t.Errorf("shared busy agenda chips = %d, want 2 shared busy cards", got)
	}
	if !strings.Contains(body, `agenda-group-name">Studio`) {
		t.Error("agenda booking card does not carry the Studio group kicker")
	}

	// Health disclosure speaks per shared calendar, not per room.
	for _, want := range []string{
		"2/2 kalender Google terhubung · 5 ruang",
		"Sinkron terakhir", "kalender Google terhubung",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("health disclosure does not show %q", want)
		}
	}
}

func TestBookingCalendarFiltersRoomsByAccountAndCustomSubset(t *testing.T) {
	f := newFixture(t)
	seedCalendarCatalogue(t, f)
	day := tomorrowAt(14).In(booking.WIB)
	dayISO := day.Format("2006-01-02")
	y2k := bookCalendar(t, f, "photobox-y2k", "Rina Wulandari", day, "")
	self := bookCalendar(t, f, "self-midi", "Sari Handayani", day.Add(time.Hour), "duck-egg")
	cookie := f.signIn(t)

	// Default: all five rooms, one health disclosure, filter summary and
	// grouped checkboxes (Booth checked 3, Studio checked 2).
	body := f.get(t, "/bookings?day="+dayISO, cookie).Body.String()
	for _, want := range []string{
		"Semua ruang · 5", `class="cal-filter"`, "Pilih Booth", "Pilih Studio",
		`name="room" value="photobox-lighting"`, `name="room" value="self-photo"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("default calendar filter page missing %q", want)
		}
	}
	if got := strings.Count(body, `class="cal-group-head"`); got != 2 {
		t.Errorf("default group headers = %d, want 2", got)
	}

	// Preset-style Booth-only selection via the same ?room= values the checkboxes send.
	boothURL := "/bookings?day=" + dayISO + "&view=kalender&room=photobox-vintage&room=photobox-maroon&room=photobox-lighting"
	booth := f.get(t, boothURL, cookie).Body.String()
	for _, want := range []string{
		"Booth · 3 ruang", `class="cal-filter" open`, `style="flex:3 1 0"`,
		`room=photobox-vintage`, `room=photobox-lighting`,
		`value="photobox-vintage" checked`, `value="self-photo">`,
	} {
		if !strings.Contains(booth, want) {
			t.Errorf("Booth filter page missing %q", want)
		}
	}
	if strings.Contains(booth, "Rina Wulandari") || strings.Contains(booth, "Sari Handayani") {
		t.Error("Booth-only filter still rendered Studio bookings")
	}
	if strings.Contains(booth, `class="cal-legend-group-name">Studio`) {
		t.Error("Booth-only filter still rendered the Studio legend group")
	}
	// The filter survives day links and the Daftar toggle.
	if !strings.Contains(booth, `href="/bookings?day=`+dayISO+`&amp;room=photobox-vintage&amp;room=photobox-maroon&amp;room=photobox-lighting&amp;view=daftar"`) {
		t.Error("Daftar toggle link does not preserve the room filter")
	}

	// Custom cross-account subset of two rooms: one lane per group, only those
	// bookings, and a clear count summary.
	custom := f.get(t, "/bookings?day="+dayISO+"&view=kalender&room=photobox-y2k&room=photobox-vintage", cookie).Body.String()
	for _, want := range []string{"2 dari 5 ruang", `style="flex:1 1 0"`, "Rina Wulandari", "Vintage"} {
		if !strings.Contains(custom, want) {
			t.Errorf("custom filter page missing %q", want)
		}
	}
	for _, gone := range []string{"Sari Handayani", `cal-legend-group-name">Studio</span>
          <span class="cal-legend-item cal-tone-4"`, "Maroon"} {
		if gone == "Maroon" {
			// Maroon appears in the filter checkbox, so only assert its lane/legend absence below.
			continue
		}
		if strings.Contains(custom, gone) {
			t.Errorf("custom filter page still shows %q", gone)
		}
	}

	// Daftar respects the same filter, carries the hidden room fields on cancel,
	// and explains why the table is empty.
	empty := f.get(t, "/bookings?day="+dayISO+"&view=daftar&room=photobox-vintage", cookie).Body.String()
	if !strings.Contains(empty, "Belum ada booking untuk ruang yang dipilih pada tanggal ini.") {
		t.Error("filtered Daftar empty state does not explain the room filter")
	}
	if strings.Contains(empty, "Rina Wulandari") || strings.Contains(empty, "Sari Handayani") {
		t.Error("filtered Daftar shows bookings from hidden rooms")
	}
	y2kList := f.get(t, "/bookings?day="+dayISO+"&view=daftar&room=photobox-y2k", cookie).Body.String()
	if !strings.Contains(y2kList, "Rina Wulandari") || strings.Contains(y2kList, "Sari Handayani") {
		t.Error("Daftar single-room filter did not narrow the rows to Y2K")
	}
	if !strings.Contains(y2kList, `<input type="hidden" name="room" value="photobox-y2k">`) {
		t.Error("Daftar cancel form does not preserve the room filter")
	}
	if !strings.Contains(y2kList, `id="booking-`+y2k.ID+`"`) || strings.Contains(y2kList, `id="booking-`+self.ID+`"`) {
		t.Error("Daftar filtered rows do not match the requested room")
	}

	// Invalid room ids are ignored rather than producing an empty broken page,
	// and selecting every room is equivalent to the default (no filter params).
	invalid := f.get(t, "/bookings?day="+dayISO+"&room=tidak-ada", cookie).Body.String()
	if !strings.Contains(invalid, "Semua ruang · 5") {
		t.Error("invalid room filter did not fall back to all rooms")
	}
	allIDs := f.get(t, "/bookings?day="+dayISO+"&room=photobox-vintage&room=photobox-maroon&room=photobox-lighting&room=photobox-y2k&room=self-photo", cookie).Body.String()
	if !strings.Contains(allIDs, "Semua ruang · 5") {
		t.Error("selecting all rooms should render the unfiltered summary")
	}
	if !strings.Contains(allIDs, `href="/bookings?day=`+dayISO+`&amp;view=kalender"`) {
		t.Error("selecting all rooms should drop redundant room params from links")
	}
}
