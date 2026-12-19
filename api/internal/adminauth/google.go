package adminauth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/mail"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

type AttendanceMatch struct {
	ID     string
	Active bool
}
type GoogleIdentity struct {
	Sub, Email    string
	EmailVerified bool
}

var (
	ErrRevoked  = errors.New("revoked")
	ErrDisabled = errors.New("console_disabled")
	ErrMismatch = errors.New("identity_mismatch")
)

func normalizeEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email {
		return "", ErrMismatch
	}
	return email, nil
}

func (r *Registry) InviteGoogle(ctx context.Context, label, email, by string) error {
	email, err := normalizeEmail(email)
	if err != nil || cleanLabel(label) == "" {
		return ErrMismatch
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO admin_credentials
 (id,label,email,lookup,hash,salt,created_at,created_by,password_enabled,must_change,can_manage)
 VALUES (?,?,?,randomblob(32),randomblob(32),randomblob(16),?,?,0,0,
 NOT EXISTS(SELECT 1 FROM admin_credentials WHERE source='console'))`, newID(), cleanLabel(label), email, r.now().Unix(), by)
	return err
}

// ResolveGoogle retries once if another first sign-in claimed a unique key.
func (r *Registry) ResolveGoogle(ctx context.Context, g GoogleIdentity, a AttendanceMatch) (Credential, error) {
	email, err := normalizeEmail(g.Email)
	if err != nil || !g.EmailVerified || g.Sub == "" {
		return Credential{}, ErrMismatch
	}
	g.Email = email
	c, err := r.resolveGoogle(ctx, g, a)
	if store.IsConstraint(err) {
		return r.resolveGoogle(ctx, g, a)
	}
	return c, err
}

func (r *Registry) resolveGoogle(ctx context.Context, g GoogleIdentity, a AttendanceMatch) (Credential, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Credential{}, err
	}
	defer tx.Rollback()
	if !a.Active && a.ID != "" {
		err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attendance_users au WHERE au.id=? AND au.google_sub=? AND "+activeGrant+")", a.ID, g.Sub).Scan(&a.Active)
		if err != nil {
			return Credential{}, err
		}
	}
	find := func(where string, args ...any) (Credential, error) {
		return readCredential(tx.QueryRowContext(ctx, "SELECT "+columns+fromCredentials+" WHERE "+where, args...))
	}
	// A bound subject outranks an email invitation. Labels never identify a Google account.
	c, err := find(`c.disabled_at IS NULL AND (c.google_sub=? OR
 (c.source='console' AND c.google_sub IS NULL AND c.email=?))
 ORDER BY c.google_sub IS NULL LIMIT 1`, g.Sub, g.Email)
	now := r.now().Unix()
	provisioned := false
	switch err {
	case nil:
		if c.Source == "absensi" && (!a.Active || a.ID != c.AttendanceUserID || (!c.ViaAbsensi && !c.ViaGrant)) {
			return Credential{}, ErrRevoked
		}
	case ErrNotFound:
		if !a.Active || a.ID == "" {
			return Credential{}, ErrNotFound
		}
		var blocked bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_credentials WHERE disabled_at IS NOT NULL AND
 (attendance_user_id=? OR google_sub=? OR email=?))`, a.ID, g.Sub, g.Email).Scan(&blocked)
		if err != nil {
			return Credential{}, err
		}
		if blocked {
			return Credential{}, ErrDisabled
		}
		c, err = find("c.attendance_user_id=?", a.ID)
		if err != nil && err != ErrNotFound {
			return Credential{}, err
		}
		if c.GoogleSub != "" && c.GoogleSub != g.Sub {
			return Credential{}, ErrMismatch
		}
		var collision bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_credentials WHERE disabled_at IS NULL AND email=? AND id<>?)`, g.Email, c.ID).Scan(&collision); err != nil {
			return Credential{}, err
		}
		if collision {
			return Credential{}, ErrMismatch
		}
		if c.ID == "" {
			c.ID = newID()
			_, err = tx.ExecContext(ctx, `INSERT INTO admin_credentials
 (id,label,lookup,hash,salt,created_at,created_by,can_manage,must_change,password_enabled,source,attendance_user_id)
 VALUES (?,CASE WHEN EXISTS(SELECT 1 FROM admin_credentials WHERE label=?) THEN ? ELSE ? END,
 randomblob(32),randomblob(32),randomblob(16),?,'absensi:auto',0,0,0,'absensi',?)`,
				c.ID, g.Email, g.Email+"#"+a.ID[:min(6, len(a.ID))], g.Email, now, a.ID)
			if err != nil {
				return Credential{}, err
			}
			provisioned = true
		}
	default:
		return Credential{}, err
	}
	if err = bindGoogle(ctx, tx, c.ID, g.Sub, g.Email, a, now); err != nil {
		return Credential{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE admin_credentials SET last_used_at=? WHERE id=?", now, c.ID); err != nil {
		return Credential{}, err
	}
	c, err = find("c.id=?", c.ID)
	if err != nil {
		return Credential{}, err
	}
	if c.Source == "absensi" && !c.ViaAbsensi && !c.ViaGrant {
		return Credential{}, ErrRevoked
	}
	if err = tx.Commit(); err != nil {
		return Credential{}, err
	}
	if c.Scoped {
		c.Outlets, err = r.ConsoleOutlets(ctx, a.ID)
		if err != nil {
			return Credential{}, err
		}
	}
	if provisioned {
		slog.Info("admin: absensi credential provisioned", "operator", c.Label)
	}
	if c.Email != g.Email {
		slog.Warn("admin: google email collision", "operator", c.Label)
	}
	return c, nil
}

func bindGoogle(ctx context.Context, tx *sql.Tx, id, sub, email string, a AttendanceMatch, now int64) error {
	// A renamed subject keeps its previous email on collision. Never transfer
	// an attendance link from a different (even disabled) credential.
	res, err := tx.ExecContext(ctx, `UPDATE admin_credentials SET
 google_sub=?,google_linked_at=COALESCE(google_linked_at,?),
 email=CASE WHEN EXISTS(SELECT 1 FROM admin_credentials WHERE email=? AND id<>? AND disabled_at IS NULL) THEN email ELSE ? END,
 attendance_user_id=COALESCE(attendance_user_id,
 (SELECT id FROM attendance_users WHERE id=? AND google_sub=? AND status='ACTIVE' AND (role='ADMIN' OR EXISTS(SELECT 1 FROM outlet_grants WHERE person_id=attendance_users.id AND app='console' AND role='manager')) AND ?
 AND NOT EXISTS(SELECT 1 FROM admin_credentials WHERE attendance_user_id=?)))
 WHERE id=? AND disabled_at IS NULL AND (google_sub IS NULL OR google_sub=?)`,
		sub, now, email, id, email, a.ID, sub, a.Active, a.ID, id, sub)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrMismatch
	}
	return nil
}

func (r *Registry) LinkGoogle(ctx context.Context, id, sub, email string, a AttendanceMatch) error {
	email, err := normalizeEmail(email)
	if err != nil || sub == "" {
		return ErrMismatch
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var allowed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_credentials WHERE id=? AND source='console' AND password_enabled AND google_sub IS NULL)
 AND NOT EXISTS(SELECT 1 FROM admin_credentials WHERE id<>? AND email=? AND disabled_at IS NULL)`, id, id, email).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrMismatch
	}
	if err = bindGoogle(ctx, tx, id, sub, email, a, r.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Registry) UnlinkGoogle(ctx context.Context, id string) error {
	return r.changeEmail(ctx, "id=? AND password_enabled=1", id, "")
}

func (r *Registry) SetEmail(ctx context.Context, label, email, by string) error {
	if email != "" {
		var err error
		email, err = normalizeEmail(email)
		if err != nil {
			return err
		}
	}
	err := r.changeEmail(ctx, "label=?", cleanLabel(label), email)
	if err == nil {
		slog.Info("admin: operator email changed", "operator", label, "by", by)
	}
	return err
}

func (r *Registry) changeEmail(ctx context.Context, where, key, email string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id, old string
	err = tx.QueryRowContext(ctx, `SELECT id,COALESCE(email,'') FROM admin_credentials WHERE source='console'
 AND disabled_at IS NULL AND `+where, key).Scan(&id, &old)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || old == email {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE admin_credentials SET email=?,google_sub=NULL,google_linked_at=NULL,attendance_user_id=NULL WHERE id=?`, nullIfEmpty(email), id)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_sessions WHERE credential_id=? AND method='google'", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Registry) Enable(ctx context.Context, label, by string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE admin_credentials SET disabled_at=NULL,disabled_by=NULL
 WHERE label=? AND source='absensi' AND disabled_at IS NOT NULL`, cleanLabel(label))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	slog.Info("admin: operator re-enabled", "operator", label, "by", by)
	return nil
}
