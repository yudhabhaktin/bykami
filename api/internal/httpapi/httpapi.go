// Package httpapi is the HTTP transport for the modular monolith.
//
// It is transport and nothing else: parse, authenticate, delegate, encode. No
// business rule lives here, because a rule enforced in a handler is a rule the
// kiosk can reach around the moment it talks to the database directly. The
// identity and loyalty packages own their invariants; this package owns status
// codes.
//
// Everything is bearer-token authenticated, deliberately, and not cookies. The
// first consumer is the kiosk, which runs at http://localhost on the booth PC —
// a different origin from bykami.id, so it could not send a platform cookie
// even if one were set. And admin.bykami.id is the operator-admin surface, which
// platform-architecture.md keeps out of the .bykami.id cookie jar on purpose.
// Tokens sidestep both facts rather than working around either. Cookie SSO for
// the vertical sites is a separate decision on a separate surface.
package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/frames"
	"github.com/bhaktiyudha/bykami/api/internal/identity"
	"github.com/bhaktiyudha/bykami/api/internal/instagram"
	"github.com/bhaktiyudha/bykami/api/internal/loyalty"
	"github.com/bhaktiyudha/bykami/api/internal/membership"
	"github.com/bhaktiyudha/bykami/api/internal/phone"
)

// maxBody is generous for the largest request here — a phone number and a
// six-digit code — and small enough that an unauthenticated caller cannot make
// the process allocate anything worth noticing.
const maxBody = 4 << 10

// historyLimit is how many ledger entries a statement returns. Fixed rather
// than a query parameter: nothing has asked for paging, and an unbounded limit
// on a public endpoint is a way to make the server do arbitrary work.
const historyLimit = 50

// API holds the wiring. Concrete types rather than interfaces: there is one
// implementation of each and inventing a seam here would be scaffolding for a
// test that does not need it — the store runs in memory.
type API struct {
	identity *identity.Service
	loyalty  *loyalty.Ledger
	frames   *frames.Catalogue
	// membership is the studio's stamp card: the paper card as a view over the
	// ledger. Its Lookup is the one public read here that is about a person.
	membership *membership.Service
	// booths is what booths report they are offering — the catalogue's mirror
	// image, and hearsay rather than authority. See booth.go.
	booths  *frames.Booths
	booking *booking.Desk
	health  HealthFunc
	log     *slog.Logger

	// Extra origins the booking routes accept, beyond the four *.bykami.id sites
	// that originAllowed matches by suffix. This is how `astro dev` on
	// http://localhost:4321 reaches a local API; empty in production.
	bookingOrigins []string

	// The mirrored Instagram feed, and the handle it was mirrored from. The
	// handle is carried through so the sites can label the section without
	// holding the same string in two repositories — packages/content has it as
	// a fact about the vertical, and this is the copy that travels with the
	// posts themselves.
	instagram        *instagram.Cache
	instagramAccount string

	// boothToken is the SHA-256 of the shared secret a booth presents, or nil
	// when none is configured. The hash rather than the secret so that a heap
	// dump or a stray log of this struct does not carry the token itself.
	boothToken []byte
	fleet      *booths.Fleet

	// authEnabled gates every auth route. False is the safe default and the
	// production setting today: infrastructure.md holds the trial box to
	// synthetic sessions until data residency is settled, and the only OTP
	// sender that exists writes codes to the log. Enforcing that in code beats
	// remembering it — a deployment cannot accidentally start taking real
	// customer logins because nobody was passed the flag that turns them on.
	authEnabled bool
}

// HealthFunc reports whether the app can reach its own storage. A func rather
// than the database itself keeps this package free of a SQL import.
type HealthFunc func(ctx context.Context) error

// Config is everything the router is wired from.
//
// A struct rather than a parameter list. The list had grown to nine and the next
// three would have been a *booking.Desk, a []string and nothing to tell them
// apart at the call site — a positional argument is fine until two of them share
// a type, at which point transposing them compiles.
type Config struct {
	Identity *identity.Service
	Loyalty  *loyalty.Ledger
	Frames   *frames.Catalogue
	// Membership is the stamp card. Its lookup is a public read with no session
	// behind it, which is the whole point of the card being keyed on a phone
	// number — see internal/membership.
	Membership *membership.Service
	// Booths receives what each booth reports it is offering, which is the only
	// way this side learns about the designs built into the agent binary.
	Booths  *frames.Booths
	Booking *booking.Desk

	// Instagram is the mirrored feed, and InstagramAccount the handle it came
	// from — carried through so the sites can label the section without holding
	// the same string in two repositories.
	Instagram        *instagram.Cache
	InstagramAccount string

	Health HealthFunc
	Log    *slog.Logger

	// AuthEnabled false leaves /healthz working and every auth route answering
	// 503, which is the deployed configuration today.
	AuthEnabled bool
	Fleet       *booths.Fleet
	// BoothToken enables legacy frame sync.
	BoothToken string
	// BookingOrigins are extra CORS origins for the booking routes, for local
	// development. Empty in production.
	BookingOrigins []string
}

