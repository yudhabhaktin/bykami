package booths

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type SessionStatus struct {
	Connected bool   `json:"connected"`
	LoggedIn  bool   `json:"loggedIn"`
	JID       string `json:"jid"`
}

// Phone is the masked-free E.164 form for display: the digits before `:` or
// `@`, prefixed with `+`. The raw JID is never rendered in the console.
func (s SessionStatus) Phone() string {
	raw := s.JID
	if i := strings.IndexAny(raw, ":@"); i >= 0 {
		raw = raw[:i]
	}
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "+" + b.String()
}

func (s *WuzAPI) Configured() bool { return s != nil && s.endpoint != "" && s.token != "" }

func (s *WuzAPI) Status(ctx context.Context) (SessionStatus, error) {
	var out struct{ Data *SessionStatus }
	if err := s.request(ctx, "/session/status", nil, &out); err != nil {
		var ue *UpstreamError
		if errors.As(err, &ue) && ue.Status == 500 {
			// WuzAPI answers 500 "no session" before the first connect, after a
			// QR timeout, and after logout. That is S2, not an unreachable gateway.
			return SessionStatus{}, nil
		}
		return SessionStatus{}, err
	}
	if out.Data == nil {
		return SessionStatus{}, ErrResponse
	}
	return *out.Data, nil
}

func (s *WuzAPI) QR(ctx context.Context) (string, error) {
	var out struct{ Data struct{ QRCode string } }
	err := s.request(ctx, "/session/qr", nil, &out)
	return out.Data.QRCode, err
}

func (s *WuzAPI) Connect(ctx context.Context) error {
	return s.request(ctx, "/session/connect", struct {
		Subscribe []string
		Immediate bool
	}{[]string{"Message"}, true}, nil)
}

// EnsureSession starts a session unless one is already connected. Two admins
// or a double click must not error.
func (s *WuzAPI) EnsureSession(ctx context.Context) error {
	if st, err := s.Status(ctx); err != nil || st.Connected {
		return err
	}
	if err := s.Connect(ctx); err != nil {
		if st, e := s.Status(ctx); e == nil && st.Connected {
			return nil
		}
		return err
	}
	return nil
}

func (s *WuzAPI) Logout(ctx context.Context) error {
	return s.request(ctx, "/session/logout", struct{}{}, nil)
}
func (s *WuzAPI) SendText(ctx context.Context, to, body string) error {
	return s.request(ctx, "/chat/send/text", struct{ Phone, Body string }{to, body}, nil)
}

const DefaultTemplate = "Terima kasih sudah berfoto di bykami! Buka galeri kamu di {link}"

const SampleToken = "contoh"

// NormalizeTemplate collapses line endings and trims surrounding whitespace so
// that the confirm binding and the stored version see the same text.
func NormalizeTemplate(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// ValidateTemplate expects a normalised template. Rules, in order:
// non-empty, valid UTF-8 and <= 1000 runes, exactly one {link}, no other
// braces, no other links, no control characters except newline and tab, and no
// bidi controls. ZWJ and other emoji joiners remain allowed.
func ValidateTemplate(s string) error {
	s = NormalizeTemplate(s)
	switch {
	case s == "":
		return errors.New("Pesan tidak boleh kosong.")
	case !utf8.ValidString(s):
		return errors.New("Pesan tidak valid.")
	case utf8.RuneCountInString(s) > 1000:
		return fmt.Errorf("Gunakan maksimal 1000 karakter (sekarang %d).", utf8.RuneCountInString(s))
	case strings.Count(s, "{link}") != 1:
		return errors.New("Sertakan {link} tepat satu kali.")
	}
	outside := strings.ReplaceAll(s, "{link}", "")
	if strings.ContainsAny(outside, "{}") {
		return errors.New("Hanya {link} yang boleh ditulis di dalam kurung kurawal.")
	}
	lower := strings.ToLower(outside)
	if strings.Contains(lower, "://") || strings.Contains(lower, "www.") {
		return errors.New("Hapus tautan lain; hanya {link} yang diizinkan.")
	}
	for _, r := range s {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return errors.New("Hapus karakter kontrol atau penanda arah teks.")
		}
		if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return errors.New("Hapus karakter kontrol atau penanda arah teks.")
		}
	}
	return nil
}

// TemplateVersion is one audited template row; Version 0 is the built-in default.
type TemplateVersion struct {
	Version int
	Body    string
	By      string
	At      time.Time
}

// Template returns the newest row if it is valid, otherwise the built-in
// default. A stored row that later fails validation is never sent.
func (f *Fleet) Template(ctx context.Context) (TemplateVersion, error) {
	var v TemplateVersion
	var created int64
	err := f.DB.QueryRowContext(ctx, `SELECT version,body,created_by,created_at FROM whatsapp_templates ORDER BY version DESC LIMIT 1`).
		Scan(&v.Version, &v.Body, &v.By, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return TemplateVersion{Body: DefaultTemplate}, nil
	}
	if err != nil {
		return TemplateVersion{}, err
	}
	v.At = time.Unix(created, 0).UTC()
	if ValidateTemplate(v.Body) != nil {
		slog.Warn("whatsapp template invalid, using default", "version", v.Version)
		return TemplateVersion{Body: DefaultTemplate}, nil
	}
	return v, nil
}

func (f *Fleet) TemplateHistory(ctx context.Context, limit int) ([]TemplateVersion, error) {
	rows, err := f.DB.QueryContext(ctx, `SELECT version,body,created_by,created_at FROM whatsapp_templates ORDER BY version DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TemplateVersion
	for rows.Next() {
		var v TemplateVersion
		var created int64
		if err := rows.Scan(&v.Version, &v.Body, &v.By, &created); err != nil {
			return nil, err
		}
		v.At = time.Unix(created, 0).UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// SaveTemplate normalises, validates and inserts a new appended version.
func (f *Fleet) SaveTemplate(ctx context.Context, body, op string) (int, error) {
	body = NormalizeTemplate(body)
	if err := ValidateTemplate(body); err != nil {
		return 0, err
	}
	var version int
	err := f.DB.QueryRowContext(ctx, `INSERT INTO whatsapp_templates(body,created_by) VALUES(?,?) RETURNING version`, body, op).Scan(&version)
	if err != nil {
		return 0, err
	}
	return version, nil
}

func (f *Fleet) Preview(body string) string {
	return strings.ReplaceAll(body, "{link}", f.galleryURL(SampleToken))
}

func (f *Fleet) message(ctx context.Context, token string) (string, error) {
	v, err := f.Template(ctx)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(v.Body, "{link}", f.galleryURL(token)), nil
}

type DeliveryStats struct {
	Queued    int
	Sent24h   int
	Failed24h int
	LastSent  int64
}

func (f *Fleet) DeliveryStats(ctx context.Context) (DeliveryStats, error) {
	var s DeliveryStats
	err := f.DB.QueryRowContext(ctx, `SELECT
 coalesce(sum(state='queued'),0),
 coalesce(sum(state='sent' AND sent_at>unixepoch()-86400),0),
 coalesce(sum(state='failed' AND created_at>unixepoch()-86400),0),
 coalesce(max(sent_at),0) FROM booth_deliveries`).
		Scan(&s.Queued, &s.Sent24h, &s.Failed24h, &s.LastSent)
	return s, err
}

func (f *Fleet) TestSend(ctx context.Context, raw string) error {
	to, err := deliveryPhone(raw)
	if err != nil {
		return err
	}
	body, err := f.message(ctx, SampleToken)
	if err != nil {
		return err
	}
	return f.Sender.SendText(ctx, to, body)
}
