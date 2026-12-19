// Package adminauth manages console credentials, Google bindings and sessions.
package adminauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"crypto/pbkdf2"
)

// Alphabet without lookalikes: no 0/O, 1/l/I.
const passwordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"

const (
	passwordLength   = 24
	saltLength       = 16
	pbkdf2Iterations = 600_000
	pbkdf2KeyLength  = 32
)

// ErrNotFound is every authentication failure: unknown password, wrong
// password, disabled credential, or locked-out address. One error so that
// the page never tells them apart.
var ErrNotFound = errors.New("adminauth: not found")

// ErrLastManager is returned when an action would remove the last manager.
var ErrLastManager = errors.New("adminauth: last manager")

// rateLimit is how many failures in how long lock an address.
const (
	maxFailures     = 11
	attemptWindow   = 15 * time.Minute
	lockoutDuration = 15 * time.Minute
)

// Credential is one operator, as the console sees them.
type Credential struct {
	Email                                         string
	GoogleSub                                     string
	Source                                        string
	AttendanceUserID                              string
	AttendanceName                                string
	Method                                        string
	PasswordEnabled, ViaAbsensi, ViaGrant, Scoped bool
	Outlets                                       []string
	GoogleLinkedAt                                *time.Time
	ID                                            string
	Label                                         string
	CanManage                                     bool
	CreatedAt                                     time.Time
	LastUsedAt                                    *time.Time
	Disabled                                      bool
	CreatedBy                                     string
	DisabledBy                                    string
	MustChange                                    bool
	ChangedAt                                     *time.Time
	ResetBy                                       string
	ResetAt                                       *time.Time
}

// Registry holds the operator credentials and their sessions.
type Registry struct {
	db         *sql.DB
	now        func() time.Time
	iterations int // override for tests; zero means pbkdf2Iterations
}

// New returns the registry. A nil clock is time.Now, which is what production
// wants and what a test that does not care about time wants.
func New(db *sql.DB, now func() time.Time) *Registry {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Registry{db: db, now: now}
}

func (r *Registry) kdfIterations() int {
	if r.iterations > 0 {
		return r.iterations
	}
	return pbkdf2Iterations
}

// SetIterations lowers the KDF cost for tests. Never call in production.
func (r *Registry) SetIterations(n int) {
	r.iterations = n
}

// Add creates a credential with a generated password and returns the password
// once. It is the caller's job to show it to whoever is standing there and
// then forget it.
func (r *Registry) Add(ctx context.Context, label string) (string, error) {
	return r.AddWithCreator(ctx, label, "")
}

// AddWithCreator is Add with the acting manager recorded as created_by.
// The first console credential created is automatically a manager, because the
// console has no way to promote anybody and a console born with no manager is
// a console nobody can administer. Two adds racing cannot both claim first:
// the can_manage value comes from a subquery that counts the table at the
// moment the INSERT runs.
func (r *Registry) AddWithCreator(ctx context.Context, label, createdBy string) (string, error) {
	label = cleanLabel(label)
	if label == "" {
		return "", errors.New("adminauth: label is required")
	}

	pw, err := generatePassword(passwordLength)
	if err != nil {
		return "", fmt.Errorf("adminauth: generate password: %w", err)
	}

	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("adminauth: entropy: %w", err)
	}

	lookup := sha256.Sum256([]byte(pw))
	hash, err := pbkdf2.Key(sha256.New, pw, salt, r.kdfIterations(), pbkdf2KeyLength)
	if err != nil {
		return "", fmt.Errorf("adminauth: pbkdf2: %w", err)
	}

	_, err = r.db.ExecContext(ctx,
		`INSERT INTO admin_credentials (id, label, lookup, hash, salt, created_at, created_by, can_manage)
		 VALUES (?, ?, ?, ?, ?, ?, ?, CASE WHEN (SELECT COUNT(*) FROM admin_credentials WHERE source='console') = 0 THEN 1 ELSE 0 END)`,
		newID(), label, lookup[:], hash, salt, r.now().Unix(), nullIfEmpty(createdBy),
	)
	if err != nil {
		return "", fmt.Errorf("adminauth: insert credential: %w", err)
	}
	return pw, nil
}

