package admin

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
)

type whatsappView struct {
	booths.SessionStatus
	Configured, Unavailable, Refresh bool
	QR                               template.URL
	Body                             string
}

func (c *Console) whatsappStatus(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	sender := c.fleet.Sender
	status, err := sender.Status(r.Context())
	if err != nil && sender.Configured() {
		w.WriteHeader(http.StatusBadGateway)
	}
	json.NewEncoder(w).Encode(struct {
		Configured bool `json:"configured"`
		booths.SessionStatus
	}{sender.Configured(), status})
}

var rasterQR = regexp.MustCompile(`^data:image/(png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+=*$`)

func (c *Console) whatsappPage(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	body, err := c.fleet.Template(ctx)
	if err != nil {
		c.fleetError(w, err)
		return
	}
	sender := c.fleet.Sender
	v := whatsappView{Configured: sender.Configured(), Body: body}
	if v.Configured {
		v.SessionStatus, err = sender.Status(ctx)
		v.Unavailable = err != nil
		if v.Connected && !v.LoggedIn {
			qr, err := sender.QR(ctx)
			if err == nil && rasterQR.MatchString(qr) {
				v.QR = template.URL(qr)
			}
			v.Refresh = !r.URL.Query().Has("edit")
			if v.Refresh {
				w.Header().Set("Refresh", "5; url=/whatsapp")
			}
		}
	}
	q := r.URL.Query()
	c.render(w, r, 200, "whatsapp.html", page{Title: "WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r), WhatsApp: v, Notice: q.Get("ok"), Error: q.Get("err")})
}

func (c *Console) whatsappWrite(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	var err error
	var msg string
	switch r.Pattern {
	case "POST /whatsapp/connect":
		err = c.fleet.Sender.Connect(ctx)
		msg = "Permintaan memulai sesi terkirim."
	case "POST /whatsapp/logout":
		if !c.confirmed(w, r, op, "Keluar dari WhatsApp") {
			return
		}
		err = c.fleet.Sender.Logout(ctx)
		msg = "Permintaan keluar terkirim."
	case "POST /whatsapp/template":
		body := r.PostFormValue("body")
		if err = booths.ValidateTemplate(body); err != nil {
			c.redirect(w, r, "/whatsapp?err="+url.QueryEscape(err.Error()))
			return
		}
		if !c.confirmed(w, r, op, "Simpan pesan WhatsApp") {
			return
		}
		err = c.fleet.SaveTemplate(ctx, body, op)
		msg = "Pesan disimpan."
	case "POST /whatsapp/test":
		err = c.fleet.TestSend(ctx, r.PostFormValue("phone"))
		msg = "Pesan uji dikirim ke layanan WhatsApp."
	}
	if err != nil {
		msg = "Permintaan gagal. Coba lagi."
		if errors.Is(err, booths.ErrInvalid) {
			msg = "Nomor telepon tidak valid."
		}
		c.redirect(w, r, "/whatsapp?err="+url.QueryEscape(msg))
		return
	}
	c.redirect(w, r, "/whatsapp?ok="+url.QueryEscape(msg))
}
