package admin

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/phone"
)

var rasterQR = regexp.MustCompile(`^data:image/(png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+=*$`)

const (
	stateUnconfigured = "s0"
	stateUnreachable  = "s1"
	stateRejected     = "s1b"
	stateUnlinked     = "s2"
	statePairing      = "s3"
	stateLinked       = "s4"
	stateDisconnected = "s5"

	waPairNoWindow    = "no-window"
	waPairPreparing   = "preparing"
	waPairQR          = "qr"
	waPairExpired     = "expired"
	waPairExhausted   = "exhausted"
	waPairUnreachable = "unreachable"
	waPairRejected    = "rejected"
)

var whatsappOK = map[string]string{
	"linked":   "WhatsApp tertaut.",
	"unlinked": "Tautan WhatsApp diputuskan.",
	"already":  "WhatsApp sudah tertaut.",
	"saved":    "Pesan disimpan.",
	"reset":    "Pesan dikembalikan ke pesan bawaan.",
	"test":     "Pesan uji diterima layanan WhatsApp. Periksa ponsel tujuan.",
}

var whatsappErr = map[string]string{
	"phone":       "Nomor harus nomor ponsel Indonesia (08… atau +628…).",
	"rate":        "Tunggu 30 detik sebelum mengirim pesan uji lagi.",
	"day":         "Batas 20 pesan uji per hari tercapai.",
	"unreachable": "Layanan WhatsApp tidak dapat dihubungi.",
	"rejected":    "Token WhatsApp ditolak layanan.",
	"connect":     "Gagal memulai sesi WhatsApp. Coba lagi.",
	"logout":      "Gagal memutuskan tautan WhatsApp. Coba lagi.",
	"send":        "Pesan uji gagal dikirim. Pastikan WhatsApp tertaut.",
}

type whatsappView struct {
	Pair        bool
	State       string
	Detail      string
	Configured  bool
	Connected   bool
	LoggedIn    bool
	Phone       string
	PhoneDigits string
	OwnWindow   bool
	OtherWindow bool
	QR          template.URL
	QRAttr      template.HTMLAttr
	Refresh     bool
	PairUntil   time.Time
	PairStarted time.Time
	Restarts    int
	Body        string
	Default     string
	Preview     string
	ShowPreview bool
	Template    booths.TemplateVersion
	History     []booths.TemplateVersion
	Stats       booths.DeliveryStats
	LastSent    time.Time
}

// waPairing is the single active pairing window. Only the session that
// confirmed its password sees the QR; a second manager takes over the slot.
type waPairing struct {
	mu             sync.Mutex
	owner          [32]byte
	until, started time.Time
	restarts       int
}

func (p *waPairing) start(owner [32]byte, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owner, p.until, p.started, p.restarts = owner, now.Add(5*time.Minute), now, 0
}

func (p *waPairing) active(owner [32]byte, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.owner == owner && now.Before(p.until)
}

func (p *waPairing) restart(owner [32]byte, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owner != owner || !now.Before(p.until) || p.restarts >= 3 {
		return false
	}
	p.restarts++
	p.started = now
	return true
}

func (p *waPairing) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owner, p.until, p.started, p.restarts = [32]byte{}, time.Time{}, time.Time{}, 0
}

func (p *waPairing) info(owner [32]byte, now time.Time) (own, active bool, until, started time.Time, restarts int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	active = now.Before(p.until)
	if active && p.owner == owner {
		return true, true, p.until, p.started, p.restarts
	}
	if active {
		return false, true, p.until, p.started, p.restarts
	}
	return false, false, time.Time{}, time.Time{}, 0
}

// waLimiter enforces 1 test send per 30 seconds and 20 per rolling 24 hours,
// globally across managers. In-memory on purpose: a restart resets the window.
type waLimiter struct {
	mu   sync.Mutex
	last time.Time
	day  []time.Time
}

func (l *waLimiter) allow(now time.Time, send func() error) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if code := l.blocked(now); code != "" {
		return code, nil
	}
	err := send()
	if !errors.Is(err, booths.ErrInvalid) {
		l.last = now
		l.day = append(l.day, now)
	}
	return "", err
}

