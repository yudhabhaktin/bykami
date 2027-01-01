package admin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/booking"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/frames"
	"github.com/bhaktiyudha/bykami/api/internal/identity"
	"github.com/bhaktiyudha/bykami/api/internal/loyalty"
	"github.com/bhaktiyudha/bykami/api/internal/membership"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

type waSent struct{ Phone, Body string }

type waFake struct {
	mu            sync.Mutex
	connected     bool
	loggedIn      bool
	jid           string
	statusCode    int
	statusBody    string
	qr            string
	qrStatus      int
	connectStatus int
	logoutStatus  int
	sendStatus    int
	statusCalls   int
	connectCalls  int
	logoutCalls   int
	sendCalls     int
	sent          []waSent
	server        *httptest.Server
}

func (f *waFake) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /session/status":
			f.statusCalls++
			if f.statusBody != "" {
				if f.statusCode != 0 {
					w.WriteHeader(f.statusCode)
				}
				fmt.Fprint(w, f.statusBody)
				return
			}
			if f.statusCode != 0 {
				http.Error(w, "upstream fixture secret", f.statusCode)
				return
			}
			fmt.Fprintf(w, `{"data":{"connected":%t,"loggedIn":%t,"jid":%q}}`, f.connected, f.loggedIn, f.jid)
		case "GET /session/qr":
			if f.qrStatus != 0 {
				http.Error(w, "already logged in", f.qrStatus)
				return
			}
			fmt.Fprintf(w, `{"data":{"QRCode":%q}}`, f.qr)
		case "POST /session/connect":
			f.connectCalls++
			if f.connectStatus != 0 && f.connectStatus != 200 {
				http.Error(w, "upstream fixture secret", f.connectStatus)
				return
			}
			f.connected, f.loggedIn = true, false
			fmt.Fprint(w, `{"success":true,"data":{"details":"Connected!"}}`)
		case "POST /session/logout":
			f.logoutCalls++
			if f.logoutStatus != 0 && f.logoutStatus != 200 {
				http.Error(w, "upstream fixture secret", f.logoutStatus)
				return
			}
			f.connected, f.loggedIn, f.jid = false, false, ""
			fmt.Fprint(w, `{"success":true}`)
		case "POST /chat/send/text":
			f.sendCalls++
			var msg waSent
			if json.NewDecoder(r.Body).Decode(&msg) != nil {
				t.Error("bad test-send payload")
			}
			f.sent = append(f.sent, msg)
			if f.sendStatus != 0 && f.sendStatus != 200 {
				http.Error(w, "upstream fixture secret", f.sendStatus)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"Id":"abc"}}`)
		default:
			t.Errorf("unexpected WuzAPI request %s %s", r.Method, r.URL.Path)
		}
	}
}

func (f *waFake) set(connected, loggedIn bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected, f.loggedIn = connected, loggedIn
	f.statusCode, f.statusBody = 0, ""
}

func (f *waFake) failStatus(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCode, f.statusBody = code, ""
}

func (f *waFake) rawStatus(code int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCode, f.statusBody = code, body
}

func (f *waFake) setJID(jid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jid = jid
}

func (f *waFake) calls() (status, connect, logout, send int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.statusCalls, f.connectCalls, f.logoutCalls, f.sendCalls
}

func (f *waFake) sentMessages() []waSent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]waSent(nil), f.sent...)
}

func (f *waFake) close() { f.server.Close() }

func newWhatsAppFixture(t *testing.T, log *slog.Logger) (fixture, *waFake, *booths.Fleet) {
	t.Helper()
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	ident := identity.New(db, &capturingSender{})
	ledger := loyalty.New(db)
	desk := booking.New(db, 0)
	auth := adminauth.New(db, nil)
	auth.SetIterations(1000)
	worker := booking.NewWorker(desk, nil, log, time.Minute, "Jajag")
	stamps := membership.New(db, ledger, ident, time.Now)
	c, err := admin.New(ident, ledger, stamps, frames.New(db), frames.NewBooths(db), desk, worker, auth, nil, log)
	if err != nil {
		t.Fatalf("new console: %v", err)
	}
	pw, err := auth.Add(context.Background(), operatorLabel)
	if err != nil {
		t.Fatalf("add credential: %v", err)
	}
	if _, err := db.Exec("UPDATE admin_credentials SET must_change = 0 WHERE label = ?", operatorLabel); err != nil {
		t.Fatalf("clear must_change: %v", err)
	}
	fake := &waFake{
		jid: "6281234567890:12@s.whatsapp.net",
		qr:  "data:image/png;base64,YQ==",
	}
	fake.server = httptest.NewServer(fake.serve(t))
	t.Cleanup(fake.server.Close)
	fleet := &booths.Fleet{
		DB:          db,
		Sender:      booths.NewWuzAPI(fake.server.URL, "fixture", fake.server.Client()),
		GalleryBase: "https://gallery.bykami.id",
		Releases:    &releases.Poller{DB: db},
	}
	c.ConfigureFleet(fleet, attendance.New(attendance.Config{DB: db}))
	f := fixture{
		console: c, h: c.Handler(), sender: &capturingSender{}, ident: ident,
		ledger: ledger, stamps: stamps, auth: auth, db: db, password: pw,
	}
	return f, fake, fleet
}

func signInAs(t *testing.T, f fixture, label, password string) string {
	t.Helper()
	w := f.post(t, "/login", url.Values{"username": {label}, "password": {password}}, "")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("login %s = %d: %s", label, w.Code, w.Body.String())
	}
	for _, ck := range w.Result().Cookies() {
		if ck.Name == cookieName {
			return ck.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}

func addManager(t *testing.T, f fixture, label string) string {
	t.Helper()
	pw, err := f.auth.Add(context.Background(), label)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.auth.SetManage(context.Background(), label); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE admin_credentials SET must_change = 0 WHERE label = ?", label); err != nil {
		t.Fatal(err)
	}
	return pw
}

var reauthTokenRE = regexp.MustCompile(`name="reauth" value="([^"]+)"`)

