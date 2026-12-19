package adminauth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
)

var ErrGrantNotEligible = errors.New("not eligible for outlet grants")

type Grant struct{ PersonID, OutletID, App, Role string }

func validGrant(app, role string) bool { return app == "console" && role == "manager" }

type grantReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readGrants(ctx context.Context, db grantReader, person string) ([]Grant, error) {
	rows, err := db.QueryContext(ctx, "SELECT person_id,outlet_id,app,role FROM outlet_grants WHERE ?1='' OR person_id=?1 ORDER BY outlet_id,app", person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []Grant
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.PersonID, &g.OutletID, &g.App, &g.Role); err != nil {
			return nil, err
		}
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

// Grants includes dormant and future-app grants. Empty person selects the directory.
func (r *Registry) Grants(ctx context.Context, person string) ([]Grant, error) {
	return readGrants(ctx, r.db, person)
}
func (r *Registry) ConsoleOutlets(ctx context.Context, person string) ([]string, error) {
	gs, err := r.Grants(ctx, person)
	var ids []string
	for _, g := range gs {
		if g.PersonID == person && validGrant(g.App, g.Role) {
			ids = append(ids, g.OutletID)
		}
	}
	return ids, err
}

// SetConsoleGrants rechecks the global manager's credential ID inside the write transaction.
func (r *Registry) SetConsoleGrants(ctx context.Context, actor, person string, ids []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var by string
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(c.attendance_user_id,'admin:'||c.label)"+fromCredentials+"WHERE c.id=? AND c.disabled_at IS NULL AND ((c.source='console' AND c.can_manage) OR "+activeAdmin+")", actor).Scan(&by)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGrantNotEligible
	}
	if err != nil {
		return err
	}
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT status='ACTIVE' AND role='STAFF' AND NOT EXISTS(
 SELECT 1 FROM admin_credentials c WHERE c.source='console' AND c.disabled_at IS NULL
 AND (c.attendance_user_id=u.id OR c.email=u.email COLLATE NOCASE))
 FROM attendance_users u WHERE id=?`, person).Scan(&eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !eligible || person == "" {
		return ErrGrantNotEligible
	}
	old, err := readGrants(ctx, tx, person)
	if err != nil {
		return err
	}
	add := map[string]bool{}
	for _, id := range ids {
		add[id] = true
	}
	changes := map[string]string{}
	for _, g := range old {
		if g.App != "console" {
			continue
		}
		if !validGrant(g.App, g.Role) {
			return ErrGrantNotEligible
		}
		if add[g.OutletID] {
			delete(add, g.OutletID)
			continue
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM outlet_grants WHERE person_id=? AND app='console' AND outlet_id=?", person, g.OutletID); err != nil {
			return err
		}
		changes[g.OutletID] = "console_grant.remove"
	}
	for id := range add {
		res, err := tx.ExecContext(ctx, "INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by) SELECT ?,id,'console','manager',? FROM outlets WHERE id=?", person, by, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		changes[id] = "console_grant.add"
	}
	for id, action := range changes {
		if _, err = tx.ExecContext(ctx, `INSERT INTO attendance_audit_logs(id,actor_user_id,action,entity_type,entity_id,metadata)
 VALUES(?,?,?,'user',?,json_object('outlet_id',?,'app','console','role','manager'))`, newID(), by, action, person, id); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for id, action := range changes {
		slog.Info("admin: console grant", "actor", by, "person", person, "outlet", id, "action", action)
	}
	return nil
}

// OutletManagers lists effective grants, including staff awaiting first sign-in.
func (r *Registry) OutletManagers(ctx context.Context, id string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(u.full_name,''),u.email)
 FROM outlet_grants g JOIN attendance_users u ON u.id=g.person_id
 WHERE g.outlet_id=? AND g.app='console' AND g.role='manager' AND u.role='STAFF' AND u.status='ACTIVE'
 AND NOT EXISTS(SELECT 1 FROM admin_credentials c WHERE (c.attendance_user_id=u.id OR c.email=u.email)
 AND (c.disabled_at IS NOT NULL OR c.source='console')) ORDER BY 1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