func (l *waLimiter) blocked(now time.Time) string {
	if !l.last.IsZero() && now.Sub(l.last) < 30*time.Second {
		return "rate"
	}
	cutoff := now.Add(-24 * time.Hour)
	kept := l.day[:0]
	for _, t := range l.day {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	l.day = kept
	if len(l.day) >= 20 {
		return "day"
	}
	return ""
}

func (c *Console) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

var bulanSingkat = [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}

func tanggalWaktu(t time.Time) string {
	l := t.In(wib)
	return fmt.Sprintf("%d %s %d %02d:%02d", l.Day(), bulanSingkat[int(l.Month())-1], l.Year(), l.Hour(), l.Minute())
}

func (c *Console) classifyWhatsAppError(err error) (state, detail string) {
	var ue *booths.UpstreamError
	switch {
	case errors.Is(err, booths.ErrTimeout), errors.Is(err, booths.ErrTransport):
		if c.log != nil {
			c.log.Warn("whatsapp unreachable", "reason", err.Error())
		}
		return stateUnreachable, ""
	case errors.As(err, &ue) && (ue.Status == http.StatusUnauthorized || ue.Status == http.StatusForbidden):
		if c.log != nil {
			c.log.Error("whatsapp token rejected")
		}
		return stateRejected, ""
	case errors.Is(err, booths.ErrResponse):
		if c.log != nil {
			c.log.Error("whatsapp response not recognised")
		}
		return stateUnreachable, "respons tidak dikenali"
	case errors.As(err, &ue):
		if c.log != nil {
			c.log.Warn("whatsapp unreachable", "reason", err.Error())
		}
		return stateUnreachable, ""
	default:
		if c.log != nil {
			c.log.Error("whatsapp status failed", "err", err)
		}
		return stateUnreachable, ""
	}
}

func (c *Console) whatsappOverviewView(r *http.Request) (whatsappView, error) {
	ctx := r.Context()
	tv, err := c.fleet.Template(ctx)
	if err != nil {
		return whatsappView{}, err
	}
	history, err := c.fleet.TemplateHistory(ctx, 5)
	if err != nil {
		return whatsappView{}, err
	}
	stats, err := c.fleet.DeliveryStats(ctx)
	if err != nil {
		return whatsappView{}, err
	}
	v := whatsappView{
		Configured: c.fleet.Sender.Configured(),
		Body:       tv.Body,
		Default:    booths.DefaultTemplate,
		Template:   tv,
		History:    history,
		Stats:      stats,
	}
	if stats.LastSent > 0 {
		v.LastSent = time.Unix(stats.LastSent, 0)
	}
	if !v.Configured {
		v.State = stateUnconfigured
		return v, nil
	}
	st, err := c.fleet.Sender.Status(ctx)
	if err != nil {
		v.State, v.Detail = c.classifyWhatsAppError(err)
		return v, nil
	}
	v.Connected, v.LoggedIn, v.Phone = st.Connected, st.LoggedIn, st.Phone()
	v.PhoneDigits = strings.TrimPrefix(v.Phone, "+")
	switch {
	case st.Connected && st.LoggedIn:
		v.State = stateLinked
	case st.Connected && !st.LoggedIn:
		v.State = statePairing
		// The pairing window lives in memory; a WuzAPI session left waiting for
		// a QR after the window closed (lapsed, or the console restarted) must
		// still let a manager open a new one instead of stranding the page on
		// "another operator is pairing".
		own, active, _, _, _ := c.waPair.info(sessionDigest(r), c.clock())
		v.OwnWindow = own
		v.OtherWindow = active && !own
	case st.JID != "":
		v.State = stateDisconnected
	default:
		v.State = stateUnlinked
	}
	return v, nil
}

func (c *Console) whatsappPage(w http.ResponseWriter, r *http.Request, op string) {
	v, err := c.whatsappOverviewView(r)
	if err != nil {
		c.fleetError(w, err)
		return
	}
	q := r.URL.Query()
	c.render(w, r, http.StatusOK, "whatsapp.html", page{
		Title: "WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r),
		WhatsApp: v, Notice: whatsappOK[q.Get("ok")], Error: whatsappErr[q.Get("err")],
	})
}

func (c *Console) renderWhatsAppDraft(w http.ResponseWriter, r *http.Request, op, body, errMsg string, status int, preview bool) {
	v, err := c.whatsappOverviewView(r)
	if err != nil {
		c.fleetError(w, err)
		return
	}
	v.Body = body
	if preview {
		v.Preview = c.fleet.Preview(body)
		v.ShowPreview = true
	}
	c.render(w, r, status, "whatsapp.html", page{
		Title: "WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r),
		WhatsApp: v, Error: errMsg,
	})
}

func (c *Console) whatsappPair(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	now := c.clock()
	owner := sessionDigest(r)
	v := whatsappView{Pair: true, Configured: c.fleet.Sender.Configured()}
	own, activeAny, until, started, restarts := c.waPair.info(owner, now)
	if !v.Configured || !own || !activeAny {
		v.State = waPairNoWindow
		c.render(w, r, http.StatusOK, "whatsapp.html", page{Title: "Penautan WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r), WhatsApp: v})
		return
	}
	v.PairUntil, v.PairStarted, v.Restarts = until, started, restarts
	st, err := c.fleet.Sender.Status(ctx)
	if err != nil {
		state, detail := c.classifyWhatsAppError(err)
		v.Detail = detail
		switch state {
		case stateUnreachable:
			v.State, v.Refresh = waPairUnreachable, true
		case stateRejected:
			v.State = waPairRejected
		default:
			v.State, v.Refresh = waPairUnreachable, true
		}
		if v.Refresh {
			w.Header().Set("Refresh", "4; url=/whatsapp/pair")
		}
		c.render(w, r, http.StatusOK, "whatsapp.html", page{Title: "Penautan WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r), WhatsApp: v})
		return
	}
	v.Connected, v.LoggedIn, v.Phone = st.Connected, st.LoggedIn, st.Phone()
	v.PhoneDigits = strings.TrimPrefix(v.Phone, "+")
	if st.LoggedIn {
		c.waPair.clear()
		c.redirect(w, r, "/whatsapp?ok=linked")
		return
	}
	switch {
	case st.Connected:
		qr, qerr := c.fleet.Sender.QR(ctx)
		if qerr == nil && qr != "" && rasterQR.MatchString(qr) {
			v.QR = template.URL(qr)
			v.QRAttr = template.HTMLAttr(`src="` + qr + `"`)
			v.State = waPairQR
			v.Refresh = true
		} else {
			v.State = waPairPreparing
			v.Refresh = true
		}
	case now.Sub(started) <= 10*time.Second:
		v.State = waPairPreparing
		v.Refresh = true
	case restarts < 3:
		v.State = waPairExpired
	default:
		v.State = waPairExhausted
	}
	if v.Refresh {
		w.Header().Set("Refresh", "4; url=/whatsapp/pair")
	}
	c.render(w, r, http.StatusOK, "whatsapp.html", page{Title: "Penautan WhatsApp", CanManage: true, Operator: op, CSRF: csrfToken(r), WhatsApp: v})
}

func whatsAppConnectCode(err error) string {
	var ue *booths.UpstreamError
	switch {
	case errors.Is(err, booths.ErrTimeout), errors.Is(err, booths.ErrTransport):
		return "unreachable"
	case errors.As(err, &ue) && (ue.Status == http.StatusUnauthorized || ue.Status == http.StatusForbidden):
		return "rejected"
	default:
		return "connect"
	}
}

func (c *Console) logWhatsAppSession(op, action string, err error) {
	if c.log == nil {
		return
	}
	if err == nil {
		c.log.Info("whatsapp session", "action", action, "operator", op, "result", "ok")
		return
	}
	var ue *booths.UpstreamError
	if errors.As(err, &ue) && (ue.Status == http.StatusUnauthorized || ue.Status == http.StatusForbidden) {
		c.log.Error("whatsapp token rejected")
	}
	c.log.Warn("whatsapp session", "action", action, "operator", op, "result", err.Error())
}

func maskPhone(raw string) string {
	digits := ""
	if n, err := phone.Normalize(strings.TrimSpace(raw)); err == nil {
		digits = phone.WhatsApp(n)
	}
	if len(digits) < 5 {
		return "***"
	}
	return digits[:3] + "***" + digits[len(digits)-2:]
}

func (c *Console) whatsappWrite(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	switch r.Pattern {
	case "POST /whatsapp/connect":
		sender := c.fleet.Sender
		if !sender.Configured() {
			c.redirect(w, r, "/whatsapp?err=unreachable")
			return
		}
		owner, now := sessionDigest(r), c.clock()
		if st, err := sender.Status(ctx); err == nil && st.LoggedIn {
			c.redirect(w, r, "/whatsapp?ok=already")
			return
		}
		if c.waPair.restart(owner, now) {
			if err := sender.EnsureSession(ctx); err != nil {
				c.logWhatsAppSession(op, "restart", err)
				c.redirect(w, r, "/whatsapp?err="+whatsAppConnectCode(err))
				return
			}
			c.logWhatsAppSession(op, "restart", nil)
			c.redirect(w, r, "/whatsapp/pair")
			return
		}
		if !c.confirmed(w, r, op, "Tautkan WhatsApp") {
			return
		}
		if err := sender.EnsureSession(ctx); err != nil {
			c.logWhatsAppSession(op, "connect", err)
			c.redirect(w, r, "/whatsapp?err="+whatsAppConnectCode(err))
			return
		}
		c.waPair.start(owner, now)
		c.logWhatsAppSession(op, "connect", nil)
		c.redirect(w, r, "/whatsapp/pair")
		return

	case "POST /whatsapp/logout":
		if !c.confirmed(w, r, op, "Putuskan tautan WhatsApp") {
			return
		}
		err := c.fleet.Sender.Logout(ctx)
		if err != nil {
			var ue *booths.UpstreamError
			if errors.As(err, &ue) && ue.Status == http.StatusInternalServerError {
				if st, e := c.fleet.Sender.Status(ctx); e == nil && !st.LoggedIn {
					err = nil
				}
			}
		}
		if err != nil {
			code := "logout"
			var ue *booths.UpstreamError
			switch {
			case errors.Is(err, booths.ErrTimeout), errors.Is(err, booths.ErrTransport):
				code = "unreachable"
			case errors.As(err, &ue) && (ue.Status == http.StatusUnauthorized || ue.Status == http.StatusForbidden):
				code = "rejected"
			}
			c.logWhatsAppSession(op, "logout", err)
			c.redirect(w, r, "/whatsapp?err="+code)
			return
		}
		c.waPair.clear()
		c.logWhatsAppSession(op, "logout", nil)
		c.redirect(w, r, "/whatsapp?ok=unlinked")
		return

	case "POST /whatsapp/template":
		body := booths.NormalizeTemplate(r.PostFormValue("body"))
		r.PostForm.Set("body", body)
		if r.PostFormValue("preview") != "" {
			c.renderWhatsAppDraft(w, r, op, body, "", http.StatusOK, true)
			return
		}
		if err := booths.ValidateTemplate(body); err != nil {
			c.renderWhatsAppDraft(w, r, op, body, err.Error(), http.StatusUnprocessableEntity, false)
			return
		}
		if !c.confirmed(w, r, op, "Simpan pesan WhatsApp") {
			return
		}
		version, err := c.fleet.SaveTemplate(ctx, body, op)
		if err != nil {
			if c.log != nil {
				c.log.Error("whatsapp template save", "err", err)
			}
			c.fleetError(w, err)
			return
		}
		if c.log != nil {
			c.log.Info("whatsapp template saved", "operator", op, "version", version, "runes", utf8.RuneCountInString(body))
		}
		code := "saved"
		if body == booths.DefaultTemplate {
			code = "reset"
		}
		c.redirect(w, r, "/whatsapp?ok="+code)
		return

	case "POST /whatsapp/test":
		raw := r.PostFormValue("phone")
		code, err := c.waTests.allow(c.clock(), func() error { return c.fleet.TestSend(ctx, raw) })
		if code != "" {
			c.redirect(w, r, "/whatsapp?err="+code)
			return
		}
		if err != nil {
			flash := "send"
			var ue *booths.UpstreamError
			switch {
			case errors.Is(err, booths.ErrInvalid):
				flash = "phone"
			case errors.Is(err, booths.ErrTimeout), errors.Is(err, booths.ErrTransport):
				flash = "unreachable"
			case errors.As(err, &ue) && (ue.Status == http.StatusUnauthorized || ue.Status == http.StatusForbidden):
				flash = "rejected"
			}
			if c.log != nil {
				c.log.Info("whatsapp test send", "operator", op, "phone", maskPhone(raw), "result", err.Error())
			}
			c.redirect(w, r, "/whatsapp?err="+flash)
			return
		}
		if c.log != nil {
			c.log.Info("whatsapp test send", "operator", op, "phone", maskPhone(raw), "result", "ok")
		}
		c.redirect(w, r, "/whatsapp?ok=test")
		return
	}
	http.NotFound(w, r)
}
