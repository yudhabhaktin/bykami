package admin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

type internalFake struct {
	mu          sync.Mutex
	connected   bool
	loggedIn    bool
	jid         string
	qr          string
	statusCode  int
	sendStatus  int
	statusCalls int
	connect     int
	sendCalls   int
}

func (f *internalFake) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /session/status":
			f.statusCalls++
			if f.statusCode != 0 {
				http.Error(w, "fixture", f.statusCode)
				return
			}
			fmt.Fprintf(w, `{"data":{"connected":%t,"loggedIn":%t,"jid":%q}}`, f.connected, f.loggedIn, f.jid)
		case "GET /session/qr":
			fmt.Fprintf(w, `{"data":{"QRCode":%q}}`, f.qr)
		case "POST /session/connect":
			f.connect++
			f.connected, f.loggedIn = true, false
			fmt.Fprint(w, `{"success":true}`)
		case "POST /chat/send/text":
			f.sendCalls++
			if f.sendStatus != 0 && f.sendStatus != 200 {
				http.Error(w, "fixture", f.sendStatus)
				return
			}
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}
}

type internalWhatsApp struct {
	c     *Console
	h     http.Handler
	token string
	csrf  string
	fake  *internalFake
}

func newInternalWhatsApp(t *testing.T, clock *time.Time) internalWhatsApp {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	auth := adminauth.New(db, nil)
	auth.SetIterations(1000)
	c, err := New(nil, nil, nil, nil, nil, nil, nil, auth, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	c.secure = false
	ctx := context.Background()
	if _, err := auth.Add(ctx, "mgr"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE admin_credentials SET must_change=0 WHERE label='mgr'"); err != nil {
		t.Fatal(err)
	}
	cred, err := auth.CredentialByLabel(ctx, "mgr")
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.StartSession(ctx, cred.ID, "password")
	if err != nil {
		t.Fatal(err)
	}
	fake := &internalFake{qr: "data:image/png;base64,YQ+b/w==", jid: "6281234567890:12@s.whatsapp.net"}
	server := httptest.NewServer(fake.serve(t))
	t.Cleanup(server.Close)
	c.ConfigureFleet(&booths.Fleet{DB: db, Sender: booths.NewWuzAPI(server.URL, "fixture", server.Client()), GalleryBase: "https://gallery.bykami.id"}, nil)
	c.now = func() time.Time { return *clock }
	sum := sha256.Sum256([]byte(token + "|csrf"))
	return internalWhatsApp{
		c: c, h: c.Handler(), token: token,
		csrf: base64.RawURLEncoding.EncodeToString(sum[:]),
		fake: fake,
	}
}

func (f internalWhatsApp) get(path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: f.token})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f internalWhatsApp) post(path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: f.token})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func TestWhatsAppPairWindowClockAndExpiry(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	fx := newInternalWhatsApp(t, &clock)
	owner := sha256.Sum256([]byte(fx.token))

	// Active window, !connected more than 10s after start: expired QR with a
	// restart button and no polling.
	fx.c.waPair.start(owner, clock.Add(-11*time.Second))
	w := fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Kode QR kedaluwarsa karena belum dipindai.") ||
		!strings.Contains(w.Body.String(), "Mulai ulang") || strings.Contains(w.Body.String(), "data:image") ||
		w.Header().Get("Refresh") != "" || strings.Contains(w.Header().Get("Content-Security-Policy"), "data:") {
		t.Fatalf("expired state = %d %q %s", w.Code, w.Header().Get("Refresh"), w.Body.String()[len(w.Body.String())-300:])
	}
	// One restart without a password reconnects, then the QR and Refresh appear.
	w = fx.post("/whatsapp/connect", url.Values{"csrf": {fx.csrf}})
	if w.Code != 303 || w.Header().Get("Location") != "/whatsapp/pair" {
		t.Fatalf("restart = %d %q", w.Code, w.Header().Get("Location"))
	}
	fx.fake.mu.Lock()
	fx.fake.connected, fx.fake.loggedIn = true, false
	fx.fake.mu.Unlock()
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || w.Header().Get("Refresh") != "4; url=/whatsapp/pair" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "img-src 'self' data:") ||
		!strings.Contains(w.Body.String(), `src="data:image/png;base64,YQ+b/w=="`) {
		t.Fatalf("QR state = %d %q", w.Code, w.Header().Get("Refresh"))
	}

	// Active window, !connected within 10 seconds: preparing.
	fx.fake.mu.Lock()
	fx.fake.connected, fx.fake.loggedIn = false, false
	fx.fake.mu.Unlock()
	fx.c.waPair.start(owner, clock)
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Menyiapkan kode QR…") || w.Header().Get("Refresh") == "" {
		t.Fatalf("preparing state = %d %q", w.Code, w.Header().Get("Refresh"))
	}

	// Three restarts used: the expired page stops offering another one.
	fx.c.waPair.start(owner, clock)
	for range 3 {
		if !fx.c.waPair.restart(owner, clock) {
			t.Fatal("restart refused")
		}
	}
	fx.c.waPair.mu.Lock()
	fx.c.waPair.started = clock.Add(-11 * time.Second)
	fx.c.waPair.mu.Unlock()
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Sudah 3 kali dimulai ulang.") ||
		strings.Contains(w.Body.String(), "Mulai ulang") || w.Header().Get("Refresh") != "" {
		t.Fatalf("exhausted state = %d", w.Code)
	}

	// Gateway unreachable while the window lasts keeps polling.
	fx.fake.mu.Lock()
	fx.fake.statusCode = 502
	fx.fake.mu.Unlock()
	fx.c.waPair.start(owner, clock)
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Layanan WhatsApp tidak dapat dihubungi.") ||
		!strings.Contains(w.Body.String(), "Mencoba lagi…") || w.Header().Get("Refresh") != "4; url=/whatsapp/pair" ||
		strings.Contains(w.Header().Get("Content-Security-Policy"), "data:") {
		t.Fatalf("unreachable pair = %d %q", w.Code, w.Header().Get("Refresh"))
	}
	fx.fake.mu.Lock()
	fx.fake.statusCode = 0
	fx.fake.mu.Unlock()

	// A rejected token is terminal even while the window lasts.
	fx.fake.mu.Lock()
	fx.fake.statusCode = 401
	fx.fake.mu.Unlock()
	fx.c.waPair.start(owner, clock)
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Token WhatsApp ditolak layanan.") ||
		w.Header().Get("Refresh") != "" || strings.Contains(w.Header().Get("Content-Security-Policy"), "data:") {
		t.Fatalf("rejected pair = %d %q", w.Code, w.Header().Get("Refresh"))
	}
	fx.fake.mu.Lock()
	fx.fake.statusCode = 0
	fx.fake.mu.Unlock()

	// A logged-in status redirects to the overview and clears the window.
	fx.fake.mu.Lock()
	fx.fake.connected, fx.fake.loggedIn = true, true
	fx.fake.mu.Unlock()
	fx.c.waPair.start(owner, clock)
	w = fx.get("/whatsapp/pair")
	if w.Code != 303 || w.Header().Get("Location") != "/whatsapp?ok=linked" {
		t.Fatalf("linked pair = %d %q", w.Code, w.Header().Get("Location"))
	}
	if fx.c.waPair.active(owner, clock) {
		t.Fatal("window survived completion")
	}

	// Window expiry itself ends QR exposure and polling.
	fx.c.waPair.start(owner, clock.Add(-6*time.Minute))
	w = fx.get("/whatsapp/pair")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Tidak ada sesi penautan aktif untuk Anda.") ||
		w.Header().Get("Refresh") != "" || strings.Contains(w.Header().Get("Content-Security-Policy"), "data:") {
		t.Fatalf("expired window = %d", w.Code)
	}
}

