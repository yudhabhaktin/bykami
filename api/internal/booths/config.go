package booths

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

type Document = map[string]any

var ErrConfig = errors.New("invalid config")
var ErrRole = errors.New("manager confirmation required")

func Editable(key string) bool {
	switch key {
	case "texts", "opening_hours", "closed_dates", "open_override":
		return true
	}
	return false
}

func Latest(ctx context.Context, q releases.Queryer, scope, id string) (Document, int, error) {
	var raw string
	var version int
	err := q.QueryRowContext(ctx, `SELECT body,version FROM booth_configs WHERE scope=? AND scope_id=? ORDER BY version DESC LIMIT 1`, scope, id).Scan(&raw, &version)
	doc := Document{}
	if errors.Is(err, sql.ErrNoRows) {
		return doc, 0, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &doc)
	}
	return doc, version, err
}

// Publish merges top-level edits into the previous snapshot of this scope.
// Null removes a local override. Each published snapshot remains immutable.
func (f *Fleet) Publish(ctx context.Context, scope, id, op string, patch Document, manager, confirmed bool) error {
	if len(patch) == 0 {
		return ErrConfig
	}
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT (?='global' AND ?='') OR (?='outlet' AND EXISTS(SELECT 1 FROM outlets WHERE id=?))
 OR (?='booth' AND EXISTS(SELECT 1 FROM booths WHERE id=?))`, scope, id, scope, id, scope, id).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return ErrConfig
	}
	doc, _, err := Latest(ctx, tx, scope, id)
	if err != nil {
		return err
	}
	for k, v := range patch {
		if !Editable(k) && !manager || k == "catalog" && !confirmed {
			return ErrRole
		}
		if v == nil && scope != "global" {
			delete(doc, k)
			continue
		}
		if !valid(k, v) {
			return ErrConfig
		}
		doc[k] = v
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO booth_configs(scope,scope_id,body,published_by) VALUES(?,?,?,?)`, scope, id, string(raw), op)
	if err != nil {
		return err
	}
	return tx.Commit()
}

var pin = regexp.MustCompile(`^pbkdf2-sha256\$([6-9][0-9]{5}|[1-9][0-9]{6})\$[A-Za-z0-9+/=]{16,}\$[A-Za-z0-9+/=]{32,}$`)

func integer(v any, min, max int) bool {
	n, ok := v.(float64)
	return ok && n == float64(int(n)) && int(n) >= min && int(n) <= max
}
func valid(k string, v any) bool {
	s, _ := v.(string)
	m, _ := v.(Document)
	switch k {
	case "texts", "desired_drivers":
		for key, x := range m {
			if _, ok := x.(string); !ok || key == "" {
				return false
			}
		}
		return m != nil
	case "opening_hours", "update_window":
		keys := []string{"open", "close"}
		if k == "update_window" {
			keys = []string{"start", "end"}
		}
		for _, key := range keys {
			value, _ := m[key].(string)
			if _, err := time.Parse("15:04", value); err != nil {
				return false
			}
		}
		return len(m) == 2
	case "closed_dates":
		list, ok := v.([]any)
		for _, d := range list {
			date, _ := d.(string)
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return false
			}
		}
		return ok
	case "open_override":
		return s == "open" || s == "closed" || s == "auto"
	case "catalog":
		list, _ := m["packages"].([]any)
		seen := map[string]bool{}
		for _, p := range list {
			pkg, _ := p.(Document)
			id, _ := pkg["id"].(string)
			if id == "" || seen[id] || !integer(pkg["price_idr"], 0, 100000000) {
				return false
			}
			seen[id] = true
		}
		return len(list) > 0
	case "features":
		_, d := m["digital_delivery"].(bool)
		_, c := m["clips"].(bool)
		return d && c && m["payment_mode"] == "cashier"
	case "consent_version":
		return s != ""
	case "heartbeat_interval_s":
		return integer(v, 10, 60)
	case "retention_days":
		return integer(v, 1, 365)
	case "staff_pin_hash", "technician_pin_hash":
		return v == "" || pin.MatchString(s)
	}
	return false
}

func merge(dst, src Document) {
	for k, v := range src {
		a, aok := dst[k].(Document)
		b, bok := v.(Document)
		if aok && bok {
			merge(a, b)
		} else {
			dst[k] = v
		}
	}
}

func Resolve(ctx context.Context, tx *sql.Tx, id string) (Document, Booth, error) {
	b, err := lookup(ctx, tx, id)
	if err != nil {
		return nil, b, err
	}
	result := Document{}
	version := 0
	for _, key := range [][2]string{{"global", ""}, {"outlet", b.Outlet.ID}, {"booth", id}} {
		layer, n, err := Latest(ctx, tx, key[0], key[1])
		if err != nil {
			return nil, b, err
		}
		merge(result, layer)
		version = max(version, n)
	}
	result["version"] = version
	result["outlet"] = b.Outlet
	result["placement"] = b.Placement
	if !b.Outlet.Active {
		result["open_override"] = "closed"
	}
	return result, b, nil
}
