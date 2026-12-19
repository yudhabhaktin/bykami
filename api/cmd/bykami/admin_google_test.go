package main

import (
	"crypto/rand"
	"path/filepath"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func TestAdminGoogleConfig(t *testing.T) {
	const redirect = "https://admin.example.org/auth/google/callback"
	for _, key := range []string{"BYKAMI_ADMIN_GOOGLE_REDIRECT_URL", "BYKAMI_ATTENDANCE_GOOGLE_CLIENT_ID", "BYKAMI_ATTENDANCE_GOOGLE_CLIENT_SECRET"} {
		t.Setenv("BYKAMI_ADMIN_GOOGLE_REDIRECT_URL", redirect)
		t.Setenv("BYKAMI_ATTENDANCE_GOOGLE_CLIENT_ID", rand.Text())
		t.Setenv("BYKAMI_ATTENDANCE_GOOGLE_CLIENT_SECRET", rand.Text())
		c, ok := adminGoogleLogin(nil).OAuth.(*attendance.GoogleOAuthClient)
		if !ok || c.RedirectURI != redirect {
			t.Fatal("missing configured client")
		}
		t.Setenv(key, " ")
		if adminGoogleLogin(nil).OAuth != nil {
			t.Fatal("incomplete configuration enabled")
		}
	}
}

func TestAdminGoogleCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.db")
	for _, args := range [][]string{{"google", "invite", "shop", "first@example.org"}, {"google", "email", "shop", "second@example.org"}, {"google", "preview"}, {"password", "list"}} {
		if err := adminCmd(path, "", args); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	registry := adminauth.New(db, nil)
	c, err := registry.CredentialByLabel(t.Context(), "shop")
	if err != nil || c.Email != "second@example.org" || c.PasswordEnabled {
		t.Fatal("invalid invite")
	}
	if err = adminCmd(path, "", []string{"google", "email", "shop", "-"}); err != nil {
		t.Fatal(err)
	}
	c, err = registry.CredentialByLabel(t.Context(), "shop")
	if err != nil || c.Email != "" {
		t.Fatal("email retained")
	}
}