func confirmPage(t *testing.T, f fixture, cookie, path string, form url.Values) (string, string) {
	t.Helper()
	out := url.Values{}
	for k, v := range form {
		out[k] = append([]string(nil), v...)
	}
	out.Set("password", f.password)
	w := f.post(t, path, out, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("%s confirm = %d: %s", path, w.Code, w.Body.String())
	}
	m := reauthTokenRE.FindStringSubmatch(w.Body.String())
	if len(m) != 2 {
		t.Fatalf("no reauth token: %s", w.Body.String())
	}
	return m[1], w.Body.String()
}

func withReauth(form url.Values, token string) url.Values {
	out := url.Values{}
	for k, v := range form {
		out[k] = append([]string(nil), v...)
	}
	out.Del("password")
	out.Set("reauth", token)
	return out
}

var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func waCSRF(t *testing.T, body string) string {
	t.Helper()
	m := csrfRE.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatal("missing csrf")
	}
	return m[1]
}

func waGet(t *testing.T, f fixture, cookie, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := f.get(t, path, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("%s = %d: %s", path, w.Code, w.Body.String())
	}
	return w
}

func TestWhatsAppAuthorisationHeadersAndFlashCodes(t *testing.T) {
	f, fake, fleet := newWhatsAppFixture(t, nil)
	fake.set(false, false)
	fake.setJID("")
	cookie := f.signIn(t)
	csrf := waCSRF(t, waGet(t, f, cookie, "/whatsapp").Body.String())

	for _, tc := range []struct{ method, path string }{
		{"GET", "/whatsapp"},
		{"GET", "/whatsapp/pair"},
		{"POST", "/whatsapp/connect"},
		{"POST", "/whatsapp/logout"},
		{"POST", "/whatsapp/template"},
		{"POST", "/whatsapp/test"},
	} {
		var w *httptest.ResponseRecorder
		if tc.method == "GET" {
			w = f.get(t, tc.path, "")
		} else {
			w = f.post(t, tc.path, url.Values{}, "")
		}
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
			t.Errorf("anonymous %s %s = %d %q", tc.method, tc.path, w.Code, w.Header().Get("Location"))
		}
	}

	overview := waGet(t, f, cookie, "/whatsapp")
	if overview.Header().Get("Cache-Control") != "no-store" || overview.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing security headers on overview")
	}
	if overview.Header().Get("Refresh") != "" || strings.Contains(overview.Header().Get("Content-Security-Policy"), "data:") {
		t.Fatal("overview refreshes or widens CSP")
	}
	if !strings.Contains(overview.Body.String(), `href="/whatsapp" aria-current="page">WhatsApp</a>`) {
		t.Fatal("missing manager nav entry")
	}
	pair := waGet(t, f, cookie, "/whatsapp/pair")
	if pair.Header().Get("Cache-Control") != "no-store" || pair.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing security headers on pair page")
	}
	if pair.Header().Get("Refresh") != "" || strings.Contains(pair.Header().Get("Content-Security-Policy"), "data:") ||
		!strings.Contains(pair.Body.String(), "Tidak ada sesi penautan aktif untuk Anda.") {
		t.Fatal("no-window pair page")
	}
	if w := f.get(t, "/whatsapp/status", cookie); w.Code != http.StatusNotFound {
		t.Fatalf("removed status route = %d", w.Code)
	}
	for _, path := range []string{"/whatsapp/connect", "/whatsapp/logout", "/whatsapp/template", "/whatsapp/test"} {
		if w := f.post(t, path, url.Values{}, cookie); w.Code != http.StatusForbidden {
			t.Fatalf("%s without csrf = %d", path, w.Code)
		}
	}
	if w := f.post(t, "/whatsapp/connect", url.Values{"csrf": {csrf}}, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("connect without password = %d", w.Code)
	}
	if w := f.post(t, "/whatsapp/logout", url.Values{"csrf": {csrf}}, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("logout without password = %d", w.Code)
	}
	if w := f.post(t, "/whatsapp/template", url.Values{"csrf": {csrf}, "body": {"Halo {link}"}}, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("template save without password = %d", w.Code)
	}
	if w := f.post(t, "/whatsapp/test", url.Values{"csrf": {csrf}, "phone": {"bad"}}, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("test send should not ask for a password: %d", w.Code)
	}
	crafted := waGet(t, f, cookie, "/whatsapp?ok=%3Cscript%3Ealert(1)%3C%2Fscript%3E&err=%3Cb%3Ebad%3C%2Fb%3E")
	if strings.Contains(crafted.Body.String(), "alert(1)") || strings.Contains(crafted.Body.String(), "<script") ||
		strings.Contains(crafted.Body.String(), "&lt;script") || strings.Contains(crafted.Body.String(), "&lt;b&gt;bad") {
		t.Fatal("unknown flash code rendered")
	}
	// No response leaks the gateway URL, token or upstream body.
	for _, w := range []*httptest.ResponseRecorder{
		overview,
		pair,
		waGet(t, f, cookie, "/whatsapp?err=unreachable"),
		waGet(t, f, cookie, "/whatsapp?err=rejected"),
	} {
		body := w.Body.String()
		for _, secret := range []string{fake.server.URL, "fixture", "upstream fixture secret"} {
			if strings.Contains(body, secret) {
				t.Fatalf("response leaked %q", secret)
			}
		}
	}
	// Staff cannot reach any WhatsApp route and never see the nav entry.
	if _, err := f.db.Exec("UPDATE admin_credentials SET can_manage = 0 WHERE label = ?", operatorLabel); err != nil {
		t.Fatal(err)
	}
	if f.post(t, "/whatsapp/test", url.Values{"csrf": {csrf}}, cookie).Code != http.StatusForbidden {
		t.Fatal("staff posted test send")
	}
	for _, path := range []string{"/whatsapp", "/whatsapp/pair"} {
		if w := f.get(t, path, cookie); w.Code != http.StatusForbidden {
			t.Fatalf("staff GET %s = %d", path, w.Code)
		}
	}
	if strings.Contains(waGet(t, f, cookie, "/booths").Body.String(), `href="/whatsapp"`) {
		t.Fatal("staff saw WhatsApp nav")
	}
	_ = fleet
}

