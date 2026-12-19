package attendance

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// The PWA bundle, built by apps/attendance into dist before `go build` (the
// same pattern as apps/kiosk and the booth agent). A committed .gitkeep keeps
// the directory present on a clean checkout.
//
//go:embed all:dist
var uiFS embed.FS

const (
	oauthCookieName       = "bykami_attendance_oauth"
	oauthCookieTTL        = 600 // seconds
	maxCheckInBody        = PhotoMaxUploadBytes + 64<<10
	maxJSONBody           = 64 << 10
	uiMissingText         = "attendance UI was not built into this binary.\nrun: pnpm --filter @bykami/attendance build && go build ./cmd/bykami\n"
	contentSecurityPolicy = "default-src 'self'; img-src 'self' blob: data: https://tiles.openfreemap.org; media-src 'self' blob:; " +
		"script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"connect-src 'self' https://tiles.openfreemap.org https://nominatim.openstreetmap.org; " +
		"worker-src 'self' blob:; manifest-src 'self'; font-src 'self'; base-uri 'none'; frame-ancestors 'none'"
)

func (s *Service) sessionCookieName() string {
	if s.secure {
		return "__Host-bykami-attendance"
	}
	return "bykami-attendance"
}

// Handler returns the HTTP handler for absensi.bykami.id: the JSON API under
// /api/v1 and the embedded PWA everywhere else.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/v1/health", s.health)

	mux.HandleFunc("GET /api/v1/auth/config", s.authConfig)
	mux.HandleFunc("GET /api/v1/auth/google/start", s.authStart)
	mux.HandleFunc("GET /api/v1/auth/google/callback", s.authCallback)
	mux.HandleFunc("POST /api/v1/auth/dev-login", s.devLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("GET /api/v1/auth/me", s.authed(s.me))

	mux.HandleFunc("GET /api/v1/staff/today", s.authed(s.staffToday))
	mux.HandleFunc("GET /api/v1/staff/history", s.authed(s.staffHistory))
	mux.HandleFunc("POST /api/v1/attendance/check-in", s.authed(func(w http.ResponseWriter, r *http.Request, u User) {
		s.handleSubmit(w, r, u, CheckIn)
	}))
	mux.HandleFunc("POST /api/v1/attendance/check-out", s.authed(func(w http.ResponseWriter, r *http.Request, u User) {
		s.handleSubmit(w, r, u, CheckOut)
	}))
	mux.HandleFunc("GET /api/v1/attendance/{id}/photo", s.authed(s.photo))

	mux.HandleFunc("GET /api/v1/admin/dashboard/today", s.adminOnly(s.adminDashboard))
	mux.HandleFunc("GET /api/v1/admin/attendance", s.adminOnly(s.adminLogs))
	mux.HandleFunc("GET /api/v1/admin/attendance/export", s.adminOnly(s.adminExport))
	mux.HandleFunc("GET /api/v1/admin/attendance/{id}", s.adminOnly(s.adminLogByID))
	mux.HandleFunc("GET /api/v1/admin/attendance/{id}/photo", s.adminOnly(s.photo))
	mux.HandleFunc("GET /api/v1/admin/outlets", s.adminOnly(s.adminOutlets))
	mux.HandleFunc("POST /api/v1/admin/outlets", s.adminOnly(s.createOutlet))
	mux.HandleFunc("PATCH /api/v1/admin/outlets/{id}", s.adminOnly(s.patchOutlet))
	mux.HandleFunc("POST /api/v1/admin/outlets/{id}/shifts", s.adminOnly(s.createShift))
	mux.HandleFunc("PATCH /api/v1/admin/shifts/{id}", s.adminOnly(s.patchShift))
	mux.HandleFunc("DELETE /api/v1/admin/shifts/{id}", s.adminOnly(s.deleteShift))
	mux.HandleFunc("GET /api/v1/admin/users", s.adminOnly(s.adminUsers))
	mux.HandleFunc("POST /api/v1/admin/users", s.adminOnly(s.createUser))
	mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.adminOnly(s.patchUser))
	mux.HandleFunc("POST /api/v1/admin/users/{id}/revoke", s.adminOnly(s.revokeUser))
	mux.HandleFunc("DELETE /api/v1/admin/users/{id}", s.adminOnly(s.deleteUser))
	mux.HandleFunc("POST /api/v1/admin/cleanup/run", s.adminOnly(s.adminCleanupRun))
	mux.HandleFunc("GET /api/v1/admin/cleanup/runs", s.adminOnly(s.adminCleanupRuns))
	mux.HandleFunc("GET /api/v1/admin/outbox", s.adminOnly(s.adminOutboxRuns))

	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		s.writeErr(w, apiErr(404, "NOT_FOUND", "No such API route."))
	})
	mux.Handle("GET /", s.uiHandler())

	return s.withHeaders(mux)
}