// Verify supports the legacy password-only lookup.
func (r *Registry) Verify(ctx context.Context, password string) (Credential, error) {
	lookup := sha256.Sum256([]byte(password))
	return r.verify(ctx, "c.lookup", lookup[:], password)
}

// MustChange reports whether a credential still has its generated password.
func (r *Registry) MustChange(ctx context.Context, label string) (bool, error) {
	label = cleanLabel(label)
	var mc int
	if err := r.db.QueryRowContext(ctx,
		`SELECT must_change FROM admin_credentials WHERE label = ?`, label,
	).Scan(&mc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("adminauth: must_change: %w", err)
	}
	return mc != 0, nil
}

// VerifyByLabel checks a username and password together. On an unknown username
// it still runs the KDF against a dummy hash before refusing, so the response
// time does not reveal whether the username exists. This looks like wasted work
// and is not: a timing oracle on username existence is a weaker but real leak.
func (r *Registry) VerifyByLabel(ctx context.Context, label, password string) (Credential, error) {
	label = cleanLabel(label)

	return r.verify(ctx, "c.label", label, password)
}

func (r *Registry) verify(ctx context.Context, column string, value any, password string) (Credential, error) {
	var hash, salt []byte
	c, err := readCredential(r.db.QueryRowContext(ctx, "SELECT "+columns+",c.hash,c.salt"+fromCredentials+" WHERE "+column+"=?", value), &hash, &salt)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Credential{}, err
	}
	if err != nil || c.Disabled || !c.PasswordEnabled {
		_, _ = pbkdf2.Key(sha256.New, password, make([]byte, saltLength), r.kdfIterations(), pbkdf2KeyLength)
		return Credential{}, ErrNotFound
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, r.kdfIterations(), pbkdf2KeyLength)
	if err != nil {
		return Credential{}, err
	}
	if subtle.ConstantTimeCompare(hash, derived) != 1 {
		return Credential{}, ErrNotFound
	}
	now := r.now()
	_, err = r.db.ExecContext(ctx, "UPDATE admin_credentials SET last_used_at=? WHERE id=?", now.Unix(), c.ID)
	c.LastUsedAt = &now
	return c, err
}

// Join attendance in the same SQLite snapshot as the credential. Never cache
// an Absensi grant or copy it into the console's permanent can_manage bit.
const grantIDs = `SELECT outlet_id FROM outlet_grants WHERE person_id=au.id AND app='console' AND role='manager' ORDER BY outlet_id`
const activeGrant = "(au.role='STAFF' AND au.status='ACTIVE' AND EXISTS(" + grantIDs + "))"
const grantPresent = "(au.status='ACTIVE' AND EXISTS(SELECT 1 FROM outlet_grants g WHERE g.person_id=au.id AND g.app='console' AND g.role='manager'))"
const activeAdmin = "(au.role='ADMIN' AND au.status='ACTIVE')"
const fromCredentials = ` FROM admin_credentials c LEFT JOIN attendance_users au ON au.id=c.attendance_user_id `
const columns = `c.id,c.label,c.can_manage,c.created_at,c.last_used_at,c.disabled_at,
 c.created_by,c.disabled_by,c.must_change,c.changed_at,c.reset_by,c.reset_at,
 COALESCE(c.email,''),COALESCE(c.google_sub,''),c.google_linked_at,c.password_enabled,
 c.source,COALESCE(c.attendance_user_id,''),COALESCE(` + activeAdmin + `,0),COALESCE(` + grantPresent + `,0)`