func TestWhatsAppStatesAndCopy(t *testing.T) {
	t.Run("S0 unconfigured", func(t *testing.T) {
		f, _, fleet := newWhatsAppFixture(t, nil)
		fleet.Sender = nil
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "Pengirim WhatsApp belum dikonfigurasi.") || !strings.Contains(body, "WUZAPI_URL") ||
			!strings.Contains(body, `action="/whatsapp/template"`) || strings.Contains(body, `action="/whatsapp/test"`) {
			t.Fatal("S0 copy or forms wrong")
		}
	})

	t.Run("S1 unreachable", func(t *testing.T) {
		var logs strings.Builder
		f, fake, _ := newWhatsAppFixture(t, slog.New(slog.NewTextHandler(&logs, nil)))
		fake.failStatus(502)
		cookie := f.signIn(t)
		w := waGet(t, f, cookie, "/whatsapp")
		body := w.Body.String()
		if !strings.Contains(body, "Layanan WhatsApp tidak dapat dihubungi.") || !strings.Contains(body, "Periksa lagi") ||
			!strings.Contains(body, `action="/whatsapp/template"`) || strings.Contains(body, `action="/whatsapp/test"`) {
			t.Fatal("S1 copy wrong")
		}
		for _, secret := range []string{fake.server.URL, "fixture", "upstream fixture secret"} {
			if strings.Contains(body, secret) {
				t.Fatalf("S1 leaked %q", secret)
			}
		}
		if !strings.Contains(logs.String(), "whatsapp unreachable") || strings.Contains(logs.String(), "fixture") {
			t.Fatalf("S1 logs: %s", logs.String())
		}
	})

	t.Run("S1 response not recognised", func(t *testing.T) {
		var logs strings.Builder
		f, fake, _ := newWhatsAppFixture(t, slog.New(slog.NewTextHandler(&logs, nil)))
		fake.rawStatus(200, "{")
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "respons tidak dikenali") || !strings.Contains(body, "Layanan WhatsApp tidak dapat dihubungi.") {
			t.Fatal("unrecognised response copy")
		}
		if !strings.Contains(logs.String(), "whatsapp response not recognised") {
			t.Fatalf("missing version drift log: %s", logs.String())
		}
	})

	t.Run("S1b token rejected", func(t *testing.T) {
		var logs strings.Builder
		f, fake, _ := newWhatsAppFixture(t, slog.New(slog.NewTextHandler(&logs, nil)))
		fake.failStatus(401)
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "Token WhatsApp ditolak layanan.") || !strings.Contains(body, "WUZAPI_TOKEN") {
			t.Fatal("S1b copy wrong")
		}
		if !strings.Contains(logs.String(), "whatsapp token rejected") {
			t.Fatalf("missing rejected log: %s", logs.String())
		}
	})

	t.Run("S1 gateway closed", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		cookie := f.signIn(t)
		fake.close()
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "Layanan WhatsApp tidak dapat dihubungi.") || !strings.Contains(body, `action="/whatsapp/template"`) {
			t.Fatal("closed gateway copy")
		}
	})

	t.Run("S2 500 no session", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.failStatus(500)
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "WhatsApp belum tertaut.") || !strings.Contains(body, "Tautkan WhatsApp") {
			t.Fatal("500 no session must show connect")
		}
	})

	t.Run("S2 zero status", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.rawStatus(200, `{"data":{"connected":false,"loggedIn":false,"jid":""}}`)
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "WhatsApp belum tertaut.") || !strings.Contains(body, "Tautkan WhatsApp") {
			t.Fatal("zero status copy")
		}
	})

	t.Run("S3 pairing", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.set(true, false)
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "Penautan sedang berlangsung.") || !strings.Contains(body, `action="/whatsapp/connect"`) {
			t.Fatal("S3 without a pairing window must offer connect")
		}
		if strings.Contains(body, "Operator lain sedang menautkan WhatsApp.") {
			t.Fatal("S3 without a window claims another operator is pairing")
		}
		if strings.Contains(body, "data:image") || strings.Contains(body, "Buka kode QR") {
			t.Fatal("S3 leaked QR to non-owner")
		}
		// A session left waiting for a QR after its window lapsed can be
		// adopted by a manager instead of stranding the page.
		base := url.Values{"csrf": {waCSRF(t, body)}}
		token, _ := confirmPage(t, f, cookie, "/whatsapp/connect", base)
		if w := f.post(t, "/whatsapp/connect", withReauth(base, token), cookie); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp/pair" {
			t.Fatalf("stale-window connect = %d %q", w.Code, w.Header().Get("Location"))
		}
	})

	t.Run("S4 linked", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.set(true, true)
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		for _, want := range []string{
			"Tertaut ke +6281234567890.",
			"Putuskan tautan",
			`action="/whatsapp/test"`,
			"tautan ini tidak bisa dibuka",
			"Maksimal 1 pesan per 30 detik dan 20 per hari.",
			"Memakai pesan bawaan.",
			"Antrean pengiriman",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("S4 missing %q", want)
			}
		}
		for _, bad := range []string{"6281234567890:12@s.whatsapp.net", "s.whatsapp.net", "JID"} {
			if strings.Contains(body, bad) {
				t.Fatalf("S4 rendered %q", bad)
			}
		}
	})

	t.Run("S5 disconnected", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.set(false, false)
		fake.setJID("6281234567890:12@s.whatsapp.net")
		cookie := f.signIn(t)
		body := waGet(t, f, cookie, "/whatsapp").Body.String()
		if !strings.Contains(body, "Terputus dari WhatsApp.") || !strings.Contains(body, "Nomor +6281234567890 masih tersimpan.") ||
			!strings.Contains(body, "Sambungkan ulang") || strings.Contains(body, `action="/whatsapp/test"`) {
			t.Fatal("S5 copy wrong")
		}
	})
}

