package attendance

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// AdminForGoogle binds a pre-registered identity once. Unlike SignInOrRegister
// it never creates, promotes or reactivates an attendance user.
func (s *Service) AdminForGoogle(ctx context.Context, ident GoogleIdentity) (User, bool, error) {
	email := strings.ToLower(strings.TrimSpace(ident.Email))
	if !ident.EmailVerified || email == "" || ident.Sub == "" {
		return User{}, false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, false, err
	}
	defer tx.Rollback()
	u, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM attendance_users
 WHERE google_sub=? OR (google_sub IS NULL AND email=?)
 ORDER BY google_sub IS NULL LIMIT 1`, ident.Sub, email))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	if u.GoogleSub == "" {
		if _, err = tx.ExecContext(ctx, `UPDATE attendance_users SET google_sub=?,updated_at=? WHERE id=? AND google_sub IS NULL`, ident.Sub, s.now().Unix(), u.ID); err != nil {
			return User{}, false, err
		}
		u.GoogleSub = ident.Sub
		if err = auditTx(ctx, tx, u.ID, "user.google_bound_via_console", "user", u.ID, nil); err != nil {
			return User{}, false, err
		}
	}
	return u, u.Role == RoleAdmin && u.Status == StatusActive, tx.Commit()
}