// New returns the router.
func New(cfg Config) http.Handler {
	a := &API{
		identity: cfg.Identity, loyalty: cfg.Loyalty, frames: cfg.Frames,
		membership: cfg.Membership,
		booths:     cfg.Booths, fleet: cfg.Fleet,
		booking:   cfg.Booking,
		instagram: cfg.Instagram, instagramAccount: cfg.InstagramAccount,
		health: cfg.Health, log: cfg.Log, authEnabled: cfg.AuthEnabled,
		bookingOrigins: cfg.BookingOrigins,
	}
	if cfg.BoothToken != "" {
		sum := sha256.Sum256([]byte(cfg.BoothToken))
		a.boothToken = sum[:]
	}

	mux := http.NewServeMux()

	// Readiness, not liveness: it touches the database, because a process that
	// is running but cannot reach its own storage is not ready to take traffic.
	mux.HandleFunc("GET /healthz", a.healthz)

	// Requesting a code and redeeming it are separate resources on purpose. The
	// second creates a session, so it is a POST to the session collection
	// rather than a verb, and logging out is the DELETE that mirrors it.
	mux.HandleFunc("POST /v1/auth/code", a.gated(a.requestCode))
	mux.HandleFunc("POST /v1/auth/session", a.gated(a.createSession))
	mux.HandleFunc("DELETE /v1/auth/session", a.authenticated(a.endSession))

	mux.HandleFunc("GET /v1/me", a.authenticated(a.me))
	mux.HandleFunc("GET /v1/me/loyalty", a.authenticated(a.statement))

	// Only these four paths admit the legacy shared bearer.
	mux.HandleFunc("GET /v1/booth/frames", a.booth(a.boothFrames, true, false))
	mux.HandleFunc("GET /v1/booth/frames/{id}", a.booth(a.boothArtwork, true, false))
	mux.HandleFunc("POST /v1/booth/templates", a.booth(a.boothReport, true, false))
	mux.HandleFunc("PUT /v1/booth/templates/art/{sha256}", a.booth(a.boothArtworkUpload, true, false))
	if a.fleet != nil {
		mux.HandleFunc("POST /v1/booth/deliveries", a.booth(a.delivery, false, false))
		mux.HandleFunc("POST /v1/booth/galleries", a.booth(a.gallery, false, false))
		mux.HandleFunc("POST /v1/booth/uploads", a.booth(a.upload, false, false))
		mux.HandleFunc("POST /v1/booth/uploads/{id}/complete", a.booth(a.completeUpload, false, false))
		mux.HandleFunc("GET /g/{token}", a.publicGallery)
		mux.HandleFunc("GET /g/{token}/files/{id}", a.publicGallery)
		mux.HandleFunc("POST /v1/booth/enroll", a.enroll)
		mux.HandleFunc("POST /v1/booth/heartbeat", a.booth(a.heartbeat, false, true))
		mux.HandleFunc("GET /v1/booth/config", a.booth(a.config, false, false))
		mux.HandleFunc("POST /v1/booth/events", a.booth(a.events, false, false))
		mux.HandleFunc("POST /v1/booth/diagnostics", a.booth(a.diagnostics, false, false))
		mux.HandleFunc("GET /v1/booth/releases/stable", a.stable)
		mux.HandleFunc("GET /v1/booth/vendor/{name}/{version}", a.booth(a.vendor, false, true))
	}

	// The social mirror. Public on purpose — see social.go: it is a copy of
	// content that is already public, fetched by the browser of anyone reading
	// a marketing page.
	mux.HandleFunc("GET /v1/social/instagram", a.instagramFeed)
	mux.HandleFunc("GET /v1/social/instagram/{id}", a.instagramMedia)

	// Booking. Read by a browser on studio.bykami.id, which is a different origin
	// from this one, so every route carries CORS and the two POSTs need a
	// preflight — see booking.go. Not gated by authEnabled: booking has never
	// required a login, and gating it on an OTP sender that does not exist yet
	// would mean the studio cannot take a booking at all.
	// The two public reads also accept the exact draft-preview origin (read-only)
	// so a Cloudflare Pages preview can be reviewed before the API release lands;
	// POSTs stay on the strict allowlist and cannot be made from a preview host.
	mux.HandleFunc("GET /v1/booking/services", a.corsRead(a.bookingServices))
	mux.HandleFunc("GET /v1/booking/availability", a.corsRead(a.bookingAvailability))
	mux.HandleFunc("POST /v1/booking", a.cors(a.createBooking))
	mux.HandleFunc("GET /v1/booking/{id}", a.cors(a.readBooking))
	mux.HandleFunc("POST /v1/booking/{id}/cancel", a.cors(a.cancelBooking))

	// ServeMux routes on method, so an OPTIONS to a POST pattern is a 405 — and a
	// 405 to a preflight is a booking form that fails with nothing in the network
	// tab to say why.
	mux.HandleFunc("OPTIONS /v1/booking", a.preflight)
	mux.HandleFunc("OPTIONS /v1/booking/{id}", a.preflight)
	mux.HandleFunc("OPTIONS /v1/booking/{id}/cancel", a.preflight)

	// The member's own card, by phone number. Public like the booking surface
	// and for a related reason — it needs no login — but it is the one public
	// read that is about a person, so it is rate-limited inside the service.
	// Not gated by authEnabled: there is no code to send and no session to
	// mint, and holding the card behind a provider that does not exist would
	// leave the paper card as the real system.
	mux.HandleFunc("POST /v1/membership/lookup", a.cors(a.membershipLookup))
	mux.HandleFunc("OPTIONS /v1/membership/lookup", a.preflight)

	return mux
}

