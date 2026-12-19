package booths

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/releases"
	"github.com/google/uuid"
)

var ErrInvalid = errors.New("invalid booth payload")

func (f *Fleet) Queue(ctx context.Context, id, kind, op string, force, manager bool) error {
	if force && !manager {
		return ErrRole
	}
	switch kind {
	case "reboot", "clear_cache":
		if !manager {
			return ErrRole
		}
	case "reload_config", "resync_frames", "doctor", "collect_diagnostics", "restart_app":
	default:
		return ErrInvalid
	}
	args := "{}"
	if force {
		args = `{"force":true}`
	}
	res, err := f.DB.ExecContext(ctx, `INSERT INTO booth_commands(id,booth_id,kind,args,created_by,expires_at)
 SELECT ?,id,?,?,?,unixepoch()+3600 FROM booths WHERE id=? AND revoked_at IS NULL`, "cmd_"+uuid.NewString(), kind, args, op, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func commands(ctx context.Context, tx *sql.Tx, id string) ([]Document, error) {
	rows, err := tx.QueryContext(ctx, `UPDATE booth_commands SET delivered_at=unixepoch()
 WHERE booth_id=? AND delivered_at IS NULL AND acked_at IS NULL AND expires_at>unixepoch()
 RETURNING id,kind,args,expires_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Document{}
	for rows.Next() {
		var cmd, kind, args string
		var expiry int64
		if err = rows.Scan(&cmd, &kind, &args, &expiry); err != nil {
			return nil, err
		}
		out = append(out, Document{"id": cmd, "kind": kind, "args": json.RawMessage(args), "expires_at": time.Unix(expiry, 0).UTC()})
	}
	return out, rows.Err()
}

func vendor(ctx context.Context, tx *sql.Tx) ([]Document, error) {
	rows, err := tx.QueryContext(ctx, "SELECT name,version,sha256 FROM booth_vendor_packs ORDER BY name,uploaded_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Document{}
	for rows.Next() {
		var name, v, sum string
		if err = rows.Scan(&name, &v, &sum); err != nil {
			return nil, err
		}
		out = append(out, Document{"name": name, "version": v, "sha256": sum})
	}
	return out, rows.Err()
}

func (f *Fleet) Heartbeat(ctx context.Context, id string, raw json.RawMessage) (Document, error) {
	var h struct {
		App    struct{ State string }
		Update struct {
			State string
			Error json.RawMessage
		}
		Versions  struct{ App string }
		Acks      []struct{ ID, Status, Detail string }
		Inventory json.RawMessage
	}
	if json.Unmarshal(raw, &h) != nil || len(raw) == 0 || raw[0] != '{' {
		return nil, ErrInvalid
	}
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	doc, b, err := Resolve(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	rel, err := releases.Desired(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	packs, err := vendor(ctx, tx)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO booth_status_log(booth_id,app_state,update_state)
 SELECT booth_id,?,? FROM booth_status WHERE booth_id=? AND
 (heartbeat_at IS NULL OR coalesce(json_extract(heartbeat,'$.app.state'),'') IS NOT ? OR coalesce(json_extract(heartbeat,'$.update.state'),'') IS NOT ?)`, h.App.State, h.Update.State, id, h.App.State, h.Update.State)
	if err != nil {
		return nil, err
	}
	// Only a running, unpinned pilot counts. A missed check-in beyond the
	// offline threshold or a failed update starts a fresh observation period.
	updateOK := len(h.Update.Error) == 0 || string(h.Update.Error) == "null" || string(h.Update.Error) == `""`
	_, err = tx.ExecContext(ctx, `UPDATE booth_status SET heartbeat=?,heartbeat_at=unixepoch(),
 inventory=coalesce(nullif(nullif(?,''),'null'),inventory),
 pilot_since=CASE WHEN ? NOT IN ('','down') AND ? NOT IN ('failed','rollback') AND ? AND EXISTS(
 SELECT 1 FROM booths b JOIN booth_release_channels c ON c.channel=b.channel
 WHERE b.id=? AND b.channel='pilot' AND b.release_pin IS NULL AND c.version=?)
 THEN CASE WHEN heartbeat_at>unixepoch()-90 AND pilot_since>=(SELECT assigned_at FROM booth_release_channels WHERE channel='pilot')
 THEN pilot_since ELSE unixepoch() END END WHERE booth_id=?`, string(raw), string(h.Inventory), h.App.State, h.Update.State, updateOK, id, h.Versions.App, id)
	if err != nil {
		return nil, err
	}
	for _, ack := range h.Acks {
		if ack.ID == "" || ack.Status == "" {
			return nil, ErrInvalid
		}
		_, err = tx.ExecContext(ctx, `UPDATE booth_commands SET acked_at=unixepoch(),status=?,detail=? WHERE booth_id=? AND id=? AND delivered_at IS NOT NULL AND acked_at IS NULL`, ack.Status, ack.Detail, id, ack.ID)
		if err != nil {
			return nil, err
		}
	}
	cmds, err := commands(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return Document{"server_time": time.Now().UTC(), "heartbeat_interval_s": doc["heartbeat_interval_s"], "min_version": f.MinVersion, "booth": b, "config_version": doc["version"], "release": rel, "vendor": packs, "commands": cmds}, tx.Commit()
}

type Event struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Session string    `json:"session_id"`
	Data    Document  `json:"data"`
}

var eventKind = regexp.MustCompile(`^(session\.(started|paid|abandoned|closed)|payment\.(created|settled|expired)|print\.(done|failed)|media\.(loaded|adjusted)|device\.health|app\.started|config\.applied|update\.[a-z_]+|error)$`)
var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.:+-]{1,100}$`)

// Telemetry has no free-text, nested object or contact fields.
func (e Event) valid() bool {
	if !identifier.MatchString(e.ID) || !eventKind.MatchString(e.Kind) || e.At.IsZero() || e.Session != "" && !identifier.MatchString(e.Session) {
		return false
	}
	for k, v := range e.Data {
		switch k {
		case "layout", "reason", "role", "from", "to", "code", "version", "package_id", "driver", "state", "kind", "channel":
			s, ok := v.(string)
			if !ok || !identifier.MatchString(s) {
				return false
			}
		case "copies", "sheets", "sheets_remaining", "amount_idr", "applied_version", "duration_ms", "delta":
			if _, ok := v.(float64); !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (f *Fleet) Events(ctx context.Context, id string, list []Event) (Document, error) {
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	accepted, duplicates := []string{}, []string{}
	for _, e := range list {
		if !e.valid() {
			return nil, ErrInvalid
		}
		raw, err := json.Marshal(e.Data)
		if err != nil {
			return nil, err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO booth_events(id,booth_id,kind,at,session_id,data) VALUES(?,?,?,?,nullif(?,''),?) ON CONFLICT(id) DO NOTHING`, e.ID, id, e.Kind, e.At.UTC().Format(time.RFC3339Nano), e.Session, string(raw))
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			accepted = append(accepted, e.ID)
		} else {
			duplicates = append(duplicates, e.ID)
		}
	}
	return Document{"accepted": accepted, "duplicates": duplicates, "server_time": time.Now().UTC()}, tx.Commit()
}

func (f *Fleet) Purge(ctx context.Context) error {
	_, err := f.DB.ExecContext(ctx, `DELETE FROM booth_events WHERE received_at<unixepoch('now','-13 months','floor');
 DELETE FROM booth_status_log WHERE at<unixepoch('now','-13 months','floor');
 DELETE FROM booth_deliveries WHERE gallery_id IN (SELECT id FROM booth_galleries WHERE expires_at<=unixepoch());
 DELETE FROM booth_diagnostics WHERE received_at<=unixepoch()-2592000;`)
	return err
}

func (f *Fleet) Run(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if err := f.Purge(ctx); err != nil {
			log.Error("booth retention", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
