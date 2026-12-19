package booths

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/phone"
)

var (
	ErrTimeout   = errors.New("timeout")
	ErrTransport = errors.New("transport error")
	ErrResponse  = errors.New("invalid response")
)

// UpstreamError keeps the status code and nothing else, so error strings and
// last_error values stay byte-identical while handlers can classify them.
type UpstreamError struct{ Status int }

func (e *UpstreamError) Error() string { return fmt.Sprintf("HTTP %d", e.Status) }

type WuzAPI struct {
	endpoint, token string
	client          http.Client
}

func NewWuzAPI(base, token string, client *http.Client) *WuzAPI {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	token = strings.TrimSpace(token)
	u, err := url.Parse(base)
	if token == "" || err != nil || u.Hostname() == "" || strings.ContainsAny(token, " \t\r\n") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	s := &WuzAPI{base, token, *client}
	s.client.CheckRedirect = noRedirect
	return s
}

// Keep upstream bodies and transport errors out of the database and logs.
func (s *WuzAPI) request(ctx context.Context, path string, input, output any) error {
	if !s.Configured() {
		return ErrUnavailable
	}
	timeout := 10 * time.Second
	if input == nil {
		timeout = 5 * time.Second
	} else if path == "/session/connect" {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	method := http.MethodGet
	var payload []byte
	if input != nil {
		method = http.MethodPost
		payload, _ = json.Marshal(input)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", s.token)
	resp, err := s.client.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	if err != nil {
		return ErrTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &UpstreamError{Status: resp.StatusCode}
	}
	if output != nil {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrTimeout
		}
		if err != nil {
			return ErrTransport
		}
		if json.Unmarshal(b, output) != nil {
			return ErrResponse
		}
	}
	return nil
}

func deliveryPhone(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	normalized, err := phone.Normalize(raw)
	if err != nil || !mobileInput.MatchString(raw) {
		return "", ErrInvalid
	}
	return phone.WhatsApp(normalized), nil
}

var mobileInput = regexp.MustCompile(`^\+?[0-9 ().-]{9,32}$`)

func (f *Fleet) QueueDelivery(ctx context.Context, booth, session, raw, consent string) (Document, error) {
	if !f.Sender.Configured() {
		return nil, ErrUnavailable
	}
	to, err := deliveryPhone(raw)
	if err != nil || !mediaID.MatchString(consent) {
		return nil, ErrInvalid
	}
	g, err := f.Gallery(ctx, booth, session)
	if err != nil {
		return nil, err
	}
	var id, state string
	err = f.DB.QueryRowContext(ctx, `INSERT INTO booth_deliveries(id,gallery_id,phone,consent_version)
 VALUES(?,?,?,?) ON CONFLICT(gallery_id,phone) DO UPDATE SET phone=excluded.phone RETURNING id,state`,
		rand.Text(), g.ID, to, consent).Scan(&id, &state)
	return Document{"delivery_id": id, "state": state, "gallery_id": g.ID}, err
}

const maxAttempts = 4

// Claim one row for a minute so another worker cannot pick it up during
// the ten-second HTTP request. A crash releases the row after the lease.
func (f *Fleet) SendNext(ctx context.Context, log *slog.Logger) (bool, error) {
	if !f.Sender.Configured() || time.Now().Unix() < f.offlineUntil.Load() {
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
	hold := func() (bool, error) {
		f.offlineUntil.Store(time.Now().Add(time.Minute).Unix())
		if log != nil {
			log.Warn("whatsapp sender offline; holding queue")
		}
		_, err := f.DB.ExecContext(ctx, `UPDATE booth_deliveries SET next_at=unixepoch()+60,last_error='sender offline' WHERE id=?`, id)
		return false, err
	}
	// Above is checked before sending, not only after a failure, so an
	// unlinked or unreachable sender never spends an attempt. Any delivered
	// state requires both connected and loggedIn; every other state holds.
	if !f.senderHealthy(ctx) {
		return hold()
	}
	body, err := f.message(ctx, token)
	if err != nil {
		return false, err
	}
	failure := ""
	if err = f.Sender.SendText(ctx, to, body); err != nil {
		if !f.senderHealthy(ctx) {
			return hold()
		}
		failure = err.Error()
	}
	attempts++
	state := "sent"
	delay := 0
	if failure != "" {
		state = "failed"
		if attempts < maxAttempts {
			state = "queued"
			delay = 15 << (attempts - 1)
		}
		if log != nil {
			log.Warn("gallery delivery failed", "id", id, "phone", to[:3]+"***"+to[len(to)-2:], "attempt", attempts, "reason", failure)
		}
	}
	_, err = f.DB.ExecContext(ctx, `UPDATE booth_deliveries SET attempts=?,state=?,next_at=unixepoch()+?,
 last_error=nullif(?,''),sent_at=CASE WHEN ?='sent' THEN unixepoch() END WHERE id=?`, attempts, state, delay, failure, state, id)
	return true, err
}

func (f *Fleet) senderHealthy(ctx context.Context) bool {
	st, err := f.Sender.Status(ctx)
	return err == nil && st.Connected && st.LoggedIn
}

func (f *Fleet) RunDeliveries(ctx context.Context, log *slog.Logger) {
	if !f.Sender.Configured() {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		if _, err := f.SendNext(ctx, log); err != nil {
			if log != nil {
				log.Error("gallery queue unavailable")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