func (a *API) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.health(ctx); err != nil {
		a.log.Error("health check failed", "err", err)
		a.fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	a.write(w, http.StatusOK, map[string]string{"status": "ok"})
}

type codeRequest struct {
	Phone string `json:"phone"`
}

// requestCode mints a one-time code and hands it to the sender. It answers 202
// rather than 200: delivery is someone else's network, and a success here means
// the code was accepted for sending, not that it arrived.
func (a *API) requestCode(w http.ResponseWriter, r *http.Request) {
	var req codeRequest
	if !a.decode(w, r, &req) {
		return
	}

	switch err := a.identity.RequestCode(r.Context(), req.Phone); {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, phone.ErrInvalid):
		a.fail(w, http.StatusBadRequest, "not a valid Indonesian mobile number")
	case errors.Is(err, identity.ErrTooManyRequests):
		a.fail(w, http.StatusTooManyRequests, "too many code requests for this number; try again later")
	default:
		a.internal(w, "request code", err)
	}
}

type sessionRequest struct {
	Phone string `json:"phone"`
	Code  string `json:"code"`
}

type sessionResponse struct {
	Token string   `json:"token"`
	User  userBody `json:"user"`
}

// createSession redeems a code. Every failure is one status and one message —
// a wrong code, an expired one, one already spent, and one for a number that
// never asked all answer identically, because telling them apart tells an
// attacker which numbers have accounts.
func (a *API) createSession(w http.ResponseWriter, r *http.Request) {
	var req sessionRequest
	if !a.decode(w, r, &req) {
		return
	}

	user, token, err := a.identity.VerifyCode(r.Context(), req.Phone, req.Code)
	switch {
	case err == nil:
		a.write(w, http.StatusOK, sessionResponse{Token: token, User: newUserBody(user)})
	case errors.Is(err, identity.ErrInvalidCode):
		a.fail(w, http.StatusUnauthorized, "invalid or expired code")
	default:
		a.internal(w, "verify code", err)
	}
}

