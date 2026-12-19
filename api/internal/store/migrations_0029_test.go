package store

import "testing"

func TestOutletGrantsMigration(t *testing.T) {
	db := openBeforeMigration(t, "0029_")
	defer db.Close()
	if _, err := db.Exec(`
 INSERT INTO attendance_users(id,email) VALUES('u','staff@example.org');
 INSERT INTO outlets(id,code,name,latitude,longitude) VALUES
 ('a','AA','A',0,0),('b','BB','B',0,0),('c','CC','C',0,0),('d','DD','D',0,0),('e','EE','E',0,0);
 INSERT INTO attendance_shifts(id,outlet_id,name,start_time,end_time) VALUES('s','a','Morning','08:00','12:00');
 INSERT INTO attendance_logs(id,user_id,outlet_id,attendance_date,server_timestamp_utc,latitude,longitude,gps_accuracy_meters,distance_meters,scheduled_shift_start,grace_minutes_snapshot,photo_expires_at)
 VALUES('l','u','a','2026-12-19',1,0,0,1,0,'08:00',0,2);
INSERT INTO booking_resources(id,name,created_at) VALUES('room','Room',1);
INSERT INTO catalog_groups(id,name,note,order_index,created_at) VALUES('photobox','Box','',0,1);
INSERT INTO catalog_packages(id,group_id,name,description,prints_included,order_index,created_at,updated_at) VALUES('pkg','photobox','Package','Test',1,0,1,1);
INSERT INTO booking_services(id,resource_id,name,service_line,price_idr,price_per_person,duration_minutes,buffer_minutes,headcount_min,headcount_max,package_id,price_display,created_at) VALUES('pkg','room','Box','photobox',30000,1,10,0,1,5,'pkg','shown',1);
INSERT INTO bookings(id,resource_id,service_id,starts_at,ends_at,headcount,name,phone,created_at,price_idr,price_per_person,total_idr) VALUES('bk','room','pkg',1,601,1,'Test','123',1,30000,1,30000);`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"booking_resources": 1, "booking_resources WHERE outlet_id IS NOT NULL": 0, "bookings": 1, "booking_services": 1, "outlets": 5, "attendance_users": 1, "attendance_shifts": 1, "attendance_logs": 1, "outlet_grants": 0, "pragma_foreign_key_check": 0, "sqlite_schema WHERE name='attendance_outlets'": 0, "schema_migrations WHERE name='migrations/0029_outlet_grants.sql'": 1} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s count=%d want=%d err=%v", table, n, want, err)
		}
	}
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatal(result, err)
	}

	const insert = "INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by) VALUES('u','b','console','manager','actor')"
	if _, err := db.Exec(insert); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{insert, "DELETE FROM outlets WHERE id='b'", "UPDATE booking_resources SET outlet_id='missing'", "UPDATE outlet_grants SET app='A'", "UPDATE outlet_grants SET role='bad!'", "UPDATE outlet_grants SET granted_by=''", "UPDATE outlet_grants SET person_id='missing'", "UPDATE outlet_grants SET outlet_id='missing'"} {
		if _, err := db.Exec(q); !IsConstraint(err) {
			t.Errorf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec("DELETE FROM attendance_logs"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM attendance_users WHERE id='u'"); err != nil {
		t.Fatal(err)
	}
	var grants int
	if err := db.QueryRow("SELECT COUNT(*) FROM outlet_grants").Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("person delete did not cascade grants: %d, %v", grants, err)
	}
}

func TestOutletGrantsFreshDatabase(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for label, query := range map[string]string{
		"outlet_grants table":      "SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name='outlet_grants'",
		"outlet_grants columns":    "SELECT COUNT(*) FROM pragma_table_info('outlet_grants') WHERE name IN ('person_id','outlet_id','app','role','granted_by','granted_at')",
		"booking_resources column": "SELECT COUNT(*) FROM pragma_table_info('booking_resources') WHERE name='outlet_id' AND \"notnull\"=0",
		"outlet grants index":      "SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='idx_outlet_grants_outlet'",
		"room outlet index":        "SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='idx_booking_resources_outlet'",
		"grant person cascade":     "SELECT COUNT(*) FROM pragma_foreign_key_list('outlet_grants') WHERE \"table\"='attendance_users' AND \"from\"='person_id' AND on_delete='CASCADE'",
		"grant outlet restrict":    "SELECT COUNT(*) FROM pragma_foreign_key_list('outlet_grants') WHERE \"table\"='outlets' AND \"from\"='outlet_id' AND on_delete='RESTRICT'",
		"room outlet foreign key":  "SELECT COUNT(*) FROM pragma_foreign_key_list('booking_resources') WHERE \"table\"='outlets' AND \"from\"='outlet_id'",
		"migration recorded":       "SELECT COUNT(*) FROM schema_migrations WHERE name='migrations/0029_outlet_grants.sql'",
	} {
		want := 1
		if label == "outlet_grants columns" {
			want = 6
		}
		var n int
		if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d, want %d (%v)", label, n, want, err)
		}
	}
	var grants int
	if err := db.QueryRow("SELECT COUNT(*) FROM outlet_grants").Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("fresh grants = %d, %v", grants, err)
	}
}