func readCredential(row interface{ Scan(...any) error }, extra ...any) (Credential, error) {
	var c Credential
	var created int64
	var used, disabled, changed, reset, linked sql.NullInt64
	var creator, disabler, resetter sql.NullString
	fields := []any{&c.ID, &c.Label, &c.CanManage, &created, &used, &disabled, &creator, &disabler, &c.MustChange, &changed, &resetter, &reset, &c.Email, &c.GoogleSub, &linked, &c.PasswordEnabled, &c.Source, &c.AttendanceUserID, &c.ViaAbsensi, &c.ViaGrant}
	err := row.Scan(append(fields, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, ErrNotFound
	}
	if err != nil {
		return Credential{}, err
	}
	c.Scoped = c.Source == "absensi" && !c.ViaAbsensi && c.ViaGrant
	c.CreatedAt = time.Unix(created, 0).UTC()
	c.Disabled = disabled.Valid
	c.CreatedBy, c.DisabledBy, c.ResetBy = creator.String, disabler.String, resetter.String
	c.LastUsedAt, c.ChangedAt, c.ResetAt, c.GoogleLinkedAt = timestamp(used), timestamp(changed), timestamp(reset), timestamp(linked)
	return c, nil
}

func timestamp(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.Unix(n.Int64, 0).UTC()
	return &t
}

// CredentialByLabel returns one credential by its label, or ErrNotFound.
func (r *Registry) CredentialByLabel(ctx context.Context, label string) (Credential, error) {
	return readCredential(r.db.QueryRowContext(ctx, "SELECT "+columns+fromCredentials+" WHERE c.label=?", cleanLabel(label)))
}

// List returns permanent and derived manager grants separately.
func (r *Registry) List(ctx context.Context) ([]Credential, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+columns+",COALESCE(au.full_name,'')"+fromCredentials+" ORDER BY c.label")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		var name string
		c, err := readCredential(rows, &name)
		c.AttendanceName = name
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Remove disables a credential. The row is not deleted so that it can still be
// audited. Sessions belonging to it stop working on the next request because
// SessionForToken joins against admin_credentials and checks disabled_at.
func (r *Registry) Remove(ctx context.Context, label string) error {
	return r.RemoveWithActor(ctx, label, "")
}

// RemoveWithActor disables a credential and records who did it.
// Refuses to disable the last non-disabled manager, because somebody has to
// be able to get back in.
func (r *Registry) RemoveWithActor(ctx context.Context, label, actor string) error {
	return r.reduceAccess(ctx, label, actor, true)
}

// Serialize the guard with the write so concurrent managers cannot remove
// each other's last native grant. Re-enabling must never revive old cookies.
func (r *Registry) reduceAccess(ctx context.Context, label, actor string, disable bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := readCredential(tx.QueryRowContext(ctx, "SELECT "+columns+fromCredentials+" WHERE c.label=? AND c.disabled_at IS NULL", cleanLabel(label)))
	if err != nil {
		return err
	}
	if !disable && c.Source != "console" {
		return ErrNotFound
	}
	if c.CanManage {
		var spare bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_credentials WHERE source='console' AND disabled_at IS NULL AND can_manage=1 AND id<>?)`, c.ID).Scan(&spare); err != nil {
			return err
		}
		if !spare {
			return ErrLastManager
		}
	}
	if disable {
		if _, err = tx.ExecContext(ctx, `UPDATE admin_credentials SET disabled_at=?,disabled_by=? WHERE id=?`, r.now().Unix(), nullIfEmpty(actor), c.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM admin_sessions WHERE credential_id=?", c.ID)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE admin_credentials SET can_manage=0 WHERE id=?", c.ID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SetManage grants can_manage to a credential.
func (r *Registry) SetManage(ctx context.Context, label string) error {
	label = cleanLabel(label)
	res, err := r.db.ExecContext(ctx,
		`UPDATE admin_credentials SET can_manage = 1 WHERE source='console' AND label = ? AND disabled_at IS NULL`,
		label)
	if err != nil {
		return fmt.Errorf("adminauth: set manage: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UnsetManage revokes can_manage from a credential.
func (r *Registry) UnsetManage(ctx context.Context, label string) error {
	return r.reduceAccess(ctx, label, "", false)
}

// ManagerCount returns how many non-disabled credentials have can_manage.
func (r *Registry) ManagerCount(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_credentials WHERE source='console' AND can_manage = 1 AND disabled_at IS NULL`,
	).Scan(&n); err != nil {
		return 0, fmt.Errorf("adminauth: manager count: %w", err)
	}
	return n, nil
}

