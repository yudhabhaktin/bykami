package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
)

type fleetView struct {
	Mode, Code, Scope, ScopeID, Body, Drivers          string
	Note, Preview                                      string
	Version                                            int
	Outlets                                            []attendance.Outlet
	Booths, Commands, Events, Releases, Packs, History []booths.Document
	Booth                                              booths.Document
}

// The fleet tables are read-only projections with column names matching
// the templates. Always close the cursor before the next SQLite query.
func fleetRows(ctx context.Context, db *sql.DB, q string, args ...any) ([]booths.Document, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []booths.Document
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := booths.Document{}
		for i, col := range cols {
			row[col] = values[i]
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

const fleetSummary = `SELECT b.id,b.name,b.placement,b.outlet_id,b.channel,b.release_pin AS pin,b.revoked_at AS revoked,
 lower(o.code) AS outlet,s.heartbeat_at>unixepoch()-90 AND b.revoked_at IS NULL AS online,
 datetime(s.heartbeat_at,'unixepoch') AS seen,datetime(s.last_seen_app,'unixepoch') AS app_seen,
 datetime(s.last_seen_supervisor,'unixepoch') AS supervisor_seen,
 json_extract(s.heartbeat,'$.app.state') AS app,json_extract(s.heartbeat,'$.versions.app') AS version,
 json_extract(s.heartbeat,'$.config.applied_version') AS applied,json_extract(s.heartbeat,'$.config.pending_version') AS pending,
 (SELECT max(version) FROM booth_configs WHERE scope='global' OR (scope='outlet' AND scope_id=o.id) OR (scope='booth' AND scope_id=b.id)) AS desired,
 json_extract(s.heartbeat,'$.update.state') AS updating,json_extract(s.heartbeat,'$.media.sheets_remaining') AS sheets,
 json_extract(s.heartbeat,'$.media.low') OR json_extract(s.heartbeat,'$.app.state')='down' OR json_extract(s.heartbeat,'$.update.error') IS NOT NULL OR
 EXISTS(SELECT 1 FROM json_each(s.heartbeat,'$.devices') d WHERE d.type='object' AND json_extract(d.value,'$.health')!='ok') AS attention,
 (SELECT group_concat(json_extract(d.value,'$.role')||' '||json_extract(d.value,'$.health'),', ') FROM json_each(s.heartbeat,'$.devices') d WHERE d.type='object') AS devices
 FROM booths b JOIN outlets o ON b.outlet_id=o.id LEFT JOIN booth_status s ON s.booth_id=b.id ORDER BY b.name`

const releaseList = `SELECT r.version,r.tag,r.notes,datetime(r.verified_at,'unixepoch') AS verified,r.min_secure_version AS minimum,
 (SELECT group_concat(channel) FROM booth_release_channels WHERE version=r.version) AS channels,
 (SELECT datetime(s.pilot_since,'unixepoch') FROM booth_status s JOIN booths b ON b.id=s.booth_id
 JOIN booth_release_channels c ON c.channel=b.channel WHERE c.version=r.version AND b.channel='pilot' AND b.revoked_at IS NULL) AS pilot
 FROM booth_releases r ORDER BY r.verified_at DESC`

func visibleConfig(doc booths.Document, manager bool) string {
	if !manager {
		for k := range doc {
			if !booths.Editable(k) {
				delete(doc, k)
			}
		}
	}
	body, _ := json.MarshalIndent(doc, "", "  ")
	return string(body)
}

func (c *Console) fleetPage(w http.ResponseWriter, r *http.Request, op string) {
	_, manager, _, _, _ := c.operator(r)
	p := page{Title: "Booth", Operator: op, CanManage: manager, CSRF: csrfToken(r)}
	v := &p.Fleet
	ctx := r.Context()
	db := c.fleet.DB
	var err error
	query := func(q string, args ...any) []booths.Document {
		if err != nil {
			return nil
		}
		var rows []booths.Document
		rows, err = fleetRows(ctx, db, q, args...)
		return rows
	}
	switch r.Pattern {
	case "GET /booth-releases":
		v.Mode = "releases"
		p.Title = "Rilis"
		v.Releases = query(releaseList)
	case "GET /booth-vendor":
		v.Mode = "vendor"
		p.Title = "Paket vendor"
		v.Packs = query("SELECT name,version,sha256,uploaded_by,datetime(uploaded_at,'unixepoch') AS uploaded FROM booth_vendor_packs ORDER BY uploaded_at DESC")
	case "GET /outlets":
		v.Mode = "outlets"
		p.Title = "Outlet"
		v.Outlets, err = c.outlets.ListOutlets(ctx)
	case "GET /booth-settings":
		v.Mode = "settings"
		p.Title = "Konfigurasi"
		v.Scope = r.URL.Query().Get("scope")
		if v.Scope == "" {
			v.Scope = "global"
		}
		v.ScopeID = r.URL.Query().Get("scope_id")
		var doc booths.Document
		doc, v.Version, err = booths.Latest(ctx, db, v.Scope, v.ScopeID)
		v.Body = visibleConfig(doc, manager)
		v.History = query("SELECT body,version,published_by,datetime(published_at,'unixepoch') AS published FROM booth_configs WHERE scope=? AND scope_id=? ORDER BY version DESC LIMIT 30", v.Scope, v.ScopeID)
		for _, row := range v.History {
			var snapshot booths.Document
			if err = json.Unmarshal([]byte(row["body"].(string)), &snapshot); err != nil {
				break
			}
			row["body"] = visibleConfig(snapshot, manager)
		}
		v.Booths = query("SELECT id,name FROM booths ORDER BY name")
		if err == nil {
			v.Outlets, err = c.outlets.ListOutlets(ctx)
		}
	default:
		v.Mode = "list"
		v.Outlets, err = c.outlets.ListOutlets(ctx)
		v.Booths = query(fleetSummary)
		if id := r.PathValue("id"); id != "" && err == nil {
			v.Mode = "detail"
			for _, row := range v.Booths {
				if row["id"] == id {
					v.Booth = row
					break
				}
			}
			if v.Booth == nil {
				http.NotFound(w, r)
				return
			}
			p.Title = v.Booth["name"].(string)
			for _, row := range query("SELECT json_pretty(heartbeat) AS heartbeat,json_pretty(inventory) AS inventory FROM booth_status WHERE booth_id=?", id) {
				v.Booth["heartbeat"] = row["heartbeat"]
				v.Booth["inventory"] = row["inventory"]
			}
			if manager && err == nil {
				var doc booths.Document
				doc, _, err = booths.Latest(ctx, db, "booth", id)
				v.Drivers = "{}"
				if d, ok := doc["desired_drivers"]; ok {
					raw, _ := json.Marshal(d)
					v.Drivers = string(raw)
				}
				v.Releases = query(releaseList)
			}
			v.Commands = query(`SELECT c.id,c.kind,c.args,c.created_by,datetime(c.created_at,'unixepoch') AS created,
 coalesce(c.status,CASE WHEN c.expires_at<=unixepoch() THEN 'expired' WHEN c.delivered_at IS NULL THEN 'queued' ELSE 'delivered' END) AS status,
 c.detail,d.command_id AS download FROM booth_commands c LEFT JOIN booth_diagnostics d ON d.command_id=c.id AND d.received_at>unixepoch()-2592000 WHERE c.booth_id=? ORDER BY c.created_at DESC`, id)
			v.Events = query("SELECT at,kind,data FROM booth_events WHERE booth_id=? ORDER BY received_at DESC LIMIT 50", id)
		}
	}
	if err != nil {
		c.fleetError(w, err)
		return
	}
	c.render(w, r, 200, "fleet.html", p)
}
