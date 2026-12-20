package store

import "testing"

func TestOutletRadiusUnboundedMigration(t *testing.T) {
	db := openBeforeMigration(t, "0030_")
	defer db.Close()
	if _, err := db.Exec(`
INSERT INTO attendance_users(id,email) VALUES('u','staff@example.org');
INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0);
INSERT INTO attendance_shifts(id,outlet_id,name,start_time,end_time) VALUES('s','a','Morning','08:00','12:00');
INSERT INTO attendance_logs(id,user_id,outlet_id,attendance_date,server_timestamp_utc,latitude,longitude,gps_accuracy_meters,distance_meters,scheduled_shift_start,grace_minutes_snapshot,photo_expires_at)
VALUES('l','u','a','2026-12-19',1,0,0,1,0,'08:00',0,2);
INSERT INTO attendance_outlet_assignments(user_id,outlet_id) VALUES('u','a');
INSERT INTO outlet_apps(outlet_id,app,updated_by) VALUES('a','booth','actor');
INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by) VALUES('u','a','console','manager','actor');
INSERT INTO booking_resources(id,name,created_at,outlet_id) VALUES('room','Room',1,'a');`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE outlets SET radius_meters=501 WHERE id='a'`); err == nil {
		t.Fatal("pre-migration schema unexpectedly accepted a 501 m radius")
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{
		"outlets":                               1,
		"attendance_shifts":                     1,
		"attendance_logs":                       1,
		"attendance_outlet_assignments":         1,
		"outlet_apps":                           1,
		"outlet_grants":                         1,
		"booking_resources WHERE outlet_id='a'": 1,
		"pragma_foreign_key_check":              0,
		"pragma_foreign_keys":                   1,
		"sqlite_schema WHERE type='trigger' AND name='booth_outlet_change'":          1,
		"sqlite_schema WHERE type='table' AND name='outlets_new'":                    0,
		"schema_migrations WHERE name='migrations/0030_outlet_radius_unbounded.sql'": 1,
	} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s count=%d want=%d err=%v", table, n, want, err)
		}
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal(integrity, err)
	}
	if _, err := db.Exec(`UPDATE outlets SET radius_meters=10000 WHERE id='a'`); err != nil {
		t.Fatalf("10 km update: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO outlets(id,code,name,latitude,longitude,radius_meters) VALUES('b','BB','B',0,0,10000)`); err != nil {
		t.Fatalf("10 km insert: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO outlets(id,code,name,latitude,longitude,radius_meters) VALUES('c','CC','C',0,0,0)`); !IsConstraint(err) {
		t.Fatalf("0 m radius: %v", err)
	}
	var radius int
	if err := db.QueryRow(`SELECT radius_meters FROM outlets WHERE id='a'`).Scan(&radius); err != nil || radius != 10000 {
		t.Fatalf("stored radius=%d err=%v", radius, err)
	}
	// The rebuilt parent still cascades/restricts exactly as the children declare.
	if _, err := db.Exec(`DELETE FROM outlets WHERE id='b'`); err != nil {
		t.Fatalf("delete unreferenced outlet: %v", err)
	}
}