// SetPassword replaces the credential's password with a chosen one, clears
// must_change, and records changed_at. The old password stops working
// immediately because lookup, salt and hash are all replaced.
func (r *Registry) SetPassword(ctx context.Context, label, password string) error {
	label = cleanLabel(label)
	if len(password) < 12 {
		return errors.New("adminauth: password too short")
	}

	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("adminauth: entropy: %w", err)
	}
	lookup := sha256.Sum256([]byte(password))
	hash, err := pbkdf2.Key(sha256.New, password, salt, r.kdfIterations(), pbkdf2KeyLength)
	if err != nil {
		return fmt.Errorf("adminauth: pbkdf2: %w", err)
	}

	res, err := r.db.ExecContext(ctx,
		`UPDATE admin_credentials SET lookup = ?, hash = ?, salt = ?, must_change = 0, changed_at = ?
		 WHERE source='console' AND password_enabled=1 AND label = ? AND disabled_at IS NULL`,
		lookup[:], hash, salt, r.now().Unix(), label,
	)
	if err != nil {
		return fmt.Errorf("adminauth: set password: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetPassword generates a new one-time password for a credential, sets
// must_change, and records who did it. Returns the new password once.
func (r *Registry) ResetPassword(ctx context.Context, label, actor string) (string, error) {
	label = cleanLabel(label)

	pw, err := generatePassword(passwordLength)
	if err != nil {
		return "", fmt.Errorf("adminauth: generate password: %w", err)
	}

	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("adminauth: entropy: %w", err)
	}
	lookup := sha256.Sum256([]byte(pw))
	hash, err := pbkdf2.Key(sha256.New, pw, salt, r.kdfIterations(), pbkdf2KeyLength)
	if err != nil {
		return "", fmt.Errorf("adminauth: pbkdf2: %w", err)
	}

	res, err := r.db.ExecContext(ctx,
		`UPDATE admin_credentials SET lookup = ?, hash = ?, salt = ?, must_change = 1, reset_by = ?, reset_at = ?, password_enabled=1
		 WHERE source='console' AND label = ? AND disabled_at IS NULL`,
		lookup[:], hash, salt, nullIfEmpty(actor), r.now().Unix(), label,
	)
	if err != nil {
		return "", fmt.Errorf("adminauth: reset password: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", ErrNotFound
	}
	return pw, nil
}

// Count returns how many credentials exist (including disabled ones).
func (r *Registry) Count(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_credentials`).Scan(&n); err != nil {
		return 0, fmt.Errorf("adminauth: count: %w", err)
	}
	return n, nil
}

// StartSession mints a session for a credential and returns the plaintext
// token. The database keeps only its hash.
func (r *Registry) StartSession(ctx context.Context, credentialID, method string) (string, error) {
	return r.startSession(ctx, credentialID, method, "")
}

// StartGoogleSession also checks the subject in the INSERT. If a manager
// changed the binding after resolution, the old identity cannot mint a session.
func (r *Registry) StartGoogleSession(ctx context.Context, c Credential) (string, error) {
	if c.GoogleSub == "" {
		return "", ErrMismatch
	}
	return r.startSession(ctx, c.ID, "google", c.GoogleSub)
}

func (r *Registry) startSession(ctx context.Context, credentialID, method, sub string) (string, error) {
	token := newToken()
	tokenHash := sha256.Sum256([]byte(token))
	now := r.now()
	if _, err := r.db.ExecContext(ctx, "DELETE FROM admin_sessions WHERE expires_at<=?", now.Unix()); err != nil {
		return "", err
	}
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO admin_sessions (token_hash, credential_id, expires_at, created_at, method)
		 SELECT ?,id,?,?,? FROM admin_credentials WHERE id=? AND disabled_at IS NULL
         AND ((?='password' AND password_enabled=1) OR
              (?='google' AND google_sub IS NOT NULL AND (?='' OR google_sub=?)))`,
		tokenHash[:], now.Add(30*24*time.Hour).Unix(), now.Unix(), method, credentialID, method, method, sub, sub,
	)
	if err != nil {
		return "", fmt.Errorf("adminauth: start session: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrNotFound
	}
	return token, nil
}

// SessionForToken resolves a session token to its credential. Disabled
// credentials are refused, which is what makes Remove take effect immediately.
func (r *Registry) SessionForToken(ctx context.Context, token string) (Credential, error) {
	tokenHash := sha256.Sum256([]byte(token))
	return r.SessionByHash(ctx, tokenHash)
}

// SessionByHash lets an OAuth callback recheck the initiating session without
// needing the Strict cookie or keeping plaintext session tokens in memory.
func (r *Registry) SessionByHash(ctx context.Context, digest [32]byte) (Credential, error) {
	var method, ids string
	c, err := readCredential(r.db.QueryRowContext(ctx, "SELECT "+columns+",s.method,(SELECT json_group_array(outlet_id) FROM ("+grantIDs+"))"+fromCredentials+
		` JOIN admin_sessions s ON s.credential_id=c.id
 WHERE s.token_hash=? AND s.expires_at>? AND c.disabled_at IS NULL
 AND (c.source='console' OR `+activeAdmin+` OR `+activeGrant+`)`, digest[:], r.now().Unix()), &method, &ids)
	if err == nil && c.Scoped {
		err = json.Unmarshal([]byte(ids), &c.Outlets)
		if err == nil && len(c.Outlets) == 0 {
			err = ErrNotFound
		}
	}
	c.Method = method
	c.CanManage = !c.Scoped && (c.CanManage || c.ViaAbsensi)
	return c, err
}

// EndSession deletes one session. Idempotent.
func (r *Registry) EndSession(ctx context.Context, token string) error {
	tokenHash := sha256.Sum256([]byte(token))
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM admin_sessions WHERE token_hash = ?`, tokenHash[:])
	if err != nil {
		return fmt.Errorf("adminauth: end session: %w", err)
	}
	return nil
}

// RecordAttempt records one login attempt from an address.
func (r *Registry) RecordAttempt(ctx context.Context, ip string) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO admin_login_attempts (id, ip, created_at) VALUES (?, ?, ?)`,
		newID(), ip, r.now().Unix())
	if err != nil {
		return fmt.Errorf("adminauth: record attempt: %w", err)
	}
	return nil
}

// IsLockedOut reports whether this address has exceeded the failure limit.
func (r *Registry) IsLockedOut(ctx context.Context, ip string) (bool, error) {
	since := r.now().Add(-attemptWindow).Unix()
	var recent int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_login_attempts WHERE ip = ? AND created_at > ?`,
		ip, since,
	).Scan(&recent); err != nil {
		return false, fmt.Errorf("adminauth: count attempts: %w", err)
	}
	if recent < maxFailures {
		return false, nil
	}

	// Locked: find the creation time of the Nth most recent attempt.
	// The address stays locked until that attempt is older than the lockout.
	var lockedSince int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT created_at FROM admin_login_attempts
		  WHERE ip = ? ORDER BY created_at DESC LIMIT 1 OFFSET ?`,
		ip, maxFailures-1,
	).Scan(&lockedSince); err != nil {
		return false, fmt.Errorf("adminauth: lock boundary: %w", err)
	}
	return r.now().Unix()-lockedSince < int64(lockoutDuration.Seconds()), nil
}

// SweepAttempts deletes login attempts older than the retention window.
func (r *Registry) SweepAttempts(ctx context.Context) error {
	cutoff := r.now().Add(-lockoutDuration).Unix()
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM admin_login_attempts WHERE created_at < ?`, cutoff)
	if err != nil {
		return fmt.Errorf("adminauth: sweep attempts: %w", err)
	}
	return nil
}

func generatePassword(n int) (string, error) {
	var buf [1]byte
	out := make([]byte, n)
	alphabetLen := byte(len(passwordAlphabet))
	for i := range out {
		for {
			if _, err := rand.Read(buf[:]); err != nil {
				return "", err
			}
			// Rejection sampling: find the largest multiple of alphabetLen
			// that fits in a byte, and reject anything above it.
			max := 256 - (256 % int(alphabetLen))
			if int(buf[0]) < max {
				out[i] = passwordAlphabet[int(buf[0])%int(alphabetLen)]
				break
			}
		}
	}
	return string(out), nil
}

func cleanLabel(s string) string {
	return strings.TrimSpace(s)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("adminauth: entropy unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

func newToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("adminauth: entropy unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