func (s *Service) withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Permissions-Policy", "geolocation=(self), camera=(self), microphone=()")
		next.ServeHTTP(w, r)
	})
}

// ---- response helpers ----

type errorBody struct {
	Error *APIError `json:"error"`
}

func (s *Service) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Service) writeErr(w http.ResponseWriter, err error) {
	if e, ok := asAPIError(err); ok {
		status := e.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(errorBody{Error: e})
		return
	}
	s.log.Error("attendance: internal error", "err", err)
	s.writeJSON(w, http.StatusInternalServerError, errorBody{Error: apiErr(500, "INTERNAL_ERROR", "Something went wrong.")})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return apiErr(400, "BAD_REQUEST", "The request body is not valid JSON.")
	}
	return nil
}

// requireMutation enforces the spec's CSRF posture: the session cookie is
// SameSite=Lax, and every mutating call must carry the custom header a
// cross-site form cannot set. An Origin header, when present, must match the
// PWA's own origin.
func (s *Service) requireMutation(r *http.Request) *APIError {
	if strings.TrimSpace(r.Header.Get("X-Requested-With")) == "" {
		return apiErr(403, "CSRF_HEADER_MISSING", "Missing X-Requested-With header.")
	}
	if origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/"); origin != "" {
		if !strings.EqualFold(origin, s.public) {
			return apiErr(403, "ORIGIN_NOT_ALLOWED", "This origin may not change attendance data.")
		}
	}
	return nil
}

// ---- auth wrappers ----

type authedFunc func(w http.ResponseWriter, r *http.Request, u User)

func (s *Service) currentUser(r *http.Request) (User, error) {
	ck, err := r.Cookie(s.sessionCookieName())
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		return User{}, errUnauthenticated
	}
	return s.UserBySession(r.Context(), ck.Value)
}

func (s *Service) authed(next authedFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.currentUser(r)
		if err != nil {
			s.writeErr(w, err)
			return
		}
		next(w, r, u)
	}
}

func (s *Service) adminOnly(next authedFunc) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u User) {
		if !u.IsAdmin() {
			s.writeErr(w, errForbidden)
			return
		}
		next(w, r, u)
	})
}

// ---- health ----

func (s *Service) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.PingContext(ctx); err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "unavailable"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- Google OAuth ----

func (s *Service) authStart(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		s.writeErr(w, apiErr(503, "AUTH_NOT_CONFIGURED", "Google sign-in is not configured on this server."))
		return
	}
	state, err := RandomURLToken(24)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	verifier, err := RandomURLToken(32)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	next := safeNext(r.URL.Query().Get("next"))
	cookieValue := state + "|" + verifier + "|" + base64.RawURLEncoding.EncodeToString([]byte(next))
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCookieName,
		Value:    cookieValue,
		Path:     "/api/v1/auth/google",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   oauthCookieTTL,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.oauth.AuthURL(state, verifier), http.StatusFound)
}

// safeNext accepts only a same-origin absolute path to return to after sign-in.
// It rejects absolute URLs, scheme-relative paths, backslashes and control
// characters, so `next` cannot be turned into an open redirect.
func safeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return ""
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n	") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return ""
	}
	return raw
}