func TestWhatsAppPairingWindowFlow(t *testing.T) {
	f, fake, _ := newWhatsAppFixture(t, nil)
	fake.set(false, false)
	fake.setJID("")
	cookie := f.signIn(t)
	overview := waGet(t, f, cookie, "/whatsapp").Body.String()
	csrf := waCSRF(t, overview)
	base := url.Values{"csrf": {csrf}}

	if w := f.post(t, "/whatsapp/connect", base, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("connect without password = %d", w.Code)
	}
	token, confirm := confirmPage(t, f, cookie, "/whatsapp/connect", base)
	if !strings.Contains(confirm, "Tautkan WhatsApp") || !strings.Contains(confirm, `action="/whatsapp/connect"`) {
		t.Fatal("connect confirm page")
	}
	w := f.post(t, "/whatsapp/connect", withReauth(base, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp/pair" {
		t.Fatalf("connect confirm = %d %q", w.Code, w.Header().Get("Location"))
	}
	if _, connect, _, _ := fake.calls(); connect != 1 {
		t.Fatalf("connect calls = %d", connect)
	}

	pair := waGet(t, f, cookie, "/whatsapp/pair")
	if pair.Header().Get("Refresh") != "4; url=/whatsapp/pair" ||
		!strings.Contains(pair.Header().Get("Content-Security-Policy"), "img-src 'self' data:") ||
		!strings.Contains(pair.Body.String(), `src="data:image/png;base64,YQ=="`) ||
		!strings.Contains(pair.Body.String(), "Pindai dengan ponsel pengirim.") ||
		!strings.Contains(pair.Body.String(), "Sesi penautan berakhir pukul") {
		t.Fatal("active pairing page")
	}
	ownerOverview := waGet(t, f, cookie, "/whatsapp")
	if ownerOverview.Header().Get("Refresh") != "" || strings.Contains(ownerOverview.Header().Get("Content-Security-Policy"), "data:") ||
		!strings.Contains(ownerOverview.Body.String(), `href="/whatsapp/pair"`) || !strings.Contains(ownerOverview.Body.String(), "Buka kode QR") {
		t.Fatal("owner overview during S3")
	}

	// A second manager session never sees the QR or Refresh.
	secondPW := addManager(t, f, "second")
	second := signInAs(t, f, "second", secondPW)
	secondOverview := waGet(t, f, second, "/whatsapp").Body.String()
	if !strings.Contains(secondOverview, "Operator lain sedang menautkan WhatsApp.") || strings.Contains(secondOverview, "Buka kode QR") {
		t.Fatal("second manager overview")
	}
	secondCSRF := waCSRF(t, secondOverview)
	secondPair := waGet(t, f, second, "/whatsapp/pair")
	if secondPair.Header().Get("Refresh") != "" || strings.Contains(secondPair.Header().Get("Content-Security-Policy"), "data:") ||
		strings.Contains(secondPair.Body.String(), "data:image") || strings.Contains(secondPair.Body.String(), "Buka kode QR") ||
		!strings.Contains(secondPair.Body.String(), "Tidak ada sesi penautan aktif untuk Anda.") {
		t.Fatal("second manager pair page")
	}
	_ = secondCSRF

	// Up to three restarts inside the window need no password.
	for i := 1; i <= 3; i++ {
		w := f.post(t, "/whatsapp/connect", base, cookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp/pair" {
			t.Fatalf("restart %d = %d %q", i, w.Code, w.Header().Get("Location"))
		}
	}
	if w := f.post(t, "/whatsapp/connect", base, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("fourth restart without password = %d", w.Code)
	}

	// Scanning completes the pair and redirects to the overview.
	fake.set(true, true)
	fake.setJID("6281234567890:12@s.whatsapp.net")
	w = f.get(t, "/whatsapp/pair", cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=linked" {
		t.Fatalf("linked pair = %d %q", w.Code, w.Header().Get("Location"))
	}
	if body := waGet(t, f, cookie, "/whatsapp?ok=linked").Body.String(); !strings.Contains(body, "WhatsApp tertaut.") {
		t.Fatal("linked flash")
	}

	// Queued deliveries are quoted on the logout confirmation.
	if _, err := f.db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TEST',0,0);
 INSERT INTO booths(id,name,outlet_id) VALUES('b','Test','o');
 INSERT INTO booth_galleries(id,token,booth_id,session_id) VALUES('g','t','b','s');
 INSERT INTO booth_deliveries(id,gallery_id,phone,consent_version) VALUES('d','g','6281234567890','v')`); err != nil {
		t.Fatal(err)
	}
	logoutToken, logoutConfirm := confirmPage(t, f, cookie, "/whatsapp/logout", base)
	if !strings.Contains(logoutConfirm, "Putuskan tautan WhatsApp") ||
		!strings.Contains(logoutConfirm, "Perangkat bykami akan dihapus dari Perangkat tertaut di ponsel.") ||
		!strings.Contains(logoutConfirm, "1 pesan di antrean menunggu sampai nomor ditautkan lagi.") {
		t.Fatal("logout confirm copy")
	}
	w = f.post(t, "/whatsapp/logout", withReauth(base, logoutToken), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=unlinked" {
		t.Fatalf("logout = %d %q", w.Code, w.Header().Get("Location"))
	}
	if _, _, logouts, _ := fake.calls(); logouts != 1 {
		t.Fatalf("logout calls = %d", logouts)
	}
	if body := waGet(t, f, cookie, "/whatsapp?ok=unlinked").Body.String(); !strings.Contains(body, "Tautan WhatsApp diputuskan.") {
		t.Fatal("unlinked flash")
	}

	// Logout 500 followed by a status showing !loggedIn is success.
	fake.mu.Lock()
	fake.logoutStatus = 500
	fake.connected, fake.loggedIn, fake.jid = false, false, ""
	fake.mu.Unlock()
	token, _ = confirmPage(t, f, cookie, "/whatsapp/logout", base)
	w = f.post(t, "/whatsapp/logout", withReauth(base, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=unlinked" {
		t.Fatalf("logout 500 + unlinked = %d %q", w.Code, w.Header().Get("Location"))
	}

	// Logout 500 with status still loggedIn reports err=logout.
	fake.mu.Lock()
	fake.logoutStatus = 500
	fake.connected, fake.loggedIn = true, true
	fake.mu.Unlock()
	token, _ = confirmPage(t, f, cookie, "/whatsapp/logout", base)
	w = f.post(t, "/whatsapp/logout", withReauth(base, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?err=logout" {
		t.Fatalf("logout 500 still linked = %d %q", w.Code, w.Header().Get("Location"))
	}
	if body := waGet(t, f, cookie, "/whatsapp?err=logout").Body.String(); !strings.Contains(body, "Gagal memutuskan tautan WhatsApp.") {
		t.Fatal("logout error flash")
	}
	// A stray connect when already linked is a no-op.
	fake.mu.Lock()
	fake.logoutStatus = 0
	fake.mu.Unlock()
	if w := f.post(t, "/whatsapp/connect", base, cookie); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=already" {
		t.Fatalf("already linked connect = %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestWhatsAppTemplateFlow(t *testing.T) {
	var logs strings.Builder
	f, fake, _ := newWhatsAppFixture(t, slog.New(slog.NewTextHandler(&logs, nil)))
	fake.set(true, true)
	cookie := f.signIn(t)
	overview := waGet(t, f, cookie, "/whatsapp").Body.String()
	csrf := waCSRF(t, overview)
	// Preview needs no password, keeps the draft and inserts the sample link.
	preview := url.Values{"csrf": {csrf}, "body": {"Halo\n{link}"}, "preview": {"1"}}
	w := f.post(t, "/whatsapp/template", preview, cookie)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Halo\n{link}") ||
		!strings.Contains(w.Body.String(), "Halo\nhttps://gallery.bykami.id/g/contoh") {
		t.Fatalf("preview = %d: %s", w.Code, w.Body.String())
	}
	if n := countRows(t, f, "SELECT COUNT(*) FROM whatsapp_templates"); n != 0 {
		t.Fatalf("preview saved %d versions", n)
	}
	if w := f.post(t, "/whatsapp/template", url.Values{"csrf": {csrf}, "body": {"tanpa link"}, "preview": {"1"}}, cookie); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "tanpa link") {
		t.Fatalf("invalid preview = %d", w.Code)
	}

	// Invalid drafts re-render as 422 and keep the draft.
	w = f.post(t, "/whatsapp/template", url.Values{"csrf": {csrf}, "body": {"tanpa link"}}, cookie)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "tanpa link") ||
		!strings.Contains(w.Body.String(), "Sertakan {link} tepat satu kali.") {
		t.Fatalf("invalid template = %d: %s", w.Code, w.Body.String())
	}
	if w := f.post(t, "/whatsapp/template", url.Values{"csrf": {csrf}, "body": {"https://evil.example {link}"}}, cookie); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(w.Body.String(), "Hapus tautan lain; hanya {link} yang diizinkan.") {
		t.Fatalf("foreign link = %d", w.Code)
	}

	save := url.Values{"csrf": {csrf}, "body": {"Halo\n{link}"}}
	token, confirm := confirmPage(t, f, cookie, "/whatsapp/template", save)
	if !strings.Contains(confirm, "Simpan pesan WhatsApp") ||
		!strings.Contains(confirm, "https://gallery.bykami.id/g/contoh") ||
		strings.Contains(confirm, "</h2><p>/whatsapp/template") ||
		!strings.Contains(confirm, `name="body"`) {
		t.Fatalf("template confirm card: %s", confirm)
	}
	// Tampered body with the bound token is refused.
	w = f.post(t, "/whatsapp/template", withReauth(url.Values{"csrf": {csrf}, "body": {"Other {link}"}}, token), cookie)
	if w.Code != http.StatusForbidden {
		t.Fatalf("tampered body = %d", w.Code)
	}
	// The original body still works once; replay is refused.
	w = f.post(t, "/whatsapp/template", withReauth(save, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=saved" {
		t.Fatalf("save = %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if w := f.post(t, "/whatsapp/template", withReauth(save, token), cookie); w.Code != http.StatusForbidden {
		t.Fatalf("replay = %d", w.Code)
	}
	var body, by string
	if err := f.db.QueryRow("SELECT body,created_by FROM whatsapp_templates WHERE version=1").Scan(&body, &by); err != nil || body != "Halo\n{link}" || by != operatorLabel {
		t.Fatalf("version 1 = %q %q %v", body, by, err)
	}
	if body := waGet(t, f, cookie, "/whatsapp?ok=saved").Body.String(); !strings.Contains(body, "Pesan disimpan.") ||
		!strings.Contains(body, "Versi 1 · disimpan oleh "+operatorLabel) || !strings.Contains(body, "5 versi terakhir") {
		t.Fatal("saved overview")
	}

	// Reset inserts the byte-identical default as version 2.
	reset := url.Values{"csrf": {csrf}, "body": {booths.DefaultTemplate}}
	token, confirm = confirmPage(t, f, cookie, "/whatsapp/template", reset)
	if !strings.Contains(confirm, "https://gallery.bykami.id/g/contoh") {
		t.Fatal("reset preview")
	}
	w = f.post(t, "/whatsapp/template", withReauth(reset, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=reset" {
		t.Fatalf("reset = %d %q", w.Code, w.Header().Get("Location"))
	}
	if err := f.db.QueryRow("SELECT body FROM whatsapp_templates WHERE version=2").Scan(&body); err != nil || body != booths.DefaultTemplate {
		t.Fatalf("reset body = %q %v", body, err)
	}
	if body := waGet(t, f, cookie, "/whatsapp?ok=reset").Body.String(); !strings.Contains(body, "Pesan dikembalikan ke pesan bawaan.") ||
		!strings.Contains(body, "Versi 2") {
		t.Fatal("reset overview")
	}

	// A draft beginning with a newline confirms: normalization happens before
	// the body is bound into the confirmation token.
	leading := url.Values{"csrf": {csrf}, "body": {"\nHalo baru {link}\n"}}
	token, _ = confirmPage(t, f, cookie, "/whatsapp/template", leading)
	w = f.post(t, "/whatsapp/template", withReauth(url.Values{"csrf": {csrf}, "body": {"\nHalo baru {link}\n"}}, token), cookie)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=saved" {
		t.Fatalf("leading newline = %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if err := f.db.QueryRow("SELECT body FROM whatsapp_templates WHERE version=3").Scan(&body); err != nil || body != "Halo baru {link}" {
		t.Fatalf("normalised body = %q %v", body, err)
	}

	// History shows the five newest versions.
	for i := 4; i <= 7; i++ {
		if _, err := f.db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES(?,?)`, fmt.Sprintf("Versi %d {link}", i), "audit"); err != nil {
			t.Fatal(err)
		}
	}
	overview = waGet(t, f, cookie, "/whatsapp").Body.String()
	for _, want := range []string{"Versi 7", "Versi 6", "Versi 5", "Versi 4", "Versi 3"} {
		if !strings.Contains(overview, want) {
			t.Errorf("history missing %s", want)
		}
	}
	if strings.Contains(overview, "Versi 2 · ") || strings.Contains(overview, "Versi 1 · ") {
		t.Fatal("history exceeded five versions")
	}
	if !strings.Contains(logs.String(), "whatsapp template saved") || !strings.Contains(logs.String(), "operator="+operatorLabel) ||
		!strings.Contains(logs.String(), "version=1") || !strings.Contains(logs.String(), "runes=") {
		t.Fatalf("template save logs: %s", logs.String())
	}
	if strings.Contains(logs.String(), "Halo baru") || strings.Contains(logs.String(), "{link}") {
		t.Fatalf("template body logged: %s", logs.String())
	}
}

