package admin

import (
	"crypto/sha256"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

type GoogleLogin struct {
	CallbackHost string
	OAuth        attendance.GoogleOAuth
	Attendance   *attendance.Service
}

func (c *Console) configured() bool { return c.OAuth != nil && c.Attendance != nil }

const authCookie = "bykami_admin_oauth"

type authState struct {
	verifier, purpose, action, label, invite string
	session                                  [32]byte
	expires                                  time.Time

	// Fleet confirmation started from a console form: the confirmation binding
	// and the pending form values the GET confirm page re-renders after the
	// Google round trip.
	binding, path, scope, scopeID, body string
}

func sessionDigest(r *http.Request) [32]byte {
	ck, err := r.Cookie(sessionCookie)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(ck.Value))
}

func (c *Console) googleLoginStart(w http.ResponseWriter, r *http.Request) {
	c.startAuth(w, r, authState{purpose: "login"})
}

func (c *Console) linkStart(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	c.startAuth(w, r, authState{purpose: "link", session: sessionDigest(r)})
}

func authStateCookie(value string, age int) *http.Cookie {
	return &http.Cookie{Name: authCookie, Value: value, Path: "/auth/google", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func (c *Console) authLocked(w http.ResponseWriter, r *http.Request) bool {
	locked, err := c.auth.IsLockedOut(r.Context(), callerIP(r))
	if locked || err != nil {
		c.authRefused(w, r, "locked_out")
		return true
	}
	return false
}

func (c *Console) authRefused(w http.ResponseWriter, r *http.Request, reason string) {
	if reason != "locked_out" {
		_ = c.auth.RecordAttempt(r.Context(), callerIP(r))
	}
	c.log.Info("admin: google sign-in refused", "reason", reason)
	c.render(w, r, 401, "login.html", page{Title: "Masuk", Enrolled: c.anyoneEnrolled(r), Error: "Akun Google ini tidak punya akses ke konsol."})
}

func (c *Console) startAuth(w http.ResponseWriter, r *http.Request, s authState) {
	if c.authLocked(w, r) {
		return
	}
	key := randomKey()
	s.verifier = randomKey()
	now := time.Now()
	s.expires = now.Add(10 * time.Minute)
	c.oauthMu.Lock()
	if c.states == nil {
		c.states = make(map[string]authState)
	}
	for k, v := range c.states {
		if !now.Before(v.expires) {
			delete(c.states, k)
		}
	}
	c.states[key] = s
	c.oauthMu.Unlock()
	http.SetCookie(w, authStateCookie(key, 600))
	c.redirect(w, r, c.OAuth.AuthURL(key, s.verifier))
}

// The Strict cookie is absent here. Link and reauth revalidate the initiating
// session by digest. A same-site click on the handoff restores normal guards.
func (c *Console) authCallback(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, authStateCookie("", -1))
	if c.authLocked(w, r) {
		return
	}
	q := r.URL.Query()
	ck, err := r.Cookie(authCookie)
	if err != nil || ck.Value == "" || ck.Value != q.Get("state") {
		c.authRefused(w, r, "state")
		return
	}
	c.oauthMu.Lock()
	s, ok := c.states[ck.Value]
	delete(c.states, ck.Value)
	c.oauthMu.Unlock()
	if !ok || !time.Now().Before(s.expires) || q.Get("code") == "" || q.Has("error") {
		c.authRefused(w, r, "state")
		return
	}
	ctx := r.Context()
	g, err := c.OAuth.Exchange(ctx, q.Get("code"), s.verifier)
	if err != nil || !g.EmailVerified || g.Sub == "" || g.Email == "" {
		c.authRefused(w, r, "exchange")
		return
	}
	next := "/customers"
	var cred adminauth.Credential
	if s.purpose != "login" {
		cred, err = c.auth.SessionByHash(ctx, s.session)
		if err != nil || (cred.Method == "password" && cred.MustChange) {
			c.authRefused(w, r, "revoked")
			return
		}
	}
	switch s.purpose {
	case "reauth":
		if !cred.CanManage || cred.GoogleSub != g.Sub {
			c.authRefused(w, r, "identity_mismatch")
			return
		}
		next = c.confirmURL(s.session, s.action, s.label, s.invite)
	case "fleet":
		if !cred.CanManage || cred.GoogleSub != g.Sub {
			c.authRefused(w, r, "identity_mismatch")
			return
		}
		tok := c.mintFleetGoogleToken(s.session, s.binding, s.label, s.path, s.scope, s.scopeID, s.body)
		next = "/fleet-confirm?" + url.Values{"reauth": {tok}}.Encode()
	default:
		u, active, err := c.Attendance.AdminForGoogle(ctx, g)
		if err != nil {
			c.authRefused(w, r, "attendance")
			return
		}
		match := adminauth.AttendanceMatch{ID: u.ID, Active: active}
		if s.purpose == "link" {
			if err = c.auth.LinkGoogle(ctx, cred.ID, g.Sub, g.Email, match); err != nil {
				c.authRefused(w, r, "link")
				return
			}
			c.log.Info("admin: google linked", "operator", cred.Label)
			next = "/akun"
		} else {
			cred, err = c.auth.ResolveGoogle(ctx, adminauth.GoogleIdentity{Sub: g.Sub, Email: g.Email, EmailVerified: true}, match)
			if err != nil {
				reason := "unknown"
				switch err {
				case adminauth.ErrDisabled, adminauth.ErrMismatch, adminauth.ErrRevoked:
					reason = err.Error()
				}
				c.authRefused(w, r, reason)
				return
			}
			if cred.Scoped {
				next = "/bookings"
			}
			token, err := c.auth.StartGoogleSession(ctx, cred)
			if err != nil {
				c.authRefused(w, r, "session")
				return
			}
			c.sessionCookie(w, token)
			c.log.Info("admin: signed in", "method", "google", "source", cred.Source, "operator", cred.Label)
		}
	}
	c.render(w, r, 200, "auth-handoff.html", page{Title: "Google", ContinueURL: next})
}

func (c *Console) account(w http.ResponseWriter, r *http.Request, op string) {
	cred, ok := c.current(r)
	if !ok {
		c.redirect(w, r, "/")
		return
	}
	p := page{Title: "Akun saya", Operator: op, Account: cred, CanManage: cred.CanManage, CSRF: csrfToken(r)}
	if cred.Scoped {
		outlets, err := c.Attendance.ListOutlets(r.Context())
		if err != nil {
			c.serverError(w, r, "account outlets", err, p)
			return
		}
		p.Outlets = c.scopeOf(cred).filter(outlets)
	}
	c.render(w, r, 200, "akun.html", p)
}

func (c *Console) unlink(w http.ResponseWriter, r *http.Request, op string) {
	cred, ok := c.current(r)
	if !ok || !validCSRF(r) || c.auth.UnlinkGoogle(r.Context(), cred.ID) != nil {
		http.Error(w, "forbidden", 403)
		return
	}
	c.log.Info("admin: google unlinked", "operator", op)
	c.redirect(w, r, "/akun")
}

func (c *Console) operatorGoogleAction(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) || !c.consumeReauthToken(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	label := r.FormValue("label")
	if r.URL.Path == "/operators/enable" {
		c.operatorResult(w, r, c.auth.Enable(r.Context(), label, op))
		return
	}
	c.operatorResult(w, r, c.auth.SetEmail(r.Context(), label, strings.TrimSpace(r.FormValue("email")), op))
}
func (c *Console) operatorResult(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		c.redirect(w, r, "/operators?err="+urlQueryEscape("Gagal menyimpan perubahan. Periksa nama dan email operator."))
		return
	}
	c.redirect(w, r, "/operators?ok=1")
}