func TestWhatsAppTestSendLimitsWithClock(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	fx := newInternalWhatsApp(t, &clock)
	fx.fake.mu.Lock()
	fx.fake.connected, fx.fake.loggedIn = true, true
	fx.fake.mu.Unlock()
	valid := url.Values{"csrf": {fx.csrf}, "phone": {"081234567890"}}
	invalid := url.Values{"csrf": {fx.csrf}, "phone": {"bad"}}

	if w := fx.post("/whatsapp/test", invalid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?err=phone" {
		t.Fatalf("invalid phone = %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?ok=test" {
		t.Fatalf("first send = %d %q", w.Code, w.Header().Get("Location"))
	}
	clock = clock.Add(29 * time.Second)
	if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?err=rate" {
		t.Fatalf("29s send = %d %q", w.Code, w.Header().Get("Location"))
	}
	clock = clock.Add(2 * time.Second)
	if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?ok=test" {
		t.Fatalf("31s send = %d %q", w.Code, w.Header().Get("Location"))
	}
	for i := 2; i < 20; i++ {
		clock = clock.Add(31 * time.Second)
		if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?ok=test" {
			t.Fatalf("send %d = %d %q", i+1, w.Code, w.Header().Get("Location"))
		}
	}
	clock = clock.Add(31 * time.Second)
	if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?err=day" {
		t.Fatalf("21st send = %d %q", w.Code, w.Header().Get("Location"))
	}
	fx.fake.mu.Lock()
	calls := fx.fake.sendCalls
	fx.fake.mu.Unlock()
	if calls != 20 {
		t.Fatalf("send calls = %d", calls)
	}
	// After the oldest send leaves the rolling 24h window, one more is allowed.
	clock = clock.Add(24 * time.Hour)
	if w := fx.post("/whatsapp/test", valid); w.Code != 303 || w.Header().Get("Location") != "/whatsapp?ok=test" {
		t.Fatalf("after 24h = %d %q", w.Code, w.Header().Get("Location"))
	}
	if fx.get("/whatsapp?ok=test").Body.Len() == 0 {
		t.Fatal("empty overview")
	}
}
