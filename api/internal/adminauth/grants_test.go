package adminauth

import (
	"slices"
	"testing"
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
