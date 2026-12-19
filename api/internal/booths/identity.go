// Package booths owns enrollment, configuration and fleet telemetry.
package booths

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

type Fleet struct {
	offlineUntil atomic.Int64
	Sender       *WuzAPI
	Store        ObjectStore
	GalleryBase  string
	DB           *sql.DB
	Releases     *releases.Poller
	MinVersion   string
}

type Outlet struct {
	ID        string  `json:"id"`
	Code      string  `json:"code"`
	Timezone  string  `json:"timezone"`
	Name      string  `json:"name"`
	Address   string  `json:"address"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Active    bool    `json:"active"`
}
type Booth struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Placement string `json:"placement"`
	Outlet    Outlet `json:"outlet"`
}

func lookup(ctx context.Context, tx *sql.Tx, id string) (Booth, error) {
	b := Booth{ID: id}
	o := &b.Outlet
	err := tx.QueryRowContext(ctx, `SELECT b.name,b.placement,o.id,lower(o.code),o.timezone,o.name,o.address,o.latitude,o.longitude,o.is_active
 FROM booths b JOIN outlets o ON b.outlet_id=o.id WHERE b.id=? AND b.revoked_at IS NULL`, id).Scan(&b.Name, &b.Placement, &o.ID, &o.Code, &o.Timezone, &o.Name, &o.Address, &o.Latitude, &o.Longitude, &o.Active)
	return b, err
}

func hash(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

func (f *Fleet) Code(ctx context.Context, id, op string) (string, error) {
	code := rand.Text()[:8]
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = lookup(ctx, tx, id); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE booth_enrollments SET expires_at=unixepoch() WHERE booth_id=? AND used_at IS NULL", id); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO booth_enrollments(code_hash,booth_id,expires_at,created_by) VALUES(?,?,unixepoch()+3600,?)`, hash(code), id, op)
	if err != nil {
		return "", err
	}
	return code, tx.Commit()
}

func (f *Fleet) Enroll(ctx context.Context, code string, machine json.RawMessage) (Booth, string, error) {
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return Booth{}, "", err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `UPDATE booth_enrollments SET used_at=unixepoch() WHERE code_hash=? AND used_at IS NULL AND expires_at>unixepoch() RETURNING booth_id`, hash(strings.ToUpper(strings.TrimSpace(code)))).Scan(&id)
	if err != nil {
		return Booth{}, "", err
	}
	b, err := lookup(ctx, tx, id)
	if err != nil {
		return Booth{}, "", err
	}
	token := rand.Text() + rand.Text()
	if _, err = tx.ExecContext(ctx, "UPDATE booths SET machine=? WHERE id=?", string(machine), id); err != nil {
		return Booth{}, "", err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE booth_tokens SET revoked_at=unixepoch() WHERE booth_id=? AND revoked_at IS NULL", id); err != nil {
		return Booth{}, "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO booth_tokens(hash,booth_id) VALUES(?,?)", hash(token), id); err != nil {
		return Booth{}, "", err
	}
	return b, token, tx.Commit()
}

func (f *Fleet) Revoke(ctx context.Context, id string) error {
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"UPDATE booths SET revoked_at=unixepoch() WHERE id=? AND revoked_at IS NULL",
		"UPDATE booth_tokens SET revoked_at=unixepoch() WHERE booth_id=? AND revoked_at IS NULL",
		"UPDATE booth_enrollments SET expires_at=unixepoch() WHERE booth_id=? AND used_at IS NULL",
	} {
		if _, err = tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (f *Fleet) Authenticate(ctx context.Context, token, component string) (Booth, error) {
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return Booth{}, err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `UPDATE booth_tokens SET last_used_at=unixepoch() WHERE hash=? AND revoked_at IS NULL RETURNING booth_id`, hash(token)).Scan(&id)
	if err != nil {
		return Booth{}, err
	}
	b, err := lookup(ctx, tx, id)
	if err != nil {
		return Booth{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO booth_status(booth_id,last_seen_supervisor,last_seen_app)
 VALUES(?,CASE WHEN ?='supervisor' THEN unixepoch() END,CASE WHEN ?='app' THEN unixepoch() END)
 ON CONFLICT(booth_id) DO UPDATE SET last_seen_app=coalesce(excluded.last_seen_app,last_seen_app),
 last_seen_supervisor=coalesce(excluded.last_seen_supervisor,last_seen_supervisor)`, id, component, component)
	if err != nil {
		return Booth{}, err
	}
	return b, tx.Commit()
}
