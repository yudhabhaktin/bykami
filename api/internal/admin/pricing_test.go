package admin_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// seedPricingFixture extends seedBookingCatalogue with a second Basic package
// (for reordering), a quote-only chat package and the full group hierarchy the
// pricing section reads.
func seedPricingFixture(t *testing.T, f fixture) {
	t.Helper()
	seedBookingCatalogue(t, f.db)
	stmts := []string{
		`INSERT INTO catalog_packages
		   (id, group_id, name, description, prints_included, order_index, created_at, updated_at)
		 VALUES ('self-mini', 'self-basic', 'MINI', 'Untuk berdua', 1, 0, unixepoch(), unixepoch())`,
		`INSERT INTO booking_services
		   (id, resource_id, name, service_line, price_idr, price_per_person,
		    duration_minutes, buffer_minutes, headcount_min, headcount_max,
		    package_id, price_display, created_at)
		 VALUES ('self-mini', 'self-photo', 'MINI', 'self-photo', 45000, 0,
		         5, 25, 1, 2, 'self-mini', 'shown', unixepoch())`,
		`INSERT INTO booking_resources (id, name, created_at)
		 VALUES ('photographer', 'Fotografer', unixepoch())`,
		`INSERT INTO catalog_packages
		   (id, group_id, name, description, prints_included, order_index, created_at, updated_at)
		 VALUES ('fotografer-studio', 'outdoor-studio', 'Fotografer Studio',
		         'Sesi foto dengan fotografer di studio', NULL, 0, unixepoch(), unixepoch())`,
		`INSERT INTO booking_services
		   (id, resource_id, name, service_line, price_idr, price_per_person,
		    duration_minutes, buffer_minutes, headcount_min, headcount_max,
		    booking_mode, package_id, price_display, created_at)
		 VALUES ('fotografer-studio', 'photographer', 'Fotografer Studio',
		         'outdoor-photographer', 350000, 0, 60, 0, 1, 30,
		         'chat', 'fotografer-studio', 'quote', unixepoch())`,
	}
	for _, s := range stmts {
		if _, err := f.db.Exec(s); err != nil {
			t.Fatalf("seed pricing fixture: %v", err)
		}
	}
}