func (a *API) endSession(w http.ResponseWriter, r *http.Request, _ identity.User, token string) {
	if err := a.identity.EndSession(r.Context(), token); err != nil {
		a.internal(w, "end session", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

type userBody struct {
	ID        string `json:"id"`
	Phone     string `json:"phone"`
	Name      string `json:"name,omitempty"`
	Email     string `json:"email,omitempty"`
	CreatedAt string `json:"created_at"`
}

func newUserBody(u identity.User) userBody {
	return userBody{
		ID:        u.ID,
		Phone:     u.Phone,
		Name:      u.Name,
		Email:     u.Email,
		CreatedAt: u.CreatedAt.Format(time.RFC3339),
	}
}

func (a *API) me(w http.ResponseWriter, _ *http.Request, u identity.User, _ string) {
	a.write(w, http.StatusOK, newUserBody(u))
}

type entryBody struct {
	ID          string `json:"id"`
	Vertical    string `json:"vertical"`
	Kind        string `json:"kind"`
	Points      int64  `json:"points"`
	ReferenceID string `json:"reference_id,omitempty"`
	CreatedAt   string `json:"created_at"`
}

type statementResponse struct {
	Balance int64       `json:"balance"`
	Entries []entryBody `json:"entries"`
}

// statement is the customer's own view of the ledger: the balance and how it
// got there. Balance is read separately rather than summed from the entries
// below, because those are truncated to the most recent page and summing them
// would quietly report the wrong number as soon as a user has more than a page
// of history.
//
// idempotency_key is deliberately not exposed. It is an internal correlation
// value — for a payment-driven earn it is the gateway's event id — and it is of
// no use to the customer whose entry it is.
func (a *API) statement(w http.ResponseWriter, r *http.Request, u identity.User, _ string) {
	balance, err := a.loyalty.Balance(r.Context(), u.ID)
	if err != nil {
		a.internal(w, "loyalty balance", err)
		return
	}

	entries, err := a.loyalty.History(r.Context(), u.ID, historyLimit)
	if err != nil {
		a.internal(w, "loyalty history", err)
		return
	}

	// Non-nil so the field encodes as [] rather than null. A client that has to
	// handle both is a client with a bug waiting in it.
	out := statementResponse{Balance: balance, Entries: make([]entryBody, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, entryBody{
			ID:          e.ID,
			Vertical:    e.Vertical,
			Kind:        string(e.Kind),
			Points:      e.Points,
			ReferenceID: e.ReferenceID,
			CreatedAt:   e.CreatedAt.Format(time.RFC3339),
		})
	}
	a.write(w, http.StatusOK, out)
}

// gated refuses the route when auth is switched off, which is the deployed
// state. 503 rather than 404: the endpoint exists and will work once delivery
// is configured, and a 404 would send an integrator looking for a typo.
func (a *API) gated(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authEnabled {
			a.fail(w, http.StatusServiceUnavailable,
				"authentication is not enabled on this deployment: no OTP delivery is configured")
			return
		}
		h(w, r)
	}
}

// authedHandler receives the resolved user and the raw token. Both, because
// logging out needs the token itself and passing it through the request context
// would be plumbing for one caller.
type authedHandler func(w http.ResponseWriter, r *http.Request, u identity.User, token string)

// authenticated is not gated by authEnabled. A session issued before the switch
// was turned off is still a valid session, and revoking every login by changing
// a delivery setting would be a surprising way for that flag to behave.
func (a *API) authenticated(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			// The scheme, so a caller sending the wrong one is told which is
			// expected rather than guessing.
			w.Header().Set("WWW-Authenticate", "Bearer")
			a.fail(w, http.StatusUnauthorized, "missing bearer token")
			return
		}

		u, err := a.identity.UserForSession(r.Context(), token)
		switch {
		case err == nil:
			h(w, r, u, token)
		case errors.Is(err, identity.ErrNoSession):
			w.Header().Set("WWW-Authenticate", "Bearer")
			a.fail(w, http.StatusUnauthorized, "invalid or expired session")
		default:
			a.internal(w, "resolve session", err)
		}
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	// EqualFold because the scheme is case-insensitive per RFC 7235, and a
	// client sending "bearer" is not making a mistake.
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

// decode reads a JSON body, reporting false when it has already answered.
//
// The content-type check is not ceremony. Without it a cross-origin HTML form
// can POST to these routes, because form submissions are not subject to the
// preflight that would otherwise stop them.
func (a *API) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	return a.decodeLimited(w, r, dst, maxBody)
}

// decodeLimited is decode with an explicit ceiling, for the one surface whose
// bodies are bigger than a phone number and a code.
func (a *API) decodeLimited(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		a.fail(w, http.StatusUnsupportedMediaType, "expected Content-Type: application/json")
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)

	// An unknown field is almost always a misspelled known one, and without
	// this the request succeeds with that field's zero value — a "phone_number"
	// typo becomes an empty phone and the error names the wrong problem.
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			a.fail(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		a.fail(w, http.StatusBadRequest, "malformed JSON body")
		return false
	}

	// A second JSON value after the first. Rejected so that two documents in
	// one body cannot mean different things to this parser and the next one.
	if dec.More() {
		a.fail(w, http.StatusBadRequest, "unexpected data after JSON body")
		return false
	}
	return true
}

type errorBody struct {
	Error string `json:"error"`
}

func (a *API) fail(w http.ResponseWriter, status int, msg string) {
	a.write(w, status, errorBody{Error: msg})
}

// internal logs the cause and tells the caller nothing about it. The message
// would otherwise carry SQL, file paths, or a phone number into a response.
func (a *API) internal(w http.ResponseWriter, op string, err error) {
	a.log.Error("request failed", "op", op, "err", err)
	a.fail(w, http.StatusInternalServerError, "internal error")
}

func (a *API) write(w http.ResponseWriter, status int, body any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	// Every response here is either personal data or an auth result, and
	// Cloudflare sits in front of this. no-store rather than no-cache: the
	// weaker one still permits a stored copy revalidated later.
	//
	// The default, not the rule. A handler serving something genuinely public
	// sets its own Cache-Control before calling this — the Instagram manifest and
	// the booking catalogue both do, and an unconditional Set here overwrote them,
	// so the caching those handlers ask for never reached Cloudflare.
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-store")
	}
	h.Set("X-Content-Type-Options", "nosniff")

	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		// The status line is already sent, so this cannot become a 500. Log it:
		// a client that saw a truncated body deserves a trace on this side.
		a.log.Error("write response", "err", err)
	}
}
