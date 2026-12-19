package adminauth

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"database/sql"
	"github.com/bhaktiyudha/bykami/api/internal/store"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the original password, not just schema defaults, after reopening
// a populated pre-Google file through the normal production migration runner.
func TestExistingPasswordAfterGoogleUpgrade(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("PRAGMA foreign_keys=ON")
	exec("CREATE TABLE schema_migrations(name TEXT PRIMARY KEY,applied_at INTEGER NOT NULL) STRICT")
	files, err := filepath.Glob("../store/migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if filepath.Base(path) >= "0021_" {
			break
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(b))
		exec("INSERT INTO schema_migrations VALUES(?,1)", "migrations/"+filepath.Base(path))
	}
	password, token := newToken(), newToken()
	lookup, digest := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(token))
	salt := []byte(newID())
	hash, err := pbkdf2.Key(sha256.New, password, salt, 1000, pbkdf2KeyLength)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO admin_credentials(id,label,lookup,hash,salt,created_at,can_manage,must_change) VALUES('a','old',?,?,?,1,1,0)", lookup[:], hash, salt)
	exec("INSERT INTO admin_sessions VALUES(?,'a',9999999999,1)", digest[:])
	exec("INSERT INTO attendance_users(id,email,full_name,role,status,created_at,updated_at) VALUES('x','staff@example.org','Staff','STAFF','ACTIVE',1,1)")
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := newTestRegistry(db, nil)
	if c, err := r.VerifyByLabel(t.Context(), "old", password); err != nil || !c.CanManage || c.MustChange {
		t.Fatal("old password failed", err)
	}
	if c, err := r.SessionForToken(t.Context(), token); err != nil || c.Method != "password" || !c.CanManage {
		t.Fatal("old session failed", err)
	}
}
