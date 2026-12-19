package store

import (
	"io/fs"
	"path"
	"strings"
	"testing"
)

func TestMigrationNumbersUniqueAndBoothUpgrade(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, name := range names {
		base := path.Base(name)
		if len(base) < 4 {
			t.Fatalf("unexpected migration name %q", base)
		}
		prefix := base[:4]
		if prev, ok := seen[prefix]; ok {
			t.Errorf("duplicate migration number %s: %s and %s", prefix, prev, base)
		}
		seen[prefix] = base
	}
	for _, want := range []string{
		"0021_admin_google.sql",
		"0022_booth_releases.sql",
		"0023_booths.sql",
		"0024_booth_control.sql",
		"0025_booth_telemetry.sql",
		"0026_booth_uploads.sql",
		"0027_whatsapp_templates.sql",
	} {
		if seen[want[:4]] != want {
			t.Errorf("migration %s missing or misnumbered (got %q)", want, seen[want[:4]])
		}
	}
	if _, ok := seen["0016"]; !ok {
		t.Fatal("main's 0016 migration missing")
	}

	// A production database that has only main's migrations through 0021
	// (including #121's 0021_admin_google) must upgrade cleanly.
	db := openBeforeMigration(t, "0022_")
	defer db.Close()
	for _, name := range []string{"0022_booth_releases.sql", "0023_booths.sql", "0024_booth_control.sql", "0025_booth_telemetry.sql", "0026_booth_uploads.sql", "0027_whatsapp_templates.sql"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name=?`, "migrations/"+name).Scan(&n); err != nil || n != 0 {
			t.Fatalf("migration %s applied before upgrade: %d %v", name, n, err)
		}
	}
	var hasGoogle int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name='migrations/0021_admin_google.sql'`).Scan(&hasGoogle); err != nil || hasGoogle != 1 {
		t.Fatalf("main migration 0021 not present before upgrade: %d %v", hasGoogle, err)
	}
	if _, err := db.Exec(`INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('o','OO','Outlet',0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatalf("upgrade after main: %v", err)
	}
	for _, want := range []struct{ table string }{
		{"booth_releases"}, {"booths"}, {"booth_configs"}, {"booth_events"}, {"booth_galleries"}, {"booth_deliveries"}, {"whatsapp_templates"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, want.table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s after upgrade: %d %v", want.table, n, err)
		}
	}
	var legacy int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name='whatsapp_settings'`).Scan(&legacy); err != nil || legacy != 0 {
		t.Errorf("legacy whatsapp_settings table exists: %d %v", legacy, err)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM whatsapp_templates`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("whatsapp_templates seed rows = %d, want 0 (%v)", rows, err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('Halo {link}','op')`); err != nil {
		t.Fatalf("valid template insert: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES(?, 'op')`, strings.Repeat("a", 995)+"{link}"); !IsConstraint(err) {
		t.Fatalf("1001-rune insert = %v, want constraint", err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('no link here','op')`); !IsConstraint(err) {
		t.Fatalf("missing-link insert = %v, want constraint", err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_templates(body,created_by) VALUES('', 'op')`); !IsConstraint(err) {
		t.Fatalf("empty insert = %v, want constraint", err)
	}
}
