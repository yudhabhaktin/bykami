package adminauth

import (
	"slices"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func TestLiveOutletGrants(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	a.Active = false
	exec := func(q string) {
		t.Helper()
		if _, err := r.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0),('b','BB','B',0,0)")
	if _, err := r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	all, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set := func(want error, ids ...string) {
		t.Helper()
		if err := r.SetConsoleGrants(ctx, all[0].ID, a.ID, ids); err != want {
			t.Fatal(err, want)
		}
	}
	set(ErrGrantNotEligible, "a")
	for _, status := range []string{"DISABLED", "PENDING"} {
		exec("UPDATE attendance_users SET role='STAFF',status='" + status + "'")
		set(ErrGrantNotEligible, "a")
	}
	exec("UPDATE attendance_users SET status='ACTIVE'")
	if _, err := r.ResolveGoogle(ctx, g, a); err != ErrNotFound {
		t.Fatal(err)
	}
	set(nil, "a", "a")
	set(nil, "a")
	set(ErrNotFound, "missing")
	c, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || !c.Scoped || c.PasswordEnabled || c.CanManage || !slices.Equal(c.Outlets, []string{"a"}) {
		t.Fatal("provision", err)
	}
	token, err := r.StartGoogleSession(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	session := func(outlet string, manager bool, want error) {
		t.Helper()
		v, e := r.SessionForToken(ctx, token)
		if e != want || v.CanManage != manager || v.Scoped != (outlet != "") || outlet != "" && !slices.Equal(v.Outlets, []string{outlet}) {
			t.Fatal("session", e)
		}
	}
	session("a", false, nil)
	set(nil, "b")
	session("b", false, nil)
	exec("UPDATE attendance_users SET role='ADMIN'")
	session("", true, nil)
	exec("UPDATE attendance_users SET role='STAFF',status='DISABLED'")
	session("", false, ErrNotFound)
	exec("UPDATE attendance_users SET status='ACTIVE'")
	set(nil)
	session("", false, ErrNotFound)
	if _, err := r.ResolveGoogle(ctx, g, a); err != ErrRevoked {
		t.Fatal(err)
	}
	var n int
	if err := r.db.QueryRow("SELECT COUNT(DISTINCT action||json_extract(metadata,'$.outlet_id')) FROM attendance_audit_logs WHERE actor_user_id='admin:owner' AND entity_id='person-id' AND action IN ('console_grant.add','console_grant.remove')").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	set(nil, "a")
	if err := r.Remove(ctx, c.Label); err != nil {
		t.Fatal(err)
	}
	session("", false, ErrNotFound)
	if _, err := r.ResolveGoogle(ctx, g, a); err != ErrDisabled {
		t.Fatal(err)
	}
}

func TestConsoleGrantEligibilityAndDeletion(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := r.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE attendance_users SET role='STAFF'; INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0)")
	a.Active = false
	if _, err := r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	rows, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set := func(want error) {
		t.Helper()
		if err := r.SetConsoleGrants(ctx, rows[0].ID, a.ID, []string{"a"}); err != want {
			t.Fatal(err, want)
		}
	}
	if err := r.InviteGoogle(ctx, "counter", g.Email, "test"); err != nil {
		t.Fatal(err)
	}
	set(ErrGrantNotEligible)
	exec("UPDATE admin_credentials SET email=NULL,attendance_user_id='person-id' WHERE label='counter'")
	set(ErrGrantNotEligible)
	exec("UPDATE admin_credentials SET attendance_user_id=NULL WHERE label='counter'")
	set(nil)
	c, err := r.ResolveGoogle(ctx, g, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetConsoleGrants(ctx, c.ID, a.ID, nil); err != ErrGrantNotEligible {
		t.Fatal("scoped actor", err)
	}
	token, err := r.StartGoogleSession(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	exec("DELETE FROM attendance_users")
	if _, err := r.SessionForToken(ctx, token); err != ErrNotFound {
		t.Fatal(err)
	}
	if grants, err := r.Grants(ctx, a.ID); err != nil || len(grants) != 0 {
		t.Fatal("cascade", err)
	}
}

func TestConsoleGrantAuditDiffAndIdempotence(t *testing.T) {
	r, _, a := googleRegistry(t)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := r.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE attendance_users SET role='STAFF';
 INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0),('b','BB','B',0,0)`)
	if _, err := r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Add(ctx, "cashier"); err != nil {
		t.Fatal(err)
	}
	owner, err := r.CredentialByLabel(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	cashier, err := r.CredentialByLabel(ctx, "cashier")
	if err != nil {
		t.Fatal(err)
	}
	// A non-manager console credential is not a grant administrator.
	if err := r.SetConsoleGrants(ctx, cashier.ID, a.ID, []string{"a"}); err != ErrGrantNotEligible {
		t.Fatal("non-manager actor", err)
	}
	set := func(ids ...string) {
		t.Helper()
		if err := r.SetConsoleGrants(ctx, owner.ID, a.ID, ids); err != nil {
			t.Fatal(err)
		}
	}
	auditRows := func() int {
		t.Helper()
		var n int
		if err := r.db.QueryRow(`SELECT COUNT(*) FROM attendance_audit_logs WHERE action LIKE 'console_grant.%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	set("a", "b")
	if names, err := r.OutletManagers(ctx, "a"); err != nil || !slices.Equal(names, []string{"Shop"}) {
		t.Fatalf("outlet managers = %v, %v", names, err)
	}
	// Future-app grants live beside console grants and are never removed by
	// console grant edits.
	exec("INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by) VALUES('person-id','a','booth','viewer','test')")
	if ids, err := r.ConsoleOutlets(ctx, a.ID); err != nil || !slices.Equal(ids, []string{"a", "b"}) {
		t.Fatalf("console outlets = %v, %v", ids, err)
	}
	if grants, err := r.Grants(ctx, a.ID); err != nil || len(grants) != 3 {
		t.Fatalf("grants = %v, %v", grants, err)
	}
	before := auditRows()
	set("a", "b")
	if got := auditRows(); got != before {
		t.Fatalf("idempotent save wrote %d audit rows", got-before)
	}
	set("b")
	if ids, err := r.ConsoleOutlets(ctx, a.ID); err != nil || !slices.Equal(ids, []string{"b"}) {
		t.Fatalf("console outlets after diff = %v, %v", ids, err)
	}
	set()
	if ids, err := r.ConsoleOutlets(ctx, a.ID); err != nil || len(ids) != 0 {
		t.Fatalf("console outlets after clear = %v, %v", ids, err)
	}
	var future int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM outlet_grants WHERE person_id='person-id' AND app='booth' AND outlet_id='a'`).Scan(&future); err != nil || future != 1 {
		t.Fatalf("future grant = %d, %v", future, err)
	}
	var console int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM outlet_grants WHERE person_id='person-id' AND app='console'`).Scan(&console); err != nil || console != 0 {
		t.Fatalf("console grants left = %d, %v", console, err)
	}
	rows, err := r.db.Query(`SELECT actor_user_id,action,entity_type,entity_id,
 json_extract(metadata,'$.outlet_id'),json_extract(metadata,'$.app'),json_extract(metadata,'$.role')
 FROM attendance_audit_logs WHERE action LIKE 'console_grant.%' ORDER BY action, json_extract(metadata,'$.outlet_id')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type auditRow struct{ actor, action, kind, entity, outlet, app, role string }
	var got []auditRow
	for rows.Next() {
		var row auditRow
		if err := rows.Scan(&row.actor, &row.action, &row.kind, &row.entity, &row.outlet, &row.app, &row.role); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []auditRow{
		{"admin:owner", "console_grant.add", "user", "person-id", "a", "console", "manager"},
		{"admin:owner", "console_grant.add", "user", "person-id", "b", "console", "manager"},
		{"admin:owner", "console_grant.remove", "user", "person-id", "a", "console", "manager"},
		{"admin:owner", "console_grant.remove", "user", "person-id", "b", "console", "manager"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("audit rows = %#v, want %#v", got, want)
	}
}

func TestScopedGoogleSignInDoesNotRequirePreboundAttendanceSubject(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0);
 INSERT INTO attendance_users(id,email,full_name,role,status,created_at,updated_at)
 VALUES('p','new@example.org','New Person','STAFF','ACTIVE',1,1);
 INSERT INTO outlet_grants(person_id,outlet_id,app,role,granted_by)
 VALUES('p','a','console','manager','admin:owner')`); err != nil {
		t.Fatal(err)
	}
	r := newTestRegistry(db, nil)
	ctx := t.Context()
	c, err := r.ResolveGoogle(ctx, GoogleIdentity{Sub: "sub-1", Email: "new@example.org", EmailVerified: true}, AttendanceMatch{ID: "p", Active: false})
	if err != nil || !c.Scoped || c.CanManage || c.PasswordEnabled || c.Source != "absensi" || !slices.Equal(c.Outlets, []string{"a"}) {
		t.Fatalf("provisioned credential = %+v, err=%v", c, err)
	}
	token, err := r.StartGoogleSession(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.SessionForToken(ctx, token)
	if err != nil || !session.Scoped || session.CanManage || !slices.Equal(session.Outlets, []string{"a"}) {
		t.Fatalf("session = %+v, err=%v", session, err)
	}
}