func TestWhatsAppTestSendAndFlashes(t *testing.T) {
	t.Run("phone, success and rate", func(t *testing.T) {
		var logs strings.Builder
		f, fake, _ := newWhatsAppFixture(t, slog.New(slog.NewTextHandler(&logs, nil)))
		fake.set(true, true)
		cookie := f.signIn(t)
		csrf := waCSRF(t, waGet(t, f, cookie, "/whatsapp").Body.String())

		bad := url.Values{"csrf": {csrf}, "phone": {"bad"}}
		w := f.post(t, "/whatsapp/test", bad, cookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?err=phone" {
			t.Fatalf("invalid phone = %d %q", w.Code, w.Header().Get("Location"))
		}
		if body := waGet(t, f, cookie, "/whatsapp?err=phone").Body.String(); !strings.Contains(body, "Nomor harus nomor ponsel Indonesia") {
			t.Fatal("phone flash copy")
		}
		if _, _, _, send := fake.calls(); send != 0 {
			t.Fatalf("invalid phone sent %d", send)
		}

		good := url.Values{"csrf": {csrf}, "phone": {"081234567890"}}
		w = f.post(t, "/whatsapp/test", good, cookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?ok=test" {
			t.Fatalf("test send = %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
		}
		if body := waGet(t, f, cookie, "/whatsapp?ok=test").Body.String(); !strings.Contains(body, "Pesan uji diterima layanan WhatsApp. Periksa ponsel tujuan.") {
			t.Fatal("test ok flash")
		}
		sent := fake.sentMessages()
		if len(sent) != 1 || sent[0].Phone != "6281234567890" ||
			sent[0].Body != "Terima kasih sudah berfoto di bykami! Buka galeri kamu di https://gallery.bykami.id/g/contoh" {
			t.Fatalf("test payload = %+v", sent)
		}
		w = f.post(t, "/whatsapp/test", good, cookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?err=rate" {
			t.Fatalf("second send = %d %q", w.Code, w.Header().Get("Location"))
		}
		if body := waGet(t, f, cookie, "/whatsapp?err=rate").Body.String(); !strings.Contains(body, "Tunggu 30 detik sebelum mengirim pesan uji lagi.") {
			t.Fatal("rate flash")
		}
		if _, _, _, send := fake.calls(); send != 1 {
			t.Fatalf("rate-limited send calls = %d", send)
		}
		if !strings.Contains(logs.String(), "whatsapp test send") || !strings.Contains(logs.String(), "phone=628***90") {
			t.Fatalf("test log: %s", logs.String())
		}
		for _, secret := range []string{"081234567890", "6281234567890", "fixture", "upstream fixture secret"} {
			if strings.Contains(logs.String(), secret) {
				t.Fatalf("log leaked %q: %s", secret, logs.String())
			}
		}
	})

	t.Run("send failures", func(t *testing.T) {
		f, fake, _ := newWhatsAppFixture(t, nil)
		fake.set(true, true)
		fake.mu.Lock()
		fake.sendStatus = 500
		fake.mu.Unlock()
		cookie := f.signIn(t)
		csrf := waCSRF(t, waGet(t, f, cookie, "/whatsapp").Body.String())
		w := f.post(t, "/whatsapp/test", url.Values{"csrf": {csrf}, "phone": {"081234567890"}}, cookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?err=send" {
			t.Fatalf("send failure = %d %q", w.Code, w.Header().Get("Location"))
		}
		if body := waGet(t, f, cookie, "/whatsapp?err=send").Body.String(); !strings.Contains(body, "Pesan uji gagal dikirim. Pastikan WhatsApp tertaut.") {
			t.Fatal("send failure flash")
		}
		if body := waGet(t, f, cookie, "/whatsapp").Body.String(); strings.Contains(body, "upstream fixture secret") || strings.Contains(body, "fixture") {
			t.Fatal("send failure leaked upstream")
		}

		f2, fake2, _ := newWhatsAppFixture(t, nil)
		fake2.set(true, true)
		fake2.mu.Lock()
		fake2.sendStatus = 401
		fake2.mu.Unlock()
		cookie2 := f2.signIn(t)
		csrf2 := waCSRF(t, waGet(t, f2, cookie2, "/whatsapp").Body.String())
		w = f2.post(t, "/whatsapp/test", url.Values{"csrf": {csrf2}, "phone": {"081234567890"}}, cookie2)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/whatsapp?err=rejected" {
			t.Fatalf("send rejected = %d %q", w.Code, w.Header().Get("Location"))
		}
		if body := waGet(t, f2, cookie2, "/whatsapp?err=rejected").Body.String(); !strings.Contains(body, "Token WhatsApp ditolak layanan.") {
			t.Fatal("rejected flash")
		}
	})
}