func catalogRevision(t *testing.T, f fixture) string {
	t.Helper()
	var rev int64
	if err := f.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM catalog_changes`).Scan(&rev); err != nil {
		t.Fatalf("catalog revision: %v", err)
	}
	return itoa64(rev)
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func signInNonManager(t *testing.T, f fixture) string {
	t.Helper()
	pw, err := f.auth.Add(context.Background(), "kasir-harga")
	if err != nil {
		t.Fatalf("add non-manager: %v", err)
	}
	if _, err := f.db.Exec(`UPDATE admin_credentials SET must_change = 0 WHERE label = 'kasir-harga'`); err != nil {
		t.Fatalf("clear must_change: %v", err)
	}
	w := f.post(t, "/login", url.Values{"username": {"kasir-harga"}, "password": {pw}}, "")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("non-manager login = %d", w.Code)
	}
	for _, ck := range w.Result().Cookies() {
		if ck.Name == cookieName {
			return ck.Value
		}
	}
	t.Fatal("no cookie for non-manager")
	return ""
}

func pricingForm(rev string, overrides url.Values) url.Values {
	form := url.Values{
		"rev":              {rev},
		"name":             {"MIDI"},
		"description":      {"Untuk grup kecil"},
		"prints":           {"2"},
		"price":            {"70000"},
		"price_per_person": {"0"},
		"price_display":    {"shown"},
		"duration_minutes": {"20"},
		"headcount_min":    {"3"},
		"headcount_max":    {"4"},
		"reason":           {""},
	}
	for k, v := range overrides {
		if len(v) == 0 {
			delete(form, k)
		} else {
			form[k] = v
		}
	}
	return form
}

func TestMasterDataPricingSectionReadAndStaffReadOnly(t *testing.T) {
	f := newFixture(t)
	seedPricingFixture(t, f)
	manager := f.signIn(t)

	w := f.get(t, "/master-data", manager)
	if w.Code != http.StatusOK {
		t.Fatalf("master data = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`id="paket-harga"`, `id="background"`, "Paket &amp; harga", "revisi #0",
		"Self Photo", "Basic", "Photobox", "Harga photobox berlaku per orang.",
		"Di studio", "Fotografer Studio", "Harga acuan internal (tidak tampil di website)",
		"Tanya harga", "Rp 350.000",
		"Rp 70.000", "Rp 30.000 /orang", "Ubah paket &amp; harga", "Simpan",
		"Konfirmasi harga", "Nonaktifkan paket", "Riwayat harga",
		`action="/master-data/packages/self-midi"`,
		`action="/master-data/packages/self-midi/confirm"`,
		`action="/master-data/packages/self-midi/active"`,
		`action="/master-data/publish"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("manager master data missing %q", want)
		}
	}
	if strings.Contains(body, "<script") {
		t.Error("master data page contains a script tag")
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("master data lost CSP: %q", csp)
	}

	staff := signInNonManager(t, f)
	w = f.get(t, "/master-data", staff)
	if w.Code != http.StatusOK {
		t.Fatalf("staff master data = %d", w.Code)
	}
	staffBody := w.Body.String()
	for _, want := range []string{
		"Hanya manager yang bisa mengubah harga.", "Paket &amp; harga", "MIDI", "Fotografer Studio",
	} {
		if !strings.Contains(staffBody, want) {
			t.Errorf("staff master data missing %q", want)
		}
	}
	for _, forbidden := range []string{
		`action="/master-data/packages/self-midi"`,
		`action="/master-data/packages/self-midi/confirm"`,
		`action="/master-data/packages/self-midi/move"`,
		`action="/master-data/packages/self-midi/active"`,
		`action="/master-data/publish"`,
		"Konfirmasi harga",
	} {
		if strings.Contains(staffBody, forbidden) {
			t.Errorf("staff master data shows manager control %q", forbidden)
		}
	}
	// Backdrops remain staff-editable as before.
	if !strings.Contains(staffBody, `action="/master-data/backdrops"`) {
		t.Error("staff lost the existing backdrop form")
	}

	// Every pricing mutation route refuses a non-manager.
	csrf := csrfFrom(t, staffBody)
	rev := catalogRevision(t, f)
	for _, path := range []string{
		"/master-data/packages/self-midi",
		"/master-data/packages/self-midi/confirm",
		"/master-data/packages/self-midi/move",
		"/master-data/packages/self-midi/active",
		"/master-data/publish",
	} {
		form := pricingForm(rev, url.Values{"price": {"80000"}})
		form.Set("csrf", csrf)
		form.Set("dir", "up")
		form.Set("active", "0")
		w := f.post(t, path, form, staff)
		if w.Code != http.StatusForbidden {
			t.Errorf("staff POST %s = %d, want 403", path, w.Code)
		}
	}
	var price int
	f.db.QueryRow(`SELECT price_idr FROM booking_services WHERE id = 'self-midi'`).Scan(&price)
	if price != 70_000 {
		t.Errorf("staff mutation changed price to %d", price)
	}
}