func (s *Service) authCallback(w http.ResponseWriter, r *http.Request) {
	clearOAuthCookie := func() {
		http.SetCookie(w, &http.Cookie{
			Name: oauthCookieName, Value: "", Path: "/api/v1/auth/google",
			HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
		})
	}
	fail := func(status string) {
		clearOAuthCookie()
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/?status="+status, http.StatusFound)
	}
	if s.oauth == nil {
		fail("unconfigured")
		return
	}
	if r.URL.Query().Get("error") != "" {
		fail("denied")
		return
	}
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	ck, err := r.Cookie(oauthCookieName)
	if err != nil || state == "" || code == "" {
		fail("error")
		return
	}
	parts := strings.SplitN(ck.Value, "|", 3)
	if len(parts) != 3 || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(state)) != 1 {
		fail("error")
		return
	}
	ident, err := s.oauth.Exchange(r.Context(), code, parts[1])
	if err != nil {
		s.log.Warn("attendance: google sign-in failed", "err", err)
		fail("error")
		return
	}
	nextBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	returnTo := safeNext(string(nextBytes))
	user, err := s.SignInOrRegister(r.Context(), ident)
	if err != nil {
		s.log.Error("attendance: sign-in upsert failed", "err", err)
		fail("error")
		return
	}
	clearOAuthCookie()
	switch user.Status {
	case StatusPending:
		fail("pending")
		return
	case StatusDisabled:
		fail("disabled")
		return
	case StatusActive:
	default:
		fail("error")
		return
	}
	if err := s.issueSession(w, r, user); err != nil {
		s.log.Error("attendance: create session", "err", err)
		fail("error")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	destination := "/"
	if returnTo != "" {
		destination = returnTo
	}
	http.Redirect(w, r, destination, http.StatusFound)
}

// issueSession creates a session row for the user and sets the HttpOnly
// session cookie. Shared by the Google callback and the dev sign-in.
func (s *Service) issueSession(w http.ResponseWriter, r *http.Request, user User) error {
	token, expires, err := s.CreateSession(r.Context(), user)
	if err != nil {
		return err
	}
	maxAge := int(expires.Sub(s.now()).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   maxAge,
	})
	return nil
}

// authConfig is public: the login page asks which sign-in methods this server
// offers. dev_login is true only when BYKAMI_ATTENDANCE_DEV_LOGIN=1 was set on
// a local run; it is never enabled by the deployed defaults.
func (s *Service) authConfig(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]bool{
		"google_oauth": s.oauth != nil,
		"dev_login":    s.devLoginOn,
	})
}

type devLoginRequest struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
}