func TestWhatsAppReauthLockout(t *testing.T) {
	f, fake, _ := newWhatsAppFixture(t, nil)
	fake.set(false, false)
	fake.setJID("")
	cookie := f.signIn(t)
	csrf := waCSRF(t, waGet(t, f, cookie, "/whatsapp").Body.String())
	form := url.Values{"csrf": {csrf}, "password": {"wrong"}}
	for range 11 {
		if w := f.post(t, "/whatsapp/connect", form, cookie); w.Code != http.StatusForbidden {
			t.Fatalf("wrong password = %d", w.Code)
		}
	}
	form.Set("password", f.password)
	if w := f.post(t, "/whatsapp/connect", form, cookie); w.Code != http.StatusForbidden {
		t.Fatalf("locked correct password = %d", w.Code)
	}
	if n := countRows(t, f, "SELECT COUNT(*) FROM admin_login_attempts"); n < 11 {
		t.Fatalf("attempts recorded = %d", n)
	}

	// The operator reauth interstitial shares the same lockout boundary.
	f2, _, _ := newWhatsAppFixture(t, nil)
	cookie2 := f2.signIn(t)
	csrf2 := waCSRF(t, waGet(t, f2, cookie2, "/whatsapp").Body.String())
	reauthForm := url.Values{"csrf": {csrf2}, "action": {"add"}, "label": {"new"}, "password": {"wrong"}}
	for range 11 {
		if w := f2.post(t, "/operators/reauth", reauthForm, cookie2); w.Code != http.StatusUnauthorized {
			t.Fatalf("operator wrong password = %d", w.Code)
		}
	}
	reauthForm.Set("password", f2.password)
	w := f2.post(t, "/operators/reauth", reauthForm, cookie2)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Terlalu banyak percobaan") {
		t.Fatalf("operator locked = %d: %s", w.Code, w.Body.String())
	}
}