func TestMasterDataPriceChangeConfirmationAuditAndVerification(t *testing.T) {
	f := newFixture(t)
	seedPricingFixture(t, f)
	manager := f.signIn(t)
	page := f.get(t, "/master-data", manager).Body.String()
	csrf := csrfFrom(t, page)
	rev := catalogRevision(t, f)

	// First POST only previews: price and audit log stay untouched.
	form := pricingForm(rev, url.Values{"price": {"75.000"}, "reason": {"harga naik"}})
	form.Set("csrf", csrf)
	resp := f.post(t, "/master-data/packages/self-midi", form, manager)
	if resp.Code != http.StatusOK {
		t.Fatalf("preview response = %d, want 200 confirm view: %s", resp.Code, resp.Body.String())
	}
	body := resp.Body.String()
	for _, want := range []string{
		"Ubah harga MIDI?", "Rp 70.000", "Rp 75.000", "7%",
		"Berlaku untuk booking baru mulai sekarang.",
		"tetap memakai harga saat booking",
		"Ya, ubah harga", "Batal",
		`name="confirm" value="1"`, `name="price" value="75000"`,
		`name="rev" value="` + rev + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation card missing %q", want)
		}
	}
	var price int
	var changes int
	f.db.QueryRow(`SELECT price_idr FROM booking_services WHERE id = 'self-midi'`).Scan(&price)
	f.db.QueryRow(`SELECT COUNT(*) FROM catalog_changes`).Scan(&changes)
	if price != 70_000 || changes != 0 {
		t.Fatalf("preview wrote data: price=%d changes=%d", price, changes)
	}

	// Confirmed POST saves price, writes a price audit row and verifies.
	form.Set("confirm", "1")
	resp = f.post(t, "/master-data/packages/self-midi", form, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("confirmed save = %d, want 303: %s", resp.Code, resp.Body.String())
	}
	_, q := redirectQuery(t, resp)
	if q.Get("ok") == "" || q.Get("pkg") != "self-midi" || q.Get("sec") != "harga" {
		t.Errorf("confirmed redirect query = %v", q)
	}
	f.db.QueryRow(`SELECT price_idr FROM booking_services WHERE id = 'self-midi'`).Scan(&price)
	if price != 75_000 {
		t.Errorf("saved price = %d, want 75000", price)
	}
	var kind, op, reason string
	if err := f.db.QueryRow(`SELECT kind, operator, reason FROM catalog_changes ORDER BY id DESC LIMIT 1`).
		Scan(&kind, &op, &reason); err != nil {
		t.Fatal(err)
	}
	if kind != "price" || op != operatorLabel || reason != "harga naik" {
		t.Errorf("audit row = %q/%q/%q", kind, op, reason)
	}
	svc, err := booking.New(f.db, 0).Service(t.Context(), "self-midi")
	if err != nil {
		t.Fatal(err)
	}
	if svc.PriceIDR != 75_000 || svc.PriceStatus != booking.PriceStatusVerified {
		t.Errorf("service after save = %+v", svc)
	}

	// The reloaded page shows verified state and the audit history.
	after := f.get(t, "/master-data", manager).Body.String()
	for _, want := range []string{"terverifikasi", "Rp 70.000 → Rp 75.000", "yudha", "harga naik"} {
		if !strings.Contains(after, want) {
			t.Errorf("master data after save missing %q", want)
		}
	}

	// A >50% drop or a sub-Rp 5.000 price shows the warning in the card.
	rev = catalogRevision(t, f)
	form = pricingForm(rev, url.Values{"price": {"30000"}, "price_per_person": {"1"}})
	form.Set("csrf", csrf)
	resp = f.post(t, "/master-data/packages/self-midi", form, manager)
	if resp.Code != http.StatusOK {
		t.Fatalf("warning preview = %d", resp.Code)
	}
	if b := resp.Body.String(); !strings.Contains(b, "50%") || !strings.Contains(b, "Rp 5.000") {
		t.Errorf("warning confirmation missing threshold text: %s", b)
	}

	// Price bounds and formatting validation redirect with a clear error.
	bad := pricingForm(rev, url.Values{"price": {"500"}})
	bad.Set("csrf", csrf)
	resp = f.post(t, "/master-data/packages/self-midi", bad, manager)
	_, q = redirectQuery(t, resp)
	if q.Get("err") != "Harga minimal Rp 1.000." {
		t.Errorf("low price err = %q", q.Get("err"))
	}
	nonNumber := pricingForm(rev, url.Values{"price": {"abc"}})
	nonNumber.Set("csrf", csrf)
	resp = f.post(t, "/master-data/packages/self-midi", nonNumber, manager)
	_, q = redirectQuery(t, resp)
	if !strings.Contains(q.Get("err"), "angka rupiah") {
		t.Errorf("non-number price err = %q", q.Get("err"))
	}

	// Stale revision is refused and writes nothing.
	stale := pricingForm("0", url.Values{"price": {"76000"}, "confirm": {"1"}})
	stale.Set("csrf", csrf)
	resp = f.post(t, "/master-data/packages/self-midi", stale, manager)
	_, q = redirectQuery(t, resp)
	if q.Get("err") != "Data sudah diubah orang lain — muat ulang." {
		t.Errorf("stale err = %q", q.Get("err"))
	}
	f.db.QueryRow(`SELECT price_idr FROM booking_services WHERE id = 'self-midi'`).Scan(&price)
	if price != 75_000 {
		t.Errorf("stale save changed price to %d", price)
	}

	// The separate Konfirmasi button confirms an untouched package.
	rev = catalogRevision(t, f)
	confirmForm := url.Values{"csrf": {csrf}, "rev": {rev}}
	resp = f.post(t, "/master-data/packages/photobox-y2k/confirm", confirmForm, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("confirm price = %d, want 303", resp.Code)
	}
	_, q = redirectQuery(t, resp)
	if !strings.Contains(q.Get("ok"), "dikonfirmasi") {
		t.Errorf("confirm ok = %q", q.Get("ok"))
	}
	f.db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "confirm" {
		t.Errorf("confirm audit kind = %q", kind)
	}
	svc, _ = booking.New(f.db, 0).Service(t.Context(), "photobox-y2k")
	if svc.PriceStatus != booking.PriceStatusVerified || svc.PriceIDR != 30_000 {
		t.Errorf("confirmed package = %+v", svc)
	}

	// CSRF is required on every pricing POST.
	for _, path := range []string{
		"/master-data/packages/self-midi",
		"/master-data/packages/self-midi/confirm",
		"/master-data/packages/self-midi/move",
		"/master-data/packages/self-midi/active",
		"/master-data/publish",
	} {
		w := f.post(t, path, url.Values{"price": {"100000"}}, manager)
		if w.Code != http.StatusForbidden {
			t.Errorf("POST %s without csrf = %d, want 403", path, w.Code)
		}
	}
}

