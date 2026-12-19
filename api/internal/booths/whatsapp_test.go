package booths

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func TestWuzUnconfigured(t *testing.T) {
	ctx := t.Context()
	for _, s := range []*WuzAPI{nil, {}, NewWuzAPI("bad", "fixture", nil), NewWuzAPI("http://127.0.0.1:8080", "", nil), NewWuzAPI("http://:8080", "fixture", nil), NewWuzAPI("ftp://127.0.0.1", "fixture", nil)} {
		if s.Configured() || s.Connect(ctx) == nil || s.Logout(ctx) == nil || s.SendText(ctx, "", "") == nil || s.EnsureSession(ctx) == nil {
			t.Fatal("unconfigured")
		}
		if _, err := s.Status(ctx); err == nil {
			t.Fatal("status")
		}
		if _, err := s.QR(ctx); err == nil {
			t.Fatal("QR")
		}
	}
}

func TestWuzStatusShapesAndMapping(t *testing.T) {
	ctx := t.Context()
	type response struct {
		status int
		body   string
	}
	serve := func(t *testing.T, status int, body string) *WuzAPI {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/session/status" || r.Header.Get("token") != "fixture" {
				t.Error("unexpected status request")
			}
			if status != 0 {
				w.WriteHeader(status)
			}
			fmt.Fprint(w, body)
		}))
		t.Cleanup(server.Close)
		return NewWuzAPI(server.URL, "fixture", server.Client())
	}

	goCased := serve(t, 0, `{"data":{"Connected":true,"LoggedIn":true,"JID":"demo"}}`)
	if got, err := goCased.Status(ctx); err != nil || got != (SessionStatus{true, true, "demo"}) {
		t.Fatal(got, err)
	}

	lower := serve(t, 0, `{"data":{"connected":true,"loggedIn":false,"jid":"6281234567890:12@s.whatsapp.net","token":"secret","qrcode":"data:image/png;base64,QQ=="}}`)
	got, err := lower.Status(ctx)
	if err != nil || got != (SessionStatus{true, false, "6281234567890:12@s.whatsapp.net"}) {
		t.Fatal(got, err)
	}
	if strings.Contains(fmt.Sprintf("%+v %v", got, err), "secret") {
		t.Fatal("upstream secret leaked into status")
	}

	if _, err := serve(t, 0, `{"success":true}`).Status(ctx); !errors.Is(err, ErrResponse) {
		t.Fatalf("missing data: %v", err)
	}

	// WuzAPI answers 500 "no session" when no client exists: that is S2, not S1.
	if got, err := serve(t, 500, `{"success":false,"error":"no session"}`).Status(ctx); err != nil || got != (SessionStatus{}) {
		t.Fatalf("500 no session = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		status int
		body   string
	}{
		{502, "bad gateway"},
		{401, "unauthorized"},
		{503, "unavailable"},
	} {
		_, err := serve(t, tc.status, tc.body).Status(ctx)
		var ue *UpstreamError
		if !errors.As(err, &ue) || ue.Status != tc.status || err.Error() != fmt.Sprintf("HTTP %d", tc.status) {
			t.Errorf("status %d = %v", tc.status, err)
		}
	}

	// A 302 is not followed: redirects must not turn a credential header into a
	// redirect target.
	var followed atomic.Bool
	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			followed.Store(true)
			return
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer redirectServer.Close()
	_, err = NewWuzAPI(redirectServer.URL, "fixture", redirectServer.Client()).Status(ctx)
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != http.StatusFound || followed.Load() {
		t.Fatalf("redirect = %v followed=%t", err, followed.Load())
	}
}