// devLogin is a local-validation-only sign-in for running the PWA without a
// Google OAuth client. It is absent (404) unless the server was started with
// BYKAMI_ATTENDANCE_DEV_LOGIN=1. It still goes through SignInOrRegister, so
// the PENDING / ACTIVE / DISABLED rules, the admin allowlist and the identity
// binding rules behave exactly as they do with Google sign-in.
func (s *Service) devLogin(w http.ResponseWriter, r *http.Request) {
	if !s.devLoginOn {
		s.writeErr(w, apiErr(404, "NOT_FOUND", "No such API route."))
		return
	}
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in devLoginRequest
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !emailPattern.MatchString(email) {
		s.writeErr(w, apiErr(400, "EMAIL_INVALID", "That is not a valid email address."))
		return
	}
	name := strings.TrimSpace(in.FullName)
	if name == "" {
		name = email[:strings.IndexByte(email, '@')]
	}
	user, err := s.SignInOrRegister(r.Context(), GoogleIdentity{
		Sub:           "dev:" + email,
		Email:         email,
		Name:          name,
		EmailVerified: true,
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	switch user.Status {
	case StatusPending:
		s.writeErr(w, apiErr(403, "ACCOUNT_PENDING", "Your account is waiting for admin approval."))
		return
	case StatusActive:
	default:
		s.writeErr(w, errAccountInactive)
		return
	}
	if err := s.issueSession(w, r, user); err != nil {
		s.log.Error("attendance: dev login session", "err", err)
		s.writeErr(w, apiErr(500, "INTERNAL_ERROR", "Could not start a session."))
		return
	}
	s.writeJSON(w, http.StatusOK, user)
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	if ck, err := r.Cookie(s.sessionCookieName()); err == nil && ck.Value != "" {
		if err := s.DeleteSession(r.Context(), ck.Value); err != nil {
			s.log.Error("attendance: logout session delete", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.sessionCookieName(), Value: "", Path: "/",
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) me(w http.ResponseWriter, r *http.Request, u User) {
	s.writeJSON(w, http.StatusOK, u)
}

// ---- staff ----

func (s *Service) staffToday(w http.ResponseWriter, r *http.Request, u User) {
	today, err := s.Today(r.Context(), u)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, today)
}

func (s *Service) staffHistory(w http.ResponseWriter, r *http.Request, u User) {
	limit, offset := pageParams(r)
	items, total, err := s.History(r.Context(), u.ID, limit, offset)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

func (s *Service) handleSubmit(w http.ResponseWriter, r *http.Request, u User, checkType string) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	if r.ContentLength > maxCheckInBody {
		s.writeErr(w, errPhotoTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCheckInBody)
	if err := r.ParseMultipartForm(PhotoMaxUploadBytes + 4096); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
			s.writeErr(w, errPhotoTooLarge)
			return
		}
		s.writeErr(w, apiErr(400, "BAD_REQUEST", "The multipart form could not be parsed."))
		return
	}
	p := CheckInParams{
		OutletID:         r.FormValue("outlet_id"),
		Latitude:         r.FormValue("latitude"),
		Longitude:        r.FormValue("longitude"),
		AccuracyMeters:   r.FormValue("accuracy_meters"),
		CameraFacing:     r.FormValue("camera_facing"),
		ClientCapturedAt: r.FormValue("client_captured_at"),
		ShiftIDs:         splitIDList(r.FormValue("shift_ids")),
		UserAgent:        r.UserAgent(),
		IP:               clientIP(r),
	}
	if file, _, err := r.FormFile("photo"); err == nil {
		data, readErr := io.ReadAll(io.LimitReader(file, PhotoMaxUploadBytes+1))
		_ = file.Close()
		if readErr != nil {
			s.writeErr(w, apiErr(400, "BAD_REQUEST", "The photo could not be read."))
			return
		}
		p.Photo = data
	}
	var (
		receipt Receipt
		err     error
	)
	if checkType == CheckOut {
		receipt, err = s.CheckOut(r.Context(), u.ID, p)
	} else {
		receipt, err = s.CheckIn(r.Context(), u.ID, p)
	}
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, receipt)
}

func (s *Service) photo(w http.ResponseWriter, r *http.Request, u User) {
	id := r.PathValue("id")
	data, mime, err := s.GetPhoto(r.Context(), u, id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `inline; filename="attendance-photo.jpg"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// ---- admin ----

func (s *Service) adminDashboard(w http.ResponseWriter, r *http.Request, _ User) {
	d, err := s.DashboardToday(r.Context())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, d)
}

func filterFromQuery(r *http.Request) logFilter {
	q := r.URL.Query()
	f := logFilter{
		DateFrom: strings.TrimSpace(q.Get("date_from")),
		DateTo:   strings.TrimSpace(q.Get("date_to")),
		OutletID: strings.TrimSpace(q.Get("outlet_id")),
		UserID:   strings.TrimSpace(q.Get("user_id")),
		Status:   strings.TrimSpace(q.Get("status")),
	}
	if raw := strings.TrimSpace(q.Get("has_flags")); raw != "" {
		switch raw {
		case "1", "true", "yes":
			v := true
			f.HasFlags = &v
		case "0", "false", "no":
			v := false
			f.HasFlags = &v
		}
	}
	return f
}

func (s *Service) adminLogs(w http.ResponseWriter, r *http.Request, _ User) {
	f := filterFromQuery(r)
	limit, offset := pageParams(r)
	items, total, err := s.Logs(r.Context(), f, limit, offset)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

// adminLogByID returns one attendance row; the notification link (`?open=<id>`)
// lands on this so the admin can open the photo modal directly.
func (s *Service) adminLogByID(w http.ResponseWriter, r *http.Request, _ User) {
	rec, err := s.logByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, rec.item())
}

func (s *Service) adminExport(w http.ResponseWriter, r *http.Request, _ User) {
	f := filterFromQuery(r)
	name := "attendance"
	if f.DateFrom != "" || f.DateTo != "" {
		name += "-" + strings.TrimPrefix(f.DateFrom, "") + "_" + f.DateTo
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := s.ExportCSV(r.Context(), f, w); err != nil {
		s.log.Error("attendance: csv export", "err", err)
	}
}

func (s *Service) adminOutlets(w http.ResponseWriter, r *http.Request, _ User) {
	outlets, err := s.ListOutlets(r.Context())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": outlets})
}

func (s *Service) createOutlet(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in OutletInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	o, err := s.CreateOutlet(r.Context(), u.ID, in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, o)
}

func (s *Service) patchOutlet(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in OutletInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	o, err := s.UpdateOutlet(r.Context(), u.ID, r.PathValue("id"), in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, o)
}

func (s *Service) createShift(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in ShiftInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	sh, err := s.CreateShift(r.Context(), u.ID, r.PathValue("id"), in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, sh)
}

func (s *Service) patchShift(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in ShiftInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	sh, err := s.UpdateShift(r.Context(), u.ID, r.PathValue("id"), in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, sh)
}

func (s *Service) deleteShift(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	if err := s.DeleteShift(r.Context(), u.ID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Service) adminUsers(w http.ResponseWriter, r *http.Request, _ User) {
	users, err := s.ListUsers(r.Context())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": users})
}

func (s *Service) createUser(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in UserInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.CreateUser(r.Context(), u.ID, in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, created)
}

func (s *Service) patchUser(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var in UserInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.UpdateUser(r.Context(), u.ID, r.PathValue("id"), in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, updated)
}

func (s *Service) revokeUser(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	updated, err := s.RevokeUserAccess(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, updated)
}

func (s *Service) deleteUser(w http.ResponseWriter, r *http.Request, u User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	if err := s.DeleteUser(r.Context(), u.ID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type cleanupRequest struct {
	DryRun bool `json:"dryRun"`
}

func (s *Service) adminCleanupRun(w http.ResponseWriter, r *http.Request, _ User) {
	if e := s.requireMutation(r); e != nil {
		s.writeErr(w, e)
		return
	}
	var req cleanupRequest
	// Body is optional: an empty POST means a real run.
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			s.writeErr(w, err)
			return
		}
	}
	res, err := s.Cleanup(r.Context(), "MANUAL", req.DryRun)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, res)
}

func (s *Service) adminCleanupRuns(w http.ResponseWriter, r *http.Request, _ User) {
	runs, err := s.CleanupRuns(r.Context(), 50)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": runs})
}

func (s *Service) adminOutboxRuns(w http.ResponseWriter, r *http.Request, _ User) {
	rows, err := s.OutboxRows(r.Context(), 50)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": rows})
}

// ---- helpers ----

func pageParams(r *http.Request) (limit, offset int) {
	limit = 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	return limit, offset
}

func clientIP(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
		if len(v) > 64 {
			v = v[:64]
		}
		return v
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// uiHandler serves the embedded PWA, falling back to index.html so client-side
// routes (/admin/outlets, ...) work on a hard refresh.
func (s *Service) uiHandler() http.Handler {
	sub, err := fs.Sub(uiFS, "dist")
	if err != nil {
		s.log.Error("attendance: embedded UI missing", "err", err)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, uiMissingText, http.StatusInternalServerError)
		})
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		s.log.Error("attendance: UI was not built; run pnpm --filter @bykami/attendance build before go build")
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, uiMissingText)
		})
	}
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/healthz") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if st, err := fs.Stat(sub, name); err != nil || st.IsDir() {
			// SPA fallback for client-side routes.
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r2)
			return
		}
		switch name {
		case "index.html", "sw.js", "sw-force-reload.js", "manifest.webmanifest", "favicon.ico", "icon.svg", "apple-touch-icon.png", "pwa-192.png", "pwa-512.png", "maskable-512.png":
			w.Header().Set("Cache-Control", "no-cache")
		default:
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		// Go's MIME table has no entry for .webmanifest, so the file server would
		// sniff it as text/plain. Installability checks expect the real type.
		if name == "manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		files.ServeHTTP(w, r)
	})
}
