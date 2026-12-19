package booths

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

type SessionStatus struct {
	Connected bool   `json:"connected"`
	LoggedIn  bool   `json:"loggedIn"`
	JID       string `json:"jid"`
}

func (s *WuzAPI) Configured() bool { return s != nil && s.endpoint != "" && s.token != "" }

func (s *WuzAPI) Status(ctx context.Context) (SessionStatus, error) {
	var out struct{ Data *SessionStatus }
	if err := s.request(ctx, "/session/status", nil, &out); err != nil {
		return SessionStatus{}, err
	}
	if out.Data == nil {
		return SessionStatus{}, errors.New("invalid response")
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
func (s *WuzAPI) Logout(ctx context.Context) error {
	return s.request(ctx, "/session/logout", struct{}{}, nil)
}
func (s *WuzAPI) SendText(ctx context.Context, to, body string) error {
	return s.request(ctx, "/chat/send/text", struct{ Phone, Body string }{to, body}, nil)
}

const DefaultTemplate = "Terima kasih sudah berfoto di bykami! Buka galeri kamu di {link}"

func ValidateTemplate(body string) error {
	body = strings.TrimSpace(body)
	switch {
	case body == "":
		return errors.New("Pesan tidak boleh kosong.")
	case !utf8.ValidString(body) || utf8.RuneCountInString(body) > 1000:
		return errors.New("Gunakan maksimal 1000 karakter.")
	case strings.ContainsAny(strings.ReplaceAll(body, "{link}", ""), "{}"):
		return errors.New("Hanya {link} yang boleh digunakan dalam kurung kurawal.")
	case !strings.Contains(body, "{link}"):
		return errors.New("Sertakan {link} dalam pesan.")
	}
	return nil
}

func (f *Fleet) Template(ctx context.Context) (string, error) {
	var body string
	err := f.DB.QueryRowContext(ctx, "SELECT template FROM whatsapp_settings WHERE id=1").Scan(&body)
	if errors.Is(err, sql.ErrNoRows) || err == nil && ValidateTemplate(body) != nil {
		return DefaultTemplate, nil
	}
	return strings.TrimSpace(body), err
}

func (f *Fleet) SaveTemplate(ctx context.Context, body, op string) error {
	if err := ValidateTemplate(body); err != nil {
		return err
	}
	_, err := f.DB.ExecContext(ctx, `INSERT INTO whatsapp_settings(id,template,updated_by) VALUES(1,?,?)
 ON CONFLICT(id) DO UPDATE SET template=excluded.template,updated_by=excluded.updated_by,updated_at=unixepoch()`, strings.TrimSpace(body), op)
	return err
}

func (f *Fleet) message(ctx context.Context, token string) (string, error) {
	body, err := f.Template(ctx)
	return strings.ReplaceAll(body, "{link}", f.galleryURL(token)), err
}

func (f *Fleet) TestSend(ctx context.Context, raw string) error {
	to, err := deliveryPhone(raw)
	if err != nil {
		return err
	}
	body, err := f.message(ctx, "contoh")
	if err != nil {
		return err
	}
	return f.Sender.SendText(ctx, to, body)
}