func TestWuzQR(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"data":{"QRCode":"data:image/png;base64,QQ=="}}`, "data:image/png;base64,QQ=="},
		{`{"data":{"qrcode":"data:image/png;base64,QQ=="}}`, "data:image/png;base64,QQ=="},
		{`{"data":{"qrcode":""}}`, ""},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/session/qr" {
				t.Error("unexpected QR request")
			}
			fmt.Fprint(w, tc.body)
		}))
		s := NewWuzAPI(server.URL, "fixture", server.Client())
		got, err := s.QR(ctx)
		server.Close()
		if err != nil || got != tc.want {
			t.Fatalf("QR = %q, %v", got, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "already logged in", 500)
	}))
	defer server.Close()
	if _, err := NewWuzAPI(server.URL, "fixture", server.Client()).QR(ctx); err == nil || err.Error() != "HTTP 500" {
		t.Fatalf("QR error = %v", err)
	}
}

func TestWuzEnsureSession(t *testing.T) {
	ctx := t.Context()
	type result struct {
		status, connect int
	}
	run := func(t *testing.T, connectedBefore bool, connectStatus int, connectedAfter bool) (result, error) {
		t.Helper()
		var statusCalls, connectCalls atomic.Int32
		var connected atomic.Bool
		connected.Store(connectedBefore)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("token") != "fixture" {
				t.Error("missing token header")
			}
			switch r.Method + " " + r.URL.Path {
			case "GET /session/status":
				statusCalls.Add(1)
				fmt.Fprintf(w, `{"data":{"connected":%t,"loggedIn":%t}}`, connected.Load(), connected.Load())
			case "POST /session/connect":
				connectCalls.Add(1)
				body, _ := json.Marshal(struct {
					Subscribe []string
					Immediate bool
				}{[]string{"Message"}, true})
				raw, _ := io.ReadAll(r.Body)
				var got struct {
					Subscribe []string
					Immediate bool
				}
				if string(raw) != string(body) || json.Unmarshal(raw, &got) != nil || !got.Immediate || strings.Join(got.Subscribe, ",") != "Message" {
					t.Errorf("connect body = %s", string(raw))
				}
				if connectStatus != 200 {
					http.Error(w, "conflict", connectStatus)
				}
				connected.Store(connectedAfter)
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		err := NewWuzAPI(server.URL, "fixture", server.Client()).EnsureSession(ctx)
		return result{int(statusCalls.Load()), int(connectCalls.Load())}, err
	}

	if got, err := run(t, true, 200, true); err != nil || got.connect != 0 || got.status != 1 {
		t.Fatalf("already connected: %+v %v", got, err)
	}
	if got, err := run(t, false, 200, true); err != nil || got.connect != 1 || got.status != 1 {
		t.Fatalf("connect: %+v %v", got, err)
	}
	if got, err := run(t, false, 409, true); err != nil || got.connect != 1 || got.status != 2 {
		t.Fatalf("409 race: %+v %v", got, err)
	}
	_, err := run(t, false, 500, false)
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != 500 {
		t.Fatalf("failed connect: %v", err)
	}
}

func TestWuzLogoutErrorsAndTimeout(t *testing.T) {
	ctx := t.Context()
	var mu sync.Mutex
	var method, path, body, token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		method, path, token, body = r.Method, r.URL.Path, r.Header.Get("token"), string(raw)
		mu.Unlock()
		if r.URL.Path == "/session/logout" {
			w.WriteHeader(200)
			return
		}
		http.Error(w, "unavailable", 503)
	}))
	defer server.Close()
	s := NewWuzAPI(server.URL, "fixture", server.Client())
	err := s.Logout(ctx)
	mu.Lock()
	gotMethod, gotPath, gotToken, gotBody := method, path, token, body
	mu.Unlock()
	if err != nil || gotMethod != "POST" || gotPath != "/session/logout" || gotToken != "fixture" || gotBody != "{}" {
		t.Fatalf("logout = %v %s %s %q", err, gotMethod, gotPath, gotBody)
	}
	err = s.SendText(ctx, "6281234567890", "hai")
	if err == nil || err.Error() != "HTTP 503" {
		t.Fatalf("send error = %v", err)
	}
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != 503 {
		t.Fatalf("typed error = %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer slow.Close()
	deadline, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = NewWuzAPI(slow.URL, "fixture", slow.Client()).Status(deadline)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout = %v", err)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closing := NewWuzAPI(closed.URL, "fixture", closed.Client())
	closed.Close()
	if _, err := closing.Status(ctx); !errors.Is(err, ErrTransport) {
		t.Fatalf("transport = %v", err)
	}
	if ErrTimeout.Error() != "timeout" || ErrTransport.Error() != "transport error" || ErrResponse.Error() != "invalid response" {
		t.Fatal("error strings changed")
	}
}

func TestSessionStatusPhone(t *testing.T) {
	for _, tc := range []struct{ jid, want string }{
		{"6281234567890:12@s.whatsapp.net", "+6281234567890"},
		{"6281234567890@s.whatsapp.net", "+6281234567890"},
		{"", ""},
		{"no-digits@s.whatsapp.net", ""},
		{"abc", ""},
	} {
		if got := (SessionStatus{JID: tc.jid}).Phone(); got != tc.want {
			t.Errorf("Phone(%q) = %q, want %q", tc.jid, got, tc.want)
		}
	}
}

func TestNormalizeAndValidateTemplate(t *testing.T) {
	if got := NormalizeTemplate(" \r\nHalo\r\n{link}\r\n "); got != "Halo\n{link}" {
		t.Fatalf("normalize = %q", got)
	}
	valid := []string{
		"Halo {link}",
		strings.Repeat("é", 994) + "{link}",
		"baris\n{link}\ttab",
		"👨‍👩‍👧 {link}",
		"@bykami.id {link}",
		NormalizeTemplate("Halo\r\n{link}"),
	}
	for _, body := range valid {
		if err := ValidateTemplate(body); err != nil {
			t.Errorf("valid %q rejected: %v", body, err)
		}
	}
	invalid := []string{
		"",
		"   ",
		"hello",
		"{link} {link}",
		"{nama} {link}",
		"{link} {",
		"{",
		"https://x.y {link}",
		"WWW.example {link}",
		"a\x00{link}",
		"a\u202e{link}",
		"a\u2066{link}",
		strings.Repeat("é", 995) + "{link}",
		"\xff{link}",
	}
	for _, body := range invalid {
		if err := ValidateTemplate(body); err == nil {
			t.Errorf("invalid %q accepted", body)
		}
	}
	// CRLF is normalised before validation, so it is valid through the public path.
	if err := ValidateTemplate("Halo\r\n{link}"); err != nil {
		t.Fatalf("CRLF template: %v", err)
	}
}

func TestTemplateVersions(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := &Fleet{DB: db, GalleryBase: "https://gallery.example/"}
	got, err := f.Template(ctx)
	if err != nil || got.Version != 0 || got.Body != DefaultTemplate || !got.At.IsZero() {
		t.Fatalf("empty template = %+v, %v", got, err)
	}
	if f.Preview(DefaultTemplate) != "Terima kasih sudah berfoto di bykami! Buka galeri kamu di https://gallery.example/g/contoh" {
		t.Fatalf("preview = %q", f.Preview(DefaultTemplate))
	}

	v1, err := f.SaveTemplate(ctx, "  Halo\r\n{link}  ", "dina")
	if err != nil || v1 != 1 {
		t.Fatal(v1, err)
	}
	got, err = f.Template(ctx)
	if err != nil || got.Version != 1 || got.Body != "Halo\n{link}" || got.By != "dina" || got.At.IsZero() {
		t.Fatalf("version 1 = %+v, %v", got, err)
	}
	if f.Preview(got.Body) != "Halo\nhttps://gallery.example/g/contoh" {
		t.Fatal("preview link")
	}
	v2, err := f.SaveTemplate(ctx, "Kedua {link}", "budi")
	if err != nil || v2 != 2 {
		t.Fatal(v2, err)
	}
	if got, err := f.Template(ctx); err != nil || got.Version != 2 || got.Body != "Kedua {link}" || got.By != "budi" {
		t.Fatalf("newest = %+v, %v", got, err)
	}
	history, err := f.TemplateHistory(ctx, 5)
	if err != nil || len(history) != 2 || history[0].Version != 2 || history[1].Version != 1 || history[0].By != "budi" {
		t.Fatalf("history = %+v, %v", history, err)
	}
	if history, err := f.TemplateHistory(ctx, 1); err != nil || len(history) != 1 || history[0].Version != 2 {
		t.Fatalf("limited history = %+v, %v", history, err)
	}
	if _, err := f.SaveTemplate(ctx, "tanpa link", "x"); err == nil {
		t.Fatal("invalid save accepted")
	}

	// A row that passes the DB CHECK but fails Go validation falls back with a warning.
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('{nama} {link}','bad')`); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	got, err = f.Template(ctx)
	if err != nil || got.Version != 0 || got.Body != DefaultTemplate {
		t.Fatalf("invalid stored template = %+v, %v", got, err)
	}
	if !strings.Contains(logs.String(), "whatsapp template invalid, using default") {
		t.Fatalf("missing fallback warning: %s", logs.String())
	}

	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES(?,'x')`, strings.Repeat("a", 995)+"{link}"); err == nil || !store.IsConstraint(err) {
		t.Fatalf("1001-rune insert = %v", err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('tanpa link','x')`); err == nil || !store.IsConstraint(err) {
		t.Fatalf("missing-link insert = %v", err)
	}
}

