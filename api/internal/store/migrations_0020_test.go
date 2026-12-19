package store

import (
	"database/sql"
	"io/fs"
	"sort"
	"strings"
	"testing"
)

func TestOutletsRenamePreservesExistingRowsAndForeignKeys(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.Contains(name, "0020_") {
			continue
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (name, applied_at) VALUES (?, 1)`, name); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := db.Exec(`
		INSERT INTO attendance_users (id, email) VALUES ('u', 'staff@example.com');
		INSERT INTO attendance_outlets (id, code, name, latitude, longitude)
			VALUES ('o', 'OUT', 'Existing', -8.2, 114.3);
		INSERT INTO attendance_shifts (id, outlet_id, name, start_time, end_time)
			VALUES ('s', 'o', 'Shift 1', '11:00', '17:00');
		INSERT INTO attendance_outlet_assignments (user_id, outlet_id) VALUES ('u', 'o');
		INSERT INTO attendance_logs (id, user_id, outlet_id, attendance_date, server_timestamp_utc,
			latitude, longitude, gps_accuracy_meters, distance_meters, scheduled_shift_start,
			grace_minutes_snapshot, photo_expires_at)
			VALUES ('l', 'u', 'o', '2026-12-19', 1, 0, 0, 1, 0, '11:00', 0, 2);`); err != nil {
		t.Fatal(err)
	}

	body, err := migrations.ReadFile("migrations/0020_outlets_master.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(body)); err != nil {
		t.Fatalf("apply 0020: %v", err)
	}

	var outlets, viewOutlets, shifts, logs int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM outlets),
		(SELECT COUNT(*) FROM attendance_outlets),
		(SELECT COUNT(*) FROM attendance_shifts),
		(SELECT COUNT(*) FROM attendance_logs)`).Scan(&outlets, &viewOutlets, &shifts, &logs); err != nil {
		t.Fatal(err)
	}
	if outlets != 1 || viewOutlets != 1 || shifts != 1 || logs != 1 {
		t.Fatalf("counts after rename: outlets=%d view=%d shifts=%d logs=%d", outlets, viewOutlets, shifts, logs)
	}
	var fkErrors int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fkErrors); err != nil {
		t.Fatal(err)
	}
	if fkErrors != 0 {
		t.Fatalf("foreign_key_check returned %d rows", fkErrors)
	}
	for table, want := range map[string]string{
		"attendance_outlet_assignments": "CASCADE",
		"attendance_shifts":             "CASCADE",
		"attendance_logs":               "NO ACTION",
	} {
		var action string
		if err := db.QueryRow(`SELECT on_delete FROM pragma_foreign_key_list(?)
			WHERE "from" = 'outlet_id' AND "table" = 'outlets' AND "to" = 'id'`, table).Scan(&action); err != nil {
			t.Fatalf("%s reference: %v", table, err)
		}
		if action != want {
			t.Errorf("%s ON DELETE %s, want %s", table, action, want)
		}
	}
	if _, err := db.Exec(`INSERT INTO attendance_outlets (id, code, name, latitude, longitude)
		VALUES ('new', 'NEW', 'Old binary write', 0, 0)`); err == nil {
		t.Error("old binary write through compatibility view unexpectedly succeeded")
	}
}
