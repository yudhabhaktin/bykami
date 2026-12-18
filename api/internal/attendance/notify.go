package attendance

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// notificationPayload is what a webhook receives (and what the Telegram text
// is composed from). It never contains the photo or any storage key, URL or
// hash: the admin link opens the authenticated PWA, which fetches the photo
// while it still exists.
type notificationPayload struct {
	Event              string   `json:"event"`
	AttendanceID       string   `json:"attendance_id"`
	CheckType          string   `json:"check_type"`
	Status             string   `json:"status"`
	IsLate             bool     `json:"is_late"`
	LateMinutes        int      `json:"late_minutes"`
	StaffName          string   `json:"staff_name"`
	EmployeeCode       string   `json:"employee_code"`
	OutletID           string   `json:"outlet_id"`
	OutletCode         string   `json:"outlet_code"`
	OutletName         string   `json:"outlet_name"`
	AttendanceDate     string   `json:"attendance_date"`
	ServerTimestampUTC string   `json:"server_timestamp_utc"`
	LocalTimeDisplay   string   `json:"local_time_display"`
	DistanceMeters     float64  `json:"distance_meters"`
	GPSAccuracyMeters  float64  `json:"gps_accuracy_meters"`
	MapsURL            string   `json:"maps_url"`
	SuspiciousFlags    []string `json:"suspicious_flags"`
	PhotoStatus        string   `json:"photo_status"`
	PhotoExpiresAt     string   `json:"photo_expires_at"`
	AdminURL           string   `json:"admin_url"`
	Text               string   `json:"text"`
}

type notifier struct {
	webhookURL     string
	webhookSecret  string
	telegramToken  string
	telegramChatID string
	client         *http.Client
}

func newNotifier(webhookURL, webhookSecret, telegramToken, telegramChatID string, client *http.Client) *notifier {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &notifier{
		webhookURL:     strings.TrimSpace(webhookURL),
		webhookSecret:  strings.TrimSpace(webhookSecret),
		telegramToken:  strings.TrimSpace(telegramToken),
		telegramChatID: strings.TrimSpace(telegramChatID),
		client:         client,
	}
}

// channel picks the configured provider: webhook first, then Telegram. Empty
// means notifications are off and no outbox row is written.
func (n *notifier) channel() string {
	if n.webhookURL != "" {
		return "WEBHOOK"
	}
	if n.telegramToken != "" && n.telegramChatID != "" {
		return "TELEGRAM"
	}
	return ""
}

