package booths

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/phone"
)

type WuzAPI struct {
	endpoint, token string
	client          http.Client
}

func NewWuzAPI(base, token string, client *http.Client) *WuzAPI {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	token = strings.TrimSpace(token)
	u, err := url.Parse(base)
	if token == "" || err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	s := &WuzAPI{base + "/chat/send/text", token, *client}
	s.client.CheckRedirect = noRedirect
	return s
}

// Keep upstream bodies and transport errors out of the database and logs.
func (s *WuzAPI) send(ctx context.Context, to, link string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payload, _ := json.Marshal(struct{ Phone, Body string }{to, "Terima kasih sudah berfoto di bykami! Buka galeri kamu di " + link})
	req, err := http.NewRequestWithContext(ctx, "POST", s.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "invalid endpoint"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", s.token)
	resp, err := s.client.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if err != nil {
		return "transport error"
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return ""
}

var mobileInput = regexp.MustCompile(`^\+?[0-9 ().-]{9,32}$`)

func (f *Fleet) QueueDelivery(ctx context.Context, booth, session, raw, consent string) (Document, error) {
	if f.Sender == nil {
		return nil, ErrUnavailable
	}
	raw = strings.TrimSpace(raw)
	normalized, err := phone.Normalize(raw)
	if err != nil || !mobileInput.MatchString(raw) || !mediaID.MatchString(consent) {
		return nil, ErrInvalid
	}
	g, err := f.Gallery(ctx, booth, session)
	if err != nil {
		return nil, err
	}
	var id, state string
	err = f.DB.QueryRowContext(ctx, `INSERT INTO booth_deliveries(id,gallery_id,phone,consent_version)
 VALUES(?,?,?,?) ON CONFLICT(gallery_id,phone) DO UPDATE SET phone=excluded.phone RETURNING id,state`,
		rand.Text(), g.ID, phone.WhatsApp(normalized), consent).Scan(&id, &state)
	return Document{"delivery_id": id, "state": state, "gallery_id": g.ID}, err
}

const maxAttempts = 4

// Claim one row for a minute so another worker cannot pick it up during
// the ten-second HTTP request. A crash releases the row after the lease.
func (f *Fleet) SendNext(ctx context.Context, log *slog.Logger) (bool, error) {
	if f.Sender == nil {
		return false, nil
	}
	var id, to, token string
	var attempts int
	err := f.DB.QueryRowContext(ctx, `UPDATE booth_deliveries SET next_at=unixepoch()+60
 WHERE id=(SELECT d.id FROM booth_deliveries d JOIN booth_galleries g ON g.id=d.gallery_id
 WHERE d.state='queued' AND d.next_at<=unixepoch() AND g.expires_at>unixepoch()
 ORDER BY d.next_at LIMIT 1)
 RETURNING id,phone,attempts,(SELECT token FROM booth_galleries WHERE id=booth_deliveries.gallery_id)`).Scan(&id, &to, &attempts, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	failure := f.Sender.send(ctx, to, f.galleryURL(token))
	attempts++
	state := "sent"
	delay := 0
	if failure != "" {
		state = "failed"
		if attempts < maxAttempts {
			state = "queued"
			delay = 15 << (attempts - 1)
		}
		log.Warn("gallery delivery failed", "id", id, "phone", to[:3]+"***"+to[len(to)-2:], "attempt", attempts, "reason", failure)
	}
	_, err = f.DB.ExecContext(ctx, `UPDATE booth_deliveries SET attempts=?,state=?,next_at=unixepoch()+?,
 last_error=nullif(?,''),sent_at=CASE WHEN ?='sent' THEN unixepoch() END WHERE id=?`, attempts, state, delay, failure, state, id)
	return true, err
}

func (f *Fleet) RunDeliveries(ctx context.Context, log *slog.Logger) {
	if f.Sender == nil {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		sent, err := f.SendNext(ctx, log)
		if err != nil {
			log.Error("gallery queue unavailable")
		} else if sent {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