func TestMasterDataDetailsOrderActiveAndChatDisplay(t *testing.T) {
	f := newFixture(t)
	seedPricingFixture(t, f)
	manager := f.signIn(t)
	page := f.get(t, "/master-data", manager).Body.String()
	csrf := csrfFrom(t, page)
	rev := catalogRevision(t, f)

	// Details edit saves immediately without marking the price verified.
	details := pricingForm(rev, url.Values{
		"name": {"MIDI Baru"}, "description": {"Deskripsi baru"}, "prints": {""},
		"duration_minutes": {"25"}, "headcount_min": {"2"}, "headcount_max": {"5"},
		"reason": {"detail baru"},
	})
	details.Set("csrf", csrf)
	resp := f.post(t, "/master-data/packages/self-midi", details, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("details save = %d, want 303: %s", resp.Code, resp.Body.String())
	}
	var kind string
	f.db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "details" {
		t.Errorf("details audit kind = %q", kind)
	}
	svc, err := booking.New(f.db, 0).Service(t.Context(), "self-midi")
	if err != nil {
		t.Fatal(err)
	}
	if svc.Name != "MIDI Baru" || svc.Description != "Deskripsi baru" || svc.PrintsIncluded != nil ||
		svc.DurationMinutes != 25 || svc.HeadcountMin != 2 || svc.HeadcountMax != 5 ||
		svc.PriceStatus != booking.PriceStatusUnverified {
		t.Errorf("details save = %+v", svc)
	}
	// The backdrop section reads the new package name too.
	if body := f.get(t, "/master-data", manager).Body.String(); !strings.Contains(body, "MIDI Baru") {
		t.Error("package rename not reflected on master data")
	}

	// Ordering within a group.
	rev = catalogRevision(t, f)
	move := url.Values{"csrf": {csrf}, "rev": {rev}, "dir": {"up"}}
	resp = f.post(t, "/master-data/packages/self-midi/move", move, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("move = %d: %s", resp.Code, resp.Body.String())
	}
	_, q := redirectQuery(t, resp)
	if !strings.Contains(q.Get("ok"), "Urutan") {
		t.Errorf("move ok = %q", q.Get("ok"))
	}
	var firstID string
	f.db.QueryRow(`SELECT id FROM catalog_packages WHERE group_id = 'self-basic' ORDER BY order_index, id LIMIT 1`).Scan(&firstID)
	if firstID != "self-midi" {
		t.Errorf("first basic package after move = %q, want self-midi", firstID)
	}
	rev = catalogRevision(t, f)
	move.Set("rev", rev)
	resp = f.post(t, "/master-data/packages/self-midi/move", move, manager)
	_, q = redirectQuery(t, resp)
	if q.Get("err") != "Paket sudah di urutan paling atas." {
		t.Errorf("edge err = %q", q.Get("err"))
	}

	// Deactivate/reactivate.
	rev = catalogRevision(t, f)
	active := url.Values{"csrf": {csrf}, "rev": {rev}, "active": {"0"}}
	resp = f.post(t, "/master-data/packages/self-midi/active", active, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("deactivate = %d", resp.Code)
	}
	svc, _ = booking.New(f.db, 0).Service(t.Context(), "self-midi")
	if svc.Active {
		t.Error("package still active after deactivate")
	}
	body := f.get(t, "/master-data", manager).Body.String()
	if !strings.Contains(body, "nonaktif") || !strings.Contains(body, "Aktifkan paket") {
		t.Error("inactive package not marked on master data")
	}

	// Non-chat packages cannot be switched to quote.
	rev = catalogRevision(t, f)
	badDisplay := pricingForm(rev, url.Values{"price_display": {"quote"}})
	badDisplay.Set("csrf", csrf)
	resp = f.post(t, "/master-data/packages/self-midi", badDisplay, manager)
	_, q = redirectQuery(t, resp)
	if q.Get("err") != "Paket booking online hanya bisa menampilkan harga." {
		t.Errorf("locked display err = %q", q.Get("err"))
	}

	// Chat package display: shown needs confirmation and saves a public price.
	rev = catalogRevision(t, f)
	chatEdit := url.Values{
		"csrf": {csrf}, "rev": {rev},
		"name": {"Fotografer Studio"}, "description": {"Sesi foto dengan fotografer di studio"},
		"prints": {""}, "price": {"350000"}, "price_per_person": {"0"},
		"price_display": {"shown"}, "duration_minutes": {"60"},
		"headcount_min": {"1"}, "headcount_max": {"30"}, "reason": {"tampilkan"},
	}
	resp = f.post(t, "/master-data/packages/fotografer-studio", chatEdit, manager)
	if resp.Code != http.StatusOK {
		t.Fatalf("chat display preview = %d, want 200 confirm: %s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), "Ubah harga Fotografer Studio?") {
		t.Error("chat display change did not show confirmation")
	}
	chatEdit.Set("confirm", "1")
	resp = f.post(t, "/master-data/packages/fotografer-studio", chatEdit, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("chat display confirm = %d: %s", resp.Code, resp.Body.String())
	}
	chat, err := booking.New(f.db, 0).Service(t.Context(), "fotografer-studio")
	if err != nil {
		t.Fatal(err)
	}
	if chat.PriceDisplay != booking.DisplayShown || chat.PriceStatus != booking.PriceStatusVerified || chat.PriceIDR != 350_000 {
		t.Errorf("chat shown save = %+v", chat)
	}

	// Switch back to quote with a changed internal reference price.
	rev = catalogRevision(t, f)
	chatEdit.Set("rev", rev)
	chatEdit.Set("price", "400000")
	chatEdit.Set("price_display", "quote")
	chatEdit.Del("confirm")
	resp = f.post(t, "/master-data/packages/fotografer-studio", chatEdit, manager)
	if resp.Code != http.StatusOK {
		t.Fatalf("chat quote preview = %d", resp.Code)
	}
	chatEdit.Set("confirm", "1")
	resp = f.post(t, "/master-data/packages/fotografer-studio", chatEdit, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("chat quote confirm = %d: %s", resp.Code, resp.Body.String())
	}
	chat, _ = booking.New(f.db, 0).Service(t.Context(), "fotografer-studio")
	if chat.PriceDisplay != booking.DisplayQuote || chat.PriceStatus != booking.PriceStatusQuote || chat.PriceIDR != 400_000 {
		t.Errorf("chat quote save = %+v", chat)
	}
}

func TestMasterDataShowsUpcomingBookingWarnings(t *testing.T) {
	f := newFixture(t)
	seedPricingFixture(t, f)
	bookCalendar(t, f, "self-midi", "Rina", tomorrowAt(14), "duck-egg")

	manager := f.signIn(t)
	body := f.get(t, "/master-data", manager).Body.String()
	if !strings.Contains(body, "1 booking mendatang") {
		t.Error("master data does not show the upcoming booking count")
	}

	// Narrow the headcount band so the existing future booking sits outside it:
	// the page warns without blocking the edit.
	csrf := csrfFrom(t, body)
	rev := catalogRevision(t, f)
	form := pricingForm(rev, url.Values{
		"name": {"MIDI"}, "description": {"Untuk grup kecil"}, "prints": {"2"},
		"price": {"70000"}, "price_per_person": {"0"}, "price_display": {"shown"},
		"duration_minutes": {"20"}, "headcount_min": {"3"}, "headcount_max": {"3"},
	})
	form.Set("csrf", csrf)
	resp := f.post(t, "/master-data/packages/self-midi", form, manager)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("headcount edit = %d: %s", resp.Code, resp.Body.String())
	}
	after := f.get(t, "/master-data", manager).Body.String()
	if !strings.Contains(after, "1 booking mendatang di luar kapasitas 3–3 orang") {
		t.Error("master data does not warn about future bookings outside the new headcount band")
	}
}