func (n *notifier) send(ctx context.Context, channel string, payload notificationPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	switch channel {
	case "WEBHOOK":
		if n.webhookURL == "" {
			return errors.New("attendance: webhook is not configured")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhookURL, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("attendance: webhook request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "bykami-attendance/1")
		if n.webhookSecret != "" {
			req.Header.Set("X-Bykami-Signature", "sha256="+hmacHex(n.webhookSecret, body))
		}
		resp, err := n.client.Do(req)
		if err != nil {
			return fmt.Errorf("attendance: webhook: %w", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("attendance: webhook answered %s", resp.Status)
		}
		return nil

	case "TELEGRAM":
		if n.telegramToken == "" || n.telegramChatID == "" {
			return errors.New("attendance: telegram is not configured")
		}
		tgBody, err := json.Marshal(map[string]any{
			"chat_id":                  n.telegramChatID,
			"text":                     payload.Text,
			"disable_web_page_preview": true,
		})
		if err != nil {
			return err
		}
		endpoint := "https://api.telegram.org/bot" + n.telegramToken + "/sendMessage"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(tgBody))
		if err != nil {
			return fmt.Errorf("attendance: telegram request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := n.client.Do(req)
		if err != nil {
			return fmt.Errorf("attendance: telegram: %w", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("attendance: telegram answered %s", resp.Status)
		}
		return nil
	default:
		return fmt.Errorf("attendance: unknown notification channel %q", channel)
	}
}

func hmacHex(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// buildPayload composes the notification for one attendance row.
func (s *Service) buildPayload(rec logRecord) notificationPayload {
	loc := time.UTC
	if l, err := time.LoadLocation(rec.OutletTimezone); err == nil {
		loc = l
	}
	local := rec.ServerTimestamp.In(loc).Format("2006-01-02 15:04:05 MST")
	status := "ON_TIME"
	if rec.IsLate {
		status = "LATE"
	}
	code := rec.EmployeeCode
	staff := rec.StaffName
	if staff == "" {
		staff = rec.Email
	}
	if code != "" {
		staff = staff + " (" + code + ")"
	}
	header := "✅ ON TIME"
	if rec.IsLate {
		header = fmt.Sprintf("⚠️ LATE (+%d min)", rec.LateMinutes)
	}
	if rec.CheckType == CheckOut {
		header = "👋 CHECK-OUT"
	}
	lines := []string{
		header + " — " + staff,
		"Outlet: " + rec.OutletName,
		"Time: " + local,
		fmt.Sprintf("Distance: %.0f m from outlet (acc ±%.0f m)", rec.DistanceMeters, rec.AccuracyMeters),
		"Maps: https://maps.google.com/?q=" + fmt.Sprintf("%.7f,%.7f", rec.Latitude, rec.Longitude),
	}
	if len(rec.Flags) > 0 {
		lines = append(lines, "Flags: "+strings.Join(rec.Flags, ", "))
	}
	adminURL := s.public + "/admin/attendance?open=" + rec.ID
	lines = append(lines, "Photo (while available): "+adminURL)
	return notificationPayload{
		Event:              "attendance." + strings.ToLower(rec.CheckType),
		AttendanceID:       rec.ID,
		CheckType:          rec.CheckType,
		Status:             status,
		IsLate:             rec.IsLate,
		LateMinutes:        rec.LateMinutes,
		StaffName:          rec.StaffName,
		EmployeeCode:       rec.EmployeeCode,
		OutletID:           rec.OutletID,
		OutletCode:         rec.OutletCode,
		OutletName:         rec.OutletName,
		AttendanceDate:     rec.AttendanceDate,
		ServerTimestampUTC: FormatUTC(rec.ServerTimestamp),
		LocalTimeDisplay:   local,
		DistanceMeters:     round1(rec.DistanceMeters),
		GPSAccuracyMeters:  round1(rec.AccuracyMeters),
		MapsURL:            "https://maps.google.com/?q=" + fmt.Sprintf("%.7f,%.7f", rec.Latitude, rec.Longitude),
		SuspiciousFlags:    rec.Flags,
		PhotoStatus:        rec.PhotoStatus,
		PhotoExpiresAt:     FormatUTC(rec.PhotoExpiresAt),
		AdminURL:           adminURL,
		Text:               strings.Join(lines, "\n"),
	}
}

// leaseSeconds is how long a dispatcher holds a row before another attempt may
// pick it up. Longer than the HTTP timeout so two senders cannot overlap.
const leaseSeconds = 120

func backoffFor(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 1 * time.Minute
	case 2:
		return 5 * time.Minute
	case 3:
		return 30 * time.Minute
	case 4:
		return 2 * time.Hour
	default:
		return 12 * time.Hour
	}
}

// dispatchOutbox sends one PENDING outbox row. It leases the row in the
// database first so the async post-check-in send and the retry worker cannot
// both send the same notification.
func (s *Service) dispatchOutbox(ctx context.Context, id string) {
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
		UPDATE attendance_outbox
		   SET attempt_count = attempt_count + 1, next_retry_at = ?
		 WHERE id = ? AND status = 'PENDING' AND next_retry_at <= ?`,
		now.Add(leaseSeconds*time.Second).Unix(), id, now.Unix())
	if err != nil {
		s.log.Error("attendance: lease outbox row", "id", id, "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}

	var (
		attempt int
		channel string
		logID   string
	)
	if err := s.db.QueryRowContext(ctx,
		`SELECT attempt_count, channel, attendance_log_id FROM attendance_outbox WHERE id = ?`, id).
		Scan(&attempt, &channel, &logID); err != nil {
		s.log.Error("attendance: read outbox row", "id", id, "err", err)
		return
	}
	rec, err := s.logByID(ctx, logID)
	if err != nil {
		s.failOutbox(ctx, id, attempt, fmt.Sprintf("attendance row gone: %v", err))
		return
	}
	payload := s.buildPayload(rec)
	sendErr := s.notifier.send(ctx, channel, payload)
	if sendErr == nil {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE attendance_outbox SET status = 'SENT', sent_at = ?, last_error = NULL WHERE id = ?`,
			s.now().Unix(), id); err != nil {
			s.log.Error("attendance: mark outbox sent", "id", id, "err", err)
		}
		return
	}
	s.failOutbox(ctx, id, attempt, sanitizeDeliveryError(sendErr))
}

// sanitizeDeliveryError keeps only the transport operation and its underlying
// cause. Go's *url.Error embeds the full request URL, and notification URLs
// carry credentials (Telegram's bot token in the path, webhook query secrets),
// so raw send errors must never be persisted to attendance_outbox.last_error.
func sanitizeDeliveryError(err error) string {
	if err == nil {
		return ""
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Err == nil {
			return ue.Op + ": delivery failed"
		}
		return ue.Op + ": " + sanitizeDeliveryError(ue.Err)
	}
	return err.Error()
}

func (s *Service) failOutbox(ctx context.Context, id string, attempt int, msg string) {
	if len(msg) > 500 {
		msg = msg[:500]
	}
	now := s.now()
	if attempt >= outboxMaxAttempts {
		_, _ = s.db.ExecContext(ctx,
			`UPDATE attendance_outbox SET status = 'FAILED', last_error = ?, next_retry_at = ? WHERE id = ?`,
			msg, now.Unix(), id)
		return
	}
	_, _ = s.db.ExecContext(ctx,
		`UPDATE attendance_outbox SET last_error = ?, next_retry_at = ? WHERE id = ?`,
		msg, now.Add(backoffFor(attempt)).Unix(), id)
}

// DispatchPending retries every PENDING outbox row that is due. Called by the
// background scheduler; also callable from tests.
func (s *Service) DispatchPending(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM attendance_outbox WHERE status = 'PENDING' AND next_retry_at <= ? ORDER BY next_retry_at LIMIT 50`,
		s.now().Unix())
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, id := range ids {
		s.dispatchOutbox(ctx, id)
	}
	return len(ids), nil
}

// OutboxRow is the admin/debug view of notification delivery.
type OutboxRow struct {
	ID           string `json:"id"`
	AttendanceID string `json:"attendance_log_id"`
	Channel      string `json:"channel"`
	Status       string `json:"status"`
	AttemptCount int    `json:"attempt_count"`
	NextRetryAt  string `json:"next_retry_at"`
	LastError    string `json:"last_error,omitempty"`
	SentAt       string `json:"sent_at,omitempty"`
}

// OutboxRows lists recent outbox rows, newest first.
func (s *Service) OutboxRows(ctx context.Context, limit int) ([]OutboxRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, attendance_log_id, channel, status, attempt_count, next_retry_at, last_error, sent_at
		  FROM attendance_outbox ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OutboxRow{}
	for rows.Next() {
		var r OutboxRow
		var next int64
		var errText sql.NullString
		var sentAt sql.NullInt64
		if err := rows.Scan(&r.ID, &r.AttendanceID, &r.Channel, &r.Status, &r.AttemptCount, &next, &errText, &sentAt); err != nil {
			return nil, err
		}
		r.NextRetryAt = FormatUTC(time.Unix(next, 0).UTC())
		r.LastError = errText.String
		if sentAt.Valid {
			r.SentAt = FormatUTC(time.Unix(sentAt.Int64, 0).UTC())
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
