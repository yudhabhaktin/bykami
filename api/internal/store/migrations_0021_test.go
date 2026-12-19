package store

import "testing"

func TestAdminGoogleUpgrade(t *testing.T) {
	db := openBeforeMigration(t, "0021_")
	defer db.Close()
	_, err := db.Exec(`INSERT INTO admin_credentials(id,label,lookup,hash,salt,created_at,can_manage)
 VALUES('c','existing',randomblob(32),randomblob(32),randomblob(16),1,1);
 INSERT INTO admin_sessions(token_hash,credential_id,created_at,expires_at) VALUES(randomblob(32),'c',1,9999999999);
 INSERT INTO attendance_users(id,email,full_name,role,status,created_at,updated_at)
 VALUES('u','existing@example.org','Existing','ADMIN','ACTIVE',1,1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrate(db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM admin_sessions s JOIN admin_credentials c ON c.id=s.credential_id
 WHERE method='password' AND source='console' AND password_enabled AND can_manage AND must_change AND google_sub IS NULL`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("existing password session: %d %v", count, err)
	}
	if _, err = db.Exec(`UPDATE admin_credentials SET attendance_user_id='u'; DELETE FROM attendance_users WHERE id='u'`); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT count(*) FROM admin_credentials WHERE attendance_user_id IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatalf("FK SET NULL: %d %v", count, err)
	}
}