func TestCatalogPublishing(t *testing.T) {
	f := newFixture(t)
	seedPricingFixture(t, f)
	manager := f.signIn(t)
	var calls atomic.Int32
	var failed atomic.Bool
	var revision atomic.Value
	revision.Store("unavailable")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog-version.txt" {
			io.WriteString(w, revision.Load().(string)+"\n")
			return
		}
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/repos/yudhabhaktin/bykami/actions/workflows/deploy.yml/dispatches" ||
			string(b) != `{"ref":"main"}` || r.Header.Get("Accept") != "application/vnd.github+json" ||
			r.Header.Get("Authorization") != "Bearer "+t.Name() {
			t.Error("invalid workflow dispatch")
		}
		if failed.Load() {
			http.Error(w, t.Name(), 503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	f.console.Publishing = admin.Publishing{StudioURL: server.URL, GitHubBase: server.URL}
	page := func(want string) string {
		t.Helper()
		body := f.get(t, "/master-data", manager).Body.String()
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
		return body
	}
	csrf := csrfFrom(t, page("Revisi website belum terbaca"))
	post := func(path string, form url.Values, field, want string, count int32) {
		t.Helper()
		form.Set("csrf", csrf)
		form.Set("rev", catalogRevision(t, f))
		resp := f.post(t, "/master-data/"+path, form, manager)
		_, q := redirectQuery(t, resp)
		if !strings.Contains(q.Get(field), want) || strings.Contains(q.Encode(), t.Name()) || calls.Load() != count {
			t.Fatalf("%s expected %q after %d calls, got %d calls", path, want, count, calls.Load())
		}
	}
	post("publish", url.Values{}, "err", "belum dikonfigurasi", 0)
	const pkg = "packages/self-midi"
	post(pkg+"/confirm", url.Values{}, "ok", "sinkronisasi otomatis", 0)
	revision.Store(catalogRevision(t, f))
	page("Website sudah memakai revisi #")
	f.console.Publishing.Token = t.Name()
	revision.Store("99")
	page("Website masih revisi #99")
	post("publish", url.Values{}, "ok", "Permintaan terbit dikirim", 1)
	post(pkg, pricingForm("", url.Values{"price": {"invalid"}}), "err", "rupiah", 1)
	form := pricingForm(catalogRevision(t, f), url.Values{"price": {"75000"}, "csrf": {csrf}})
	preview := f.post(t, "/master-data/"+pkg, form, manager)
	if preview.Code != 200 || calls.Load() != 1 || !strings.Contains(preview.Body.String(), "±3–5 menit") {
		t.Fatal("unexpected preview or dispatch")
	}
	form.Set("confirm", "1")
	post(pkg, form, "ok", "±3–5 menit", 2)
	form.Set("name", "MIDI Baru")
	post(pkg, form, "ok", "disimpan", 3)
	post(pkg+"/move", url.Values{"dir": {"up"}}, "ok", "Urutan", 4)
	post(pkg+"/active", url.Values{"active": {"0"}}, "ok", "dinonaktifkan", 5)
	post(pkg+"/active", url.Values{"active": {"0"}}, "ok", "tidak berubah", 5)
	failed.Store(true)
	post("publish", url.Values{}, "err", "terbit gagal", 6)
	post(pkg+"/confirm", url.Values{}, "ok", "dikonfirmasi. Permintaan terbit gagal", 7)
}