func TestDeliveryStats(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Unix()
	for _, q := range []string{
		`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TEST',0,0)`,
		`INSERT INTO booths(id,name,outlet_id) VALUES('b','Test','o')`,
		`INSERT INTO booth_galleries(id,token,booth_id,session_id) VALUES('g1','t1','b','s1'),('g2','t2','b','s2'),('g3','t3','b','s3')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		id, gallery, phone, state string
		created                   int64
	}{
		{"q", "g1", "628111111111", "queued", now - 10},
		{"s", "g2", "628222222222", "sent", now - 20},
		{"f", "g3", "628333333333", "failed", now - 30},
	} {
		if _, err := db.Exec(`INSERT INTO booth_deliveries(id,gallery_id,phone,consent_version,state,created_at) VALUES(?,?,?,'v',?,?)`, row.id, row.gallery, row.phone, row.state, row.created); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE booth_deliveries SET sent_at=? WHERE id='s'`, now-5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE booth_deliveries SET created_at=? WHERE id='f'`, now-15); err != nil {
		t.Fatal(err)
	}
	f := &Fleet{DB: db}
	stats, err := f.DeliveryStats(t.Context())
	if err != nil || stats.Queued != 1 || stats.Sent24h != 1 || stats.Failed24h != 1 || stats.LastSent != now-5 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
}
