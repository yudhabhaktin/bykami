package store

import "testing"

func TestOutletAppsMigration(t *testing.T) {
	db := openBeforeMigration(t, "0028_")
	defer db.Close()
	if _, err := db.Exec(`
 INSERT INTO attendance_users(id,email) VALUES('u','staff@example.org');
 INSERT INTO outlets(id,code,name,latitude,longitude) VALUES
 ('a','AA','A',0,0),('b','BB','B',0,0),('c','CC','C',0,0),('d','DD','D',0,0),('e','EE','E',0,0);
 INSERT INTO attendance_shifts(id,outlet_id,name,start_time,end_time) VALUES('s','a','Morning','08:00','12:00');
 INSERT INTO attendance_logs(id,user_id,outlet_id,attendance_date,server_timestamp_utc,latitude,longitude,gps_accuracy_meters,distance_meters,scheduled_shift_start,grace_minutes_snapshot,photo_expires_at)
 VALUES('l','u','a','2026-12-19',1,0,0,1,0,'08:00',0,2);`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"outlets": 5, "attendance_users": 1, "attendance_shifts": 1, "attendance_logs": 1, "outlet_apps": 0, "pragma_foreign_key_check": 0, "sqlite_schema WHERE name='attendance_outlets'": 0, "schema_migrations WHERE name='migrations/0028_outlet_apps.sql'": 1} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s count=%d want=%d err=%v", table, n, want, err)
		}
	}
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatal(result, err)
	}
	const insert = "INSERT INTO outlet_apps(outlet_id,app,settings,updated_by) VALUES('b',?,?,'actor')"
	for _, slug := range []string{"absensi", "attendance", "console", "A", "x", "1a", "a_b", "aB", "abcdefghijklmnopqrstuvwxyz0123456789"} {
		if _, err := db.Exec(insert, slug, "{}"); !IsConstraint(err) {
			t.Errorf("slug %q: %v", slug, err)
		}
	}
	for _, settings := range []string{"[]", "nope", "true", "null"} {
		if _, err := db.Exec(insert, "booth", settings); err == nil {
			t.Errorf("accepted %q", settings)
		}
	}
	if _, err := db.Exec(insert, "booth", "{}"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"DELETE FROM outlets WHERE id='b'",
		"INSERT INTO outlet_apps(outlet_id,app,updated_by) VALUES('missing','booth','actor')",
		"INSERT INTO outlet_apps(outlet_id,app,updated_by) VALUES('b','booth','actor')",
		"UPDATE outlet_apps SET enabled=2", "UPDATE outlet_apps SET updated_by=''",
	} {
		if _, err := db.Exec(query); !IsConstraint(err) {
			t.Errorf("%s: %v", query, err)
		}
	}
}
