package booths

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

type senderFake struct {
	mu          sync.Mutex
	connected   bool
	loggedIn    bool
	statusCode  int
	sendStatus  int
	statusCalls int
	sendCalls   int
	sent        []string
}

func (f *senderFake) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /session/status":
			f.statusCalls++
			if f.statusCode != 0 {
				http.Error(w, "fixture upstream text", f.statusCode)
				return
			}
			fmt.Fprintf(w, `{"data":{"connected":%t,"loggedIn":%t,"jid":"6281234567890:12@s.whatsapp.net"}}`, f.connected, f.loggedIn)
		case "POST /chat/send/text":
			f.sendCalls++
			var msg struct{ Phone, Body string }
			if json.NewDecoder(r.Body).Decode(&msg) != nil {
				t.Error("bad send body")
			}
			f.sent = append(f.sent, msg.Body)
			if f.sendStatus != 0 && f.sendStatus != 200 {
				http.Error(w, "no session", f.sendStatus)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"Id":"x"}}`)
		default:
			t.Errorf("unexpected WuzAPI request %s %s", r.Method, r.URL.Path)
		}
	})
}

func openBoothDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TEST',0,0);
 INSERT INTO booths(id,name,outlet_id) VALUES('b','Test','o')`); err != nil {
		t.Fatal(err)
	}
	return db
}

func seedDelivery(t *testing.T, db *sql.DB, id, gallery, phone string, expiry int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO booth_galleries(id,token,booth_id,session_id,expires_at) VALUES(?,?, 'b', ?, ?)
 ON CONFLICT(id) DO UPDATE SET expires_at=excluded.expires_at`, gallery, "tok-"+gallery, "s-"+gallery, expiry); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO booth_deliveries(id,gallery_id,phone,consent_version) VALUES(?,?,?,'v')`, id, gallery, phone); err != nil {
		t.Fatal(err)
	}
}

func deliveryState(t *testing.T, db *sql.DB, id string) (state string, attempts int, lastError string, nextAt int64) {
	t.Helper()
	if err := db.QueryRow(`SELECT state,attempts,coalesce(last_error,''),next_at FROM booth_deliveries WHERE id=?`, id).Scan(&state, &attempts, &lastError, &nextAt); err != nil {
		t.Fatal(err)
	}
	return
}

