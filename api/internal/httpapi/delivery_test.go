package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
)

func TestDeliveryQueue(t *testing.T) {
	m := newMedia(t)
	ctx := t.Context()
	m.GalleryBase = "https://gallery.example/"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct{ Phone, Body string }
		if r.Method != "POST" || r.URL.Path != "/chat/send/text" || r.Header.Get("token") != "fixture" || json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Phone != "6281234567890" || !strings.Contains(msg.Body, "https://gallery.example/g/") {
			t.Error("unexpected WuzAPI request")
		}
		switch calls.Add(1) {
		case 1:
			if !strings.HasPrefix(msg.Body, "Terima kasih sudah berfoto di bykami! Buka galeri kamu di https://gallery.example/g/") {
				t.Error("default message")
			}
			http.Error(w, "fixture 6281234567890", 502)
		case 2:
			if !strings.HasPrefix(msg.Body, "Halo\nhttps://gallery.example/g/") {
				t.Error("stored message")
			}
			w.WriteHeader(200)
		default:
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer server.Close()
	input := `{"session_id":"s","phone":"0812-3456-7890","consent_version":"kiosk-consent-2026-07"}`
	m.Sender = booths.NewWuzAPI(server.URL, "", server.Client())
	m.call("deliveries", input, 503)
	m.Sender = booths.NewWuzAPI("", "fixture", server.Client())
	m.call("deliveries", input, 503)
	m.Sender = booths.NewWuzAPI(server.URL, "fixture", server.Client())
	m.call("deliveries", `{"session_id":"s","phone":"081234567890"}`, 400)
	m.call("deliveries", strings.Replace(input, "0812", "oops", 1), 400)
	count := func(want int) {
		var n int
		if err := m.DB.QueryRow("SELECT count(*) FROM booth_deliveries").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	count(0)
	first := m.call("deliveries", input, 200)
	if field(t, first, "state") != "queued" || first != m.call("deliveries", strings.Replace(input, "0812", "+62812", 1), 200) {
		t.Fatal(first)
	}
	count(1)
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	step := func(want bool) {
		t.Helper()
		ok, err := m.SendNext(ctx, log)
		if err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	check := func(state string, attempts int, reason string) {
		t.Helper()
		var n int
		err := m.DB.QueryRow(`SELECT count(*) FROM booth_deliveries WHERE state=? AND attempts=? AND coalesce(last_error,'')=?
 AND (sent_at IS NOT NULL)=(state='sent') AND (state!='queued' OR next_at>unixepoch())
 AND phone='6281234567890' AND consent_version='kiosk-consent-2026-07'`, state, attempts, reason).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal(state, n, err, logs.String())
		}
	}
	due := func() {
		if _, err := m.DB.Exec("UPDATE booth_deliveries SET next_at=0"); err != nil {
			t.Fatal(err)
		}
	}
	step(true)
	check("queued", 1, "HTTP 502")
	if err := m.SaveTemplate(ctx, " Halo\n{link} ", "operator"); err != nil {
		t.Fatal(err)
	}
	var op string
	if err := m.DB.QueryRow("SELECT updated_by FROM whatsapp_settings").Scan(&op); err != nil || op != "operator" {
		t.Fatal(err)
	}
	defer func() {
		if _, err := m.DB.Exec("UPDATE whatsapp_settings SET template='invalid'"); err != nil {
			t.Error(err)
		}
		if got, err := m.Template(ctx); got != booths.DefaultTemplate || err != nil {
			t.Error("fallback")
		}
	}()
	step(false)
	due()
	step(true)
	check("sent", 2, "")
	if field(t, m.call("deliveries", input, 200), "state") != "sent" {
		t.Fatal("resubmitted")
	}
	step(false)
	m.Sender = booths.NewWuzAPI(server.URL, "fixture", &http.Client{Timeout: 25 * time.Millisecond})
	m.call("deliveries", strings.Replace(input, `"s"`, `"two"`, 1), 200)
	for range 4 {
		due()
		step(true)
	}
	check("failed", 4, "timeout")
	due()
	step(false)
	if strings.Contains(logs.String(), "fixture") || strings.Contains(logs.String(), "345678") {
		t.Fatal("sensitive logs")
	}
	if _, err := m.DB.Exec("UPDATE booth_galleries SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	if err := m.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	count(0)
}
