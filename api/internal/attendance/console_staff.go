package attendance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// ConsoleUsers includes legacy-only assignments for the console access check.
// Attendance coverage continues to use shifts alone.
func (s *Service) ConsoleUsers(ctx context.Context) ([]User, error) {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]*User{}
	for i := range users {
		byID[users[i].ID] = &users[i]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT user_id,outlet_id FROM attendance_outlet_assignments
 EXCEPT SELECT ss.user_id,sh.outlet_id FROM attendance_shift_staff ss JOIN attendance_shifts sh ON sh.id=ss.shift_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, outlet string
		if err := rows.Scan(&id, &outlet); err != nil {
			return nil, err
		}
		if u := byID[id]; u != nil {
			u.OutletIDs = append(u.OutletIDs, outlet)
		}
	}
	return users, rows.Err()
}

var ErrStaffScope = errors.New("staff outside editable scope")

// Recheck target privileges and assignments in the same transaction as the
// mutation. A concurrent promotion or new assignment must not be overwritten.
func checkStaffScope(ctx context.Context, tx *sql.Tx, u User, outlets []string, exclusive bool) error {
	ids, err := json.Marshal(outlets)
	if err != nil {
		return err
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, `WITH assigned AS (
 SELECT outlet_id FROM attendance_outlet_assignments WHERE user_id=?1
 UNION SELECT sh.outlet_id FROM attendance_shift_staff ss JOIN attendance_shifts sh ON sh.id=ss.shift_id WHERE ss.user_id=?1
), permitted AS (SELECT value FROM json_each(?2))
 SELECT EXISTS(SELECT 1 FROM attendance_users u WHERE u.id=?1 AND u.role='STAFF' AND u.status<>'PENDING' AND u.status=?3 AND u.email=?4
 AND NOT EXISTS(SELECT 1 FROM outlet_grants WHERE person_id=u.id)
 AND NOT EXISTS(SELECT 1 FROM admin_credentials c WHERE c.disabled_at IS NULL AND c.source='console' AND (c.attendance_user_id=u.id OR c.email=u.email COLLATE NOCASE))
 AND EXISTS(SELECT * FROM assigned INTERSECT SELECT * FROM permitted)
 AND (NOT ?5 OR NOT EXISTS(SELECT * FROM assigned EXCEPT SELECT * FROM permitted)))`, u.ID, string(ids), u.Status, u.Email, exclusive).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrStaffScope
	}
	return nil
}

// Only replace the selected outlets, preserving even legacy-only rows elsewhere.
func replaceScopedShifts(ctx context.Context, tx *sql.Tx, user string, outlets, shifts []string) error {
	ids, err := json.Marshal(outlets)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM attendance_shift_staff WHERE user_id=? AND shift_id IN
 (SELECT id FROM attendance_shifts WHERE outlet_id IN (SELECT value FROM json_each(?)))`, user, string(ids)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM attendance_outlet_assignments WHERE user_id=? AND outlet_id IN (SELECT value FROM json_each(?))`, user, string(ids)); err != nil {
		return err
	}
	for _, id := range shifts {
		res, err := tx.ExecContext(ctx, `INSERT INTO attendance_shift_staff(shift_id,user_id) SELECT id,? FROM attendance_shifts WHERE id=? AND outlet_id IN (SELECT value FROM json_each(?))`, user, id, string(ids))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrStaffScope
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO attendance_outlet_assignments(user_id,outlet_id)
 SELECT ss.user_id,sh.outlet_id FROM attendance_shift_staff ss JOIN attendance_shifts sh ON sh.id=ss.shift_id WHERE ss.user_id=? AND sh.outlet_id IN (SELECT value FROM json_each(?))`, user, string(ids))
	return err
}