func TestDeliveryHoldsWhileSenderUnlinkedOrDown(t *testing.T) {
	ctx := t.Context()
	db := openBoothDB(t)
	now := time.Now().Unix()
	seedDelivery(t, db, "d1", "g1", "6281234567890", now+3600)
	fake := &senderFake{statusCode: 500, sendStatus: 500}
	server := httptest.NewServer(fake.handler(t))
	defer server.Close()
	f := &Fleet{DB: db, Sender: NewWuzAPI(server.URL, "fixture", server.Client()), GalleryBase: "https://gallery.example"}
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))

	// WuzAPI answers 500 "no session" (S2): the row is held, not attempted.
	ok, err := f.SendNext(ctx, log)
	if ok || err != nil {
		t.Fatal(ok, err)
	}
	fake.mu.Lock()
	sends, statuses := fake.sendCalls, fake.statusCalls
	fake.mu.Unlock()
	if sends != 0 {
		t.Fatalf("sent while unlinked: %d", sends)
	}
	state, attempts, lastError, nextAt := deliveryState(t, db, "d1")
	if state != "queued" || attempts != 0 || lastError != "sender offline" || nextAt <= now {
		t.Fatalf("held row = %s attempts=%d error=%q next=%d", state, attempts, lastError, nextAt)
	}
	if !strings.Contains(logs.String(), "whatsapp sender offline; holding queue") {
		t.Fatalf("missing hold log: %s", logs.String())
	}
	if f.offlineUntil.Load() <= now {
		t.Fatal("offline gate not set")
	}
	// The in-process gate suppresses further status calls until it expires.
	if ok, err := f.SendNext(ctx, log); ok || err != nil {
		t.Fatal(ok, err)
	}
	fake.mu.Lock()
	if fake.statusCalls != statuses || fake.sendCalls != 0 {
		t.Fatalf("gate did not suppress work: statuses %d->%d sends %d", statuses, fake.statusCalls, fake.sendCalls)
	}
	fake.mu.Unlock()

	// Gateway 502 is the same hold path, still without spending an attempt.
	if _, err := db.Exec(`UPDATE booth_galleries SET expires_at=? WHERE id='g1'`, now+3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE booth_deliveries SET next_at=0 WHERE id='d1'`); err != nil {
		t.Fatal(err)
	}
	f.offlineUntil.Store(0)
	fake.mu.Lock()
	fake.connected, fake.loggedIn, fake.statusCode, fake.sendStatus = false, false, 502, 500
	fake.mu.Unlock()
	if ok, err := f.SendNext(ctx, log); ok || err != nil {
		t.Fatal(ok, err)
	}
	if state, attempts, lastError, _ := deliveryState(t, db, "d1"); state != "queued" || attempts != 0 || lastError != "sender offline" {
		t.Fatalf("502 hold = %s %d %q", state, attempts, lastError)
	}

	// Relink: fake becomes healthy, gate expires and the row is sent once,
	// with exactly one attempt spent.
	f.offlineUntil.Store(time.Now().Add(-time.Second).Unix())
	if _, err := db.Exec(`UPDATE booth_deliveries SET next_at=0 WHERE id='d1'`); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.connected, fake.loggedIn, fake.statusCode, fake.sendStatus = true, true, 0, 200
	fake.mu.Unlock()
	ok, err = f.SendNext(ctx, log)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if state, attempts, lastError, _ := deliveryState(t, db, "d1"); state != "sent" || attempts != 1 || lastError != "" {
		t.Fatalf("after relink = %s %d %q", state, attempts, lastError)
	}
	fake.mu.Lock()
	if fake.sendCalls != 1 || len(fake.sent) != 1 || !strings.HasPrefix(fake.sent[0], "Terima kasih sudah berfoto di bykami! Buka galeri kamu di https://gallery.example/g/") {
		t.Fatalf("send after relink = %d %v", fake.sendCalls, fake.sent)
	}
	fake.mu.Unlock()
}

func TestDeliveryStopsAtGalleryExpiry(t *testing.T) {
	ctx := t.Context()
	db := openBoothDB(t)
	now := time.Now().Unix()
	seedDelivery(t, db, "d1", "g1", "6281234567890", now-1)
	fake := &senderFake{connected: true, loggedIn: true}
	server := httptest.NewServer(fake.handler(t))
	defer server.Close()
	f := &Fleet{DB: db, Sender: NewWuzAPI(server.URL, "fixture", server.Client()), GalleryBase: "https://gallery.example"}
	if ok, err := f.SendNext(ctx, slog.Default()); ok || err != nil {
		t.Fatal(ok, err)
	}
	if state, attempts, _, _ := deliveryState(t, db, "d1"); state != "queued" || attempts != 0 {
		t.Fatalf("expired gallery row = %s %d", state, attempts)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.statusCalls != 0 || fake.sendCalls != 0 {
		t.Fatalf("expired gallery made requests: %d/%d", fake.statusCalls, fake.sendCalls)
	}
}

func TestDeliveryMessageFailureSpendsAttempts(t *testing.T) {
	ctx := t.Context()
	db := openBoothDB(t)
	now := time.Now().Unix()
	seedDelivery(t, db, "d1", "g1", "6281234567890", now+3600)
	fake := &senderFake{connected: true, loggedIn: true, sendStatus: 500}
	server := httptest.NewServer(fake.handler(t))
	defer server.Close()
	f := &Fleet{DB: db, Sender: NewWuzAPI(server.URL, "fixture", server.Client()), GalleryBase: "https://gallery.example"}
	for i := 1; i <= 4; i++ {
		if _, err := db.Exec(`UPDATE booth_deliveries SET next_at=0 WHERE id='d1'`); err != nil {
			t.Fatal(err)
		}
		ok, err := f.SendNext(ctx, slog.Default())
		if !ok || err != nil {
			t.Fatalf("attempt %d: %v %v", i, ok, err)
		}
		state, attempts, lastError, nextAt := deliveryState(t, db, "d1")
		wantState := "queued"
		if i == 4 {
			wantState = "failed"
		}
		if state != wantState || attempts != i || lastError != "HTTP 500" || (i < 4 && nextAt <= now) {
			t.Fatalf("attempt %d: %s attempts=%d error=%q next=%d", i, state, attempts, lastError, nextAt)
		}
	}
	if _, err := db.Exec(`UPDATE booth_deliveries SET next_at=0 WHERE id='d1'`); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.SendNext(ctx, slog.Default()); ok || err != nil {
		t.Fatal(ok, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.sendCalls != 4 {
		t.Fatalf("send calls = %d", fake.sendCalls)
	}
}

func TestDeliveryPacingSendsOnePerTick(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := openBoothDB(t)
	now := time.Now().Unix()
	seedDelivery(t, db, "d1", "g1", "6281234567890", now+3600)
	seedDelivery(t, db, "d2", "g2", "6281234567891", now+3600)
	fake := &senderFake{connected: true, loggedIn: true}
	server := httptest.NewServer(fake.handler(t))
	defer server.Close()
	// Signal the first send so the test does not depend on wall-clock sleeps.
	sentCh := make(chan struct{}, 1)
	fake.mu.Lock()
	fake.sendStatus = 200
	fake.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f := &Fleet{DB: db, Sender: NewWuzAPI(server.URL, "fixture", server.Client()), GalleryBase: "https://gallery.example"}
		// Wrap the first send by polling for it inside RunDeliveries' tick.
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				fake.mu.Lock()
				n := fake.sendCalls
				fake.mu.Unlock()
				if n >= 1 {
					sentCh <- struct{}{}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
		f.RunDeliveries(ctx, slog.Default())
	}()
	select {
	case <-sentCh:
	case <-time.After(3 * time.Second):
		t.Fatal("no send within timeout")
	}
	time.Sleep(150 * time.Millisecond)
	fake.mu.Lock()
	if fake.sendCalls != 1 {
		t.Fatalf("sent %d rows within one tick, want 1", fake.sendCalls)
	}
	fake.mu.Unlock()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunDeliveries did not stop")
	}
	// Both rows were due and the second remains queued for the next tick.
	state, _, _, _ := deliveryState(t, db, "d2")
	if state != "queued" {
		t.Fatalf("second row state = %s", state)
	}
}
