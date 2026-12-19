package httpapi_test

import (
	"encoding/json"
	"fmt"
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
	if booths.DefaultTemplate != "Terima kasih sudah berfoto di bykami! Buka galeri kamu di {link}" {
		t.Fatal("default template changed")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("token") != "fixture" {
			t.Error("unexpected token")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /session/status":
			fmt.Fprint(w, `{"data":{"connected":true,"loggedIn":true,"jid":"6281234567890:12@s.whatsapp.net"}}`)
		case "POST /chat/send/text":
			var msg struct{ Phone, Body string }
			if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Phone != "6281234567890" || !strings.Contains(msg.Body, "https://gallery.example/g/") {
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
				time.Sleep(300 * time.Millisecond)
			}
		default:
			t.Error("unexpected WuzAPI request", r.Method, r.URL.Path)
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
	version, err := m.SaveTemplate(ctx, " Halo\n{link} ", "operator")
	if err != nil || version != 1 {
		t.Fatal(version, err)
	}
	var by, body string
	if err := m.DB.QueryRow("SELECT created_by,body FROM whatsapp_templates WHERE version=1").Scan(&by, &body); err != nil || by != "operator" || body != "Halo\n{link}" {
		t.Fatal(by, body, err)
	}
	step(false)
	due()
	step(true)
	check("sent", 2, "")
	if field(t, m.call("deliveries", input, 200), "state") != "sent" {
		t.Fatal("resubmitted")
	}
	step(false)
	m.Sender = booths.NewWuzAPI(server.URL, "fixture", &http.Client{Timeout: 100 * time.Millisecond})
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
	// A newest row that satisfies the database CHECK but fails Go validation
	// must never be sent: Template falls back to the built-in default.
	if _, err := m.DB.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('{nama} {link}','bad')`); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Template(ctx); err != nil || got.Version != 0 || got.Body != booths.DefaultTemplate {
		t.Fatalf("invalid stored template = %+v, %v", got, err)
	}
	if _, err := m.DB.Exec("UPDATE booth_galleries SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	if err := m.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	count(0)
}
