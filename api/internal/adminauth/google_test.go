package adminauth

import (
	"errors"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func googleRegistry(t *testing.T) (*Registry, GoogleIdentity, AttendanceMatch) {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`INSERT INTO attendance_users(id,google_sub,email,full_name,role,status,created_at,updated_at)
 VALUES('person-id','subject','shop@example.org','Shop','ADMIN','ACTIVE',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	return newTestRegistry(db, nil), GoogleIdentity{Sub: "subject", Email: "shop@example.org", EmailVerified: true}, AttendanceMatch{"person-id", true}
}

func TestConcurrentAbsensiProvisionAndNativeManager(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	results := make(chan error, 8)
	for range 8 {
		go func() { _, err := r.ResolveGoogle(ctx, g, a); results <- err }()
	}
	for range 8 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	all, err := r.List(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("rows=%d err=%v", len(all), err)
	}
	c := all[0]
	if c.Source != "absensi" || c.CanManage || !c.ViaAbsensi || c.PasswordEnabled || c.GoogleLinkedAt == nil || c.CreatedBy != "absensi:auto" {
		t.Fatal("invalid provisioned grants")
	}
	if _, err = r.VerifyByLabel(ctx, c.Label, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("password allowed")
	}
	if _, err = r.ResetPassword(ctx, c.Label, "cli"); err == nil {
		t.Fatal("reset allowed")
	}
	for _, err = range []error{r.SetManage(ctx, c.Label), r.UnsetManage(ctx, c.Label), r.SetPassword(ctx, c.Label, newToken()), r.UnlinkGoogle(ctx, c.ID), r.SetEmail(ctx, c.Label, "", "cli")} {
		if err == nil {
			t.Fatal("Absensi credential modified")
		}
	}
	if _, err = r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if n, err := r.ManagerCount(ctx); err != nil || n != 1 {
		t.Fatal("wrong native count")
	}
	if r.UnsetManage(ctx, "owner") != ErrLastManager || r.Remove(ctx, "owner") != ErrLastManager {
		t.Fatal("last native manager lost")
	}
}

func TestGoogleIdentityPrecedence(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	if _, err := r.Add(ctx, g.Email); err != nil {
		t.Fatal(err)
	}
	c, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || c.Label != g.Email+"#person" {
		t.Fatal("label matched or collision unresolved", err)
	}
	g.Email = "changed@example.org"
	updated, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || updated.Email != g.Email || updated.ID != c.ID {
		t.Fatal("email update")
	}
	if err = r.InviteGoogle(ctx, "another", "another@example.org", "owner"); err != nil {
		t.Fatal(err)
	}
	g.Email = "another@example.org"
	same, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || same.ID != c.ID || same.Email != updated.Email {
		t.Fatal("subject lost precedence")
	}
}

func TestGoogleEmailChangeRevokesAndResetEnables(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	if _, err := r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := r.InviteGoogle(ctx, "cashier", " SHOP@example.org ", "owner"); err != nil {
		t.Fatal(err)
	}
	c, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || c.Label != "cashier" || !c.ViaAbsensi || c.CanManage {
		t.Fatal("failed to link invite", err)
	}
	if r.UnlinkGoogle(ctx, c.ID) == nil {
		t.Fatal("Google-only unlink")
	}
	token, err := r.StartSession(ctx, c.ID, "google")
	if err != nil {
		t.Fatal(err)
	}
	if err = r.SetEmail(ctx, c.Label, "second@example.org", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.StartGoogleSession(ctx, c); err == nil {
		t.Fatal("stale Google binding minted a session")
	}
	if _, err = r.SessionForToken(ctx, token); err != ErrNotFound {
		t.Fatal("old session")
	}
	c, err = r.CredentialByLabel(ctx, c.Label)
	if err != nil || c.GoogleSub != "" || c.AttendanceUserID != "" || c.GoogleLinkedAt != nil {
		t.Fatal("stale binding")
	}
	pw, err := r.ResetPassword(ctx, c.Label, "owner")
	if err != nil {
		t.Fatal(err)
	}
	c, err = r.VerifyByLabel(ctx, c.Label, pw)
	if err != nil || !c.MustChange || !c.PasswordEnabled {
		t.Fatal("password reset")
	}
	if err = r.Remove(ctx, c.Label); err != nil {
		t.Fatal(err)
	}
	if r.Enable(ctx, c.Label, "owner") == nil {
		t.Fatal("console disable must be terminal")
	}
}

func TestDisabledLinkedConsoleBlocksAutoProvision(t *testing.T) {
	r, g, a := googleRegistry(t)
	ctx := t.Context()
	if _, err := r.Add(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := r.InviteGoogle(ctx, "linked", g.Email, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ResolveGoogle(ctx, g, a); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(ctx, "linked"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ResolveGoogle(ctx, g, a); err != ErrDisabled {
		t.Fatal("disable bypassed", err)
	}
	if err := r.InviteGoogle(ctx, "new", g.Email, "owner"); err != nil {
		t.Fatal(err)
	}
	c, err := r.ResolveGoogle(ctx, g, a)
	if err != nil || c.Label != "new" || c.ViaAbsensi {
		t.Fatal("explicit reinvite should grant only console role")
	}
}
