package admin_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

func redirectQuery(t *testing.T, w *httptest.ResponseRecorder) (string, url.Values) {
	t.Helper()
	loc := w.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location %q: %v", loc, err)
	}
	return u.Path + "#" + u.Fragment, u.Query()
}

func TestMasterDataListsBackdropsAndPackages(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	cookie := f.signIn(t)

	w := f.get(t, "/master-data", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("master data = %d, want 200", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"Master data", "Katalog background", "Duck Egg", "duck-egg",
		"Self photo", "MIDI", "Photobox", "Tanpa background",
		`id="pkg-self-midi"`, `id="pkg-photobox-y2k"`, "1 pilihan",
		"Semua background aktif sudah dipakai.",
		`action="/master-data/backdrops"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("master data does not show %q", want)
		}
	}
	if strings.Contains(body, "<script") {
		t.Error("master data page contains a script tag")
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("master data lost the console CSP: %q", csp)
	}
}

func TestMasterDataAddRenameDeactivateAndOldBookings(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	cookie := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/master-data", cookie).Body.String())

	// Old booking taken against Duck Egg; renaming must update what the admin
	// calendar shows for it.
	at := tomorrowAt(14)
	bookCalendar(t, f, "self-midi", "Rina", at, "duck-egg")

	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf", csrf)
		return f.post(t, path, form, cookie)
	}

	resp := post("/master-data/backdrops", url.Values{"name": {"  Burgundy "}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("add = %d, want 303", resp.Code)
	}
	if _, q := redirectQuery(t, resp); q.Get("ok") != "Burgundy ditambahkan." {
		t.Errorf("add redirect = %v", q)
	}
	var name string
	var active int
	if err := f.db.QueryRow(`SELECT name, active FROM booking_backdrops WHERE id = 'burgundy'`).Scan(&name, &active); err != nil {
		t.Fatalf("added row: %v", err)
	}
	if name != "Burgundy" || active != 1 {
		t.Errorf("added row = (%q, %d), want trimmed active Burgundy", name, active)
	}

	resp = post("/master-data/backdrops", url.Values{"name": {"BURGUNDY"}})
	if _, q := redirectQuery(t, resp); q.Get("err") != "Nama background sudah dipakai." {
		t.Errorf("duplicate err = %q", q.Get("err"))
	}
	resp = post("/master-data/backdrops", url.Values{"name": {"  "}})
	if _, q := redirectQuery(t, resp); q.Get("err") != "Nama wajib diisi." {
		t.Errorf("blank err = %q", q.Get("err"))
	}
	resp = post("/master-data/backdrops", url.Values{"name": {strings.Repeat("x", 41)}})
	if _, q := redirectQuery(t, resp); q.Get("err") != "Nama background maksimal 40 karakter." {
		t.Errorf("long err = %q", q.Get("err"))
	}
	var count int
	f.db.QueryRow(`SELECT COUNT(*) FROM booking_backdrops`).Scan(&count)
	if count != 2 {
		t.Errorf("catalogue rows = %d, want 2 after rejected adds", count)
	}

	resp = post("/master-data/backdrops/duck-egg/rename", url.Values{"name": {"Wedding Red"}})
	if _, q := redirectQuery(t, resp); q.Get("ok") != "Nama background disimpan." {
		t.Errorf("rename redirect = %v", q)
	}
	day := at.Format("2006-01-02")
	if body := f.get(t, "/bookings?day="+day, cookie).Body.String(); !strings.Contains(body, "Wedding Red") {
		t.Error("old booking still renders the old backdrop name after a rename")
	}
	resp = post("/master-data/backdrops/duck-egg/rename", url.Values{"name": {"burgundy"}})
	if _, q := redirectQuery(t, resp); q.Get("err") != "Nama background sudah dipakai." {
		t.Errorf("rename conflict = %q", q.Get("err"))
	}

	// Unused wall deactivates directly.
	resp = post("/master-data/backdrops/burgundy/active", url.Values{"active": {"0"}})
	if _, q := redirectQuery(t, resp); q.Get("ok") != "Burgundy dinonaktifkan." {
		t.Errorf("deactivate redirect = %v", q)
	}
	resp = post("/master-data/backdrops", url.Values{"name": {"burgundy"}})
	if _, q := redirectQuery(t, resp); q.Get("err") != `Nama sudah dipakai oleh "Burgundy" (nonaktif) — aktifkan saja.` {
		t.Errorf("inactive name clash = %q", q.Get("err"))
	}
	resp = post("/master-data/backdrops/burgundy/active", url.Values{"active": {"1"}})
	if _, q := redirectQuery(t, resp); q.Get("ok") != "Burgundy diaktifkan." {
		t.Errorf("reactivate redirect = %v", q)
	}

	// A wall in use needs the confirmation step, and cancelling changes nothing.
	resp = post("/master-data/backdrops/duck-egg/active", url.Values{"active": {"0"}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("deactivate in use = %d", resp.Code)
	}
	loc := resp.Header().Get("Location")
	if !strings.Contains(loc, "confirm=nonaktif") || !strings.Contains(loc, "id=duck-egg") {
		t.Fatalf("deactivate in use redirect = %q, want confirm query", loc)
	}
	parsed, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse confirm Location: %v", err)
	}
	confirmResp := f.get(t, parsed.Path+"?"+parsed.RawQuery, cookie)
	confirmBody := confirmResp.Body.String()
	if confirmResp.Code != 200 || !strings.Contains(confirmBody, "Nonaktifkan Wedding Red?") || !strings.Contains(confirmBody, "Dipakai di 1 paket") {
		t.Errorf("confirmation step (%d, %s) does not name the backdrop and its usage; has confirm=%v has usage=%v", confirmResp.Code, loc, strings.Contains(confirmBody, "Nonaktifkan Wedding Red?"), strings.Contains(confirmBody, "Dipakai di 1 paket"))
	}
	f.db.QueryRow(`SELECT active FROM booking_backdrops WHERE id = 'duck-egg'`).Scan(&active)
	if active != 1 {
		t.Fatal("backdrop was deactivated before confirmation")
	}
	resp = post("/master-data/backdrops/duck-egg/active", url.Values{"active": {"0"}, "confirm": {"1"}})
	if _, q := redirectQuery(t, resp); q.Get("ok") != "Wedding Red dinonaktifkan." {
		t.Errorf("confirmed deactivate redirect = %v", q)
	}
	svc, err := booking.New(f.db, 0).Service(t.Context(), "self-midi")
	if err != nil {
		t.Fatalf("service: %v", err)
	}
	if len(svc.Backdrops) != 0 {
		t.Errorf("inactive backdrop is still offered by Service: %+v", svc.Backdrops)
	}
	page := f.get(t, "/master-data", cookie).Body.String()
	if !strings.Contains(page, "nonaktif — tersembunyi") {
		t.Error("inactive package option is not marked hidden on master data")
	}
}

func TestMasterDataPackageOrderingThroughTheForm(t *testing.T) {
	f := newFixture(t)
	seedBookingCatalogue(t, f.db)
	cookie := f.signIn(t)
	body := f.get(t, "/master-data", cookie).Body.String()
	csrf := csrfFrom(t, body)

	post := func(path string, form url.Values) (int, string, url.Values) {
		t.Helper()
		form.Set("csrf", csrf)
		w := f.post(t, path, form, cookie)
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatalf("Location: %v", err)
		}
		return w.Code, u.Fragment, u.Query()
	}
	order := func() []string {
		t.Helper()
		svc, err := booking.New(f.db, 0).Service(t.Context(), "self-midi")
		if err != nil {
			t.Fatalf("service: %v", err)
		}
		out := make([]string, 0, len(svc.Backdrops))
		for _, b := range svc.Backdrops {
			out = append(out, b.Name)
		}
		return out
	}

	for _, name := range []string{"Black", "Pink"} {
		if code, _, q := post("/master-data/backdrops", url.Values{"name": {name}}); code != http.StatusSeeOther || q.Get("ok") == "" {
			t.Fatalf("add %s = %d %v", name, code, q)
		}
	}
	for _, id := range []string{"black", "pink"} {
		code, frag, q := post("/master-data/packages/self-midi/backdrops", url.Values{"backdrop_id": {id}})
		if code != http.StatusSeeOther {
			t.Fatalf("assign %s = %d", id, code)
		}
		if frag != "pkg-self-midi" {
			t.Errorf("assign %s anchor = %q, want pkg-self-midi", id, frag)
		}
		if q.Get("ok") == "" || q.Get("pkg") != "self-midi" {
			t.Errorf("assign %s query = %v", id, q)
		}
	}
	if got := strings.Join(order(), ","); got != "Duck Egg,Black,Pink" {
		t.Fatalf("order after adds = %s", got)
	}
	if code, frag, _ := post("/master-data/packages/self-midi/backdrops/black/move", url.Values{"dir": {"up"}}); code != http.StatusSeeOther || frag != "pkg-self-midi" {
		t.Fatalf("move up = %d %s", code, frag)
	}
	if got := order(); strings.Join(got, ",") != "Black,Duck Egg,Pink" {
		t.Errorf("order after moving black up = %v", got)
	}
	_, _, q := post("/master-data/packages/self-midi/backdrops/black/move", url.Values{"dir": {"up"}})
	if q.Get("err") != "Pilihan sudah di urutan paling atas." {
		t.Errorf("top edge = %v", q)
	}
	_, _, q = post("/master-data/packages/self-midi/backdrops/pink/move", url.Values{"dir": {"down"}})
	if q.Get("err") != "Pilihan sudah di urutan paling bawah." {
		t.Errorf("bottom edge = %v", q)
	}
	_, _, q = post("/master-data/packages/self-midi/backdrops", url.Values{"backdrop_id": {"black"}})
	if q.Get("err") != "Sudah ada di paket ini." {
		t.Errorf("duplicate assign = %v", q)
	}
	if got := order(); strings.Join(got, ",") != "Black,Duck Egg,Pink" {
		t.Errorf("rejected actions changed order: %v", got)
	}

	// The success message renders inside the target package card after redirect.
	_, _, q = post("/master-data/packages/self-midi/backdrops/pink/move", url.Values{"dir": {"up"}})
	if q.Get("ok") != "Urutan MIDI disimpan." {
		t.Errorf("move ok = %v", q)
	}
	page := f.get(t, "/master-data?ok="+url.QueryEscape(q.Get("ok"))+"&pkg=self-midi", cookie).Body.String()
	if !strings.Contains(page, "Urutan MIDI disimpan.") || !strings.Contains(page, `role="status"`) {
		t.Error("package success notice is not shown inside the package card")
	}
	// Boundary controls are disabled in markup and icon buttons carry labels.
	for _, want := range []string{
		`aria-label="Naikkan Black di MIDI"`, `aria-label="Hapus Pink dari MIDI"`,
		`title="Naik"`, `disabled`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("master data option control missing %q", want)
		}
	}

	code, _, q := post("/master-data/packages/self-midi/backdrops/pink/remove", url.Values{})
	if code != http.StatusSeeOther || q.Get("ok") != "Pink dihapus dari MIDI." {
		t.Errorf("remove = %d %v", code, q)
	}
	if got := strings.Join(order(), ","); got != "Black,Duck Egg" {
		t.Errorf("order after remove = %s", got)
	}
	type pair struct {
		idx int
		id  string
	}
	rows, err := f.db.Query(`SELECT order_index, backdrop_id FROM booking_service_backdrops WHERE service_id = 'self-midi' ORDER BY order_index`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.idx, &p.id); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, p)
	}
	if len(pairs) != 2 || pairs[0].idx != 0 || pairs[1].idx != 1 {
		t.Errorf("order_index after remove = %+v, want contiguous 0..1", pairs)
	}

	// Without a token nothing is written.
	w := f.post(t, "/master-data/backdrops", url.Values{"name": {"NoToken"}}, cookie)
	if w.Code != http.StatusForbidden {
		t.Errorf("POST add without csrf = %d, want 403", w.Code)
	}
	var got int
	f.db.QueryRow(`SELECT COUNT(*) FROM booking_backdrops WHERE name = 'NoToken'`).Scan(&got)
	if got != 0 {
		t.Error("tokenless POST added a backdrop")
	}
}
