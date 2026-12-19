package admin_test

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/admin"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

type fakeLogin struct {
	attendance.GoogleIdentity
	verifier string
}

func (g *fakeLogin) AuthURL(state, verifier string) string {
	g.verifier = verifier
	return "https://accounts.google.com/?state=" + state
}
func (g *fakeLogin) Exchange(ctx context.Context, code, verifier string) (attendance.GoogleIdentity, error) {
	if code != "accepted" || len(verifier) < 43 || verifier != g.verifier {
		return attendance.GoogleIdentity{}, errors.New("invalid exchange")
	}
	return g.GoogleIdentity, nil
}

const stateName = "bykami_admin_oauth"

func loginFixture(t *testing.T) (fixture, *fakeLogin) {
	t.Helper()
	f := newFixture(t)
	g := &fakeLogin{GoogleIdentity: attendance.GoogleIdentity{Sub: "subject", Email: "shop@example.org", EmailVerified: true}}
	f.console.GoogleLogin = admin.GoogleLogin{OAuth: g, Attendance: attendance.New(attendance.Config{DB: f.db})}
	f.h = f.console.Handler()
	return f, g
}

func seedAdmins(t *testing.T, f fixture) {
	t.Helper()
	_, err := f.db.Exec(`INSERT INTO attendance_users(id,email,full_name,role,status,created_at,updated_at) VALUES
 ('person','shop@example.org','Shop','ADMIN','ACTIVE',1,1),
 ('other','other@example.org','Other','ADMIN','ACTIVE',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
}

func assertPage(t *testing.T, w *httptest.ResponseRecorder, status int, contains string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), contains) {
		t.Fatalf("status=%d want %d, expected text %q", w.Code, status, contains)
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "<script") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("unsafe page")
	}
}

func beginLogin(t *testing.T, f fixture, path, token string, v url.Values) string {
	t.Helper()
	w := f.post(t, path, v, token)
	state := cookieNamed(w, stateName)
	if w.Code != 303 || state == "" || !strings.HasSuffix(w.Header().Get("Location"), "state="+state) {
		t.Fatalf("start returned %d", w.Code)
	}
	for _, ck := range w.Result().Cookies() {
		if ck.Name == stateName && (ck.Path != "/auth/google" || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.MaxAge != 600 || ck.Domain != "") {
			t.Fatal("unsafe state cookie")
		}
	}
	return state
}
func callback(t *testing.T, f fixture, state, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "/auth/google/callback?code=accepted&state="+state, nil)
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: stateName, Value: cookie})
	}
	r.AddCookie(&http.Cookie{Name: "bykami_gstate", Value: "calendar"})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	for _, ck := range w.Result().Cookies() {
		if ck.Name == stateName && ck.MaxAge < 0 {
			return w
		}
	}
	t.Fatal("missing state cleanup")
	return nil
}

func signGoogle(t *testing.T, f fixture, allow bool) string {
	t.Helper()
	state := beginLogin(t, f, "/auth/google/start", "", nil)
	w := callback(t, f, state, state)
	if !allow {
		assertPage(t, w, 401, "Akun Google ini tidak punya akses ke konsol.")
		if cookieNamed(w, cookieName) != "" {
			t.Fatal("refused session issued")
		}
		return ""
	}
	assertPage(t, w, 200, "Lanjut ke konsol")
	for _, ck := range w.Result().Cookies() {
		if ck.Name == cookieName && ck.HttpOnly && ck.Secure && ck.SameSite == http.SameSiteStrictMode && ck.MaxAge == 2592000 && ck.Path == "/" && ck.Domain == "" {
			return ck.Value
		}
	}
	t.Fatal("missing Strict session")
	return ""
}

func TestGoogleSwitchStateAndLockout(t *testing.T) {
	f, _ := loginFixture(t)
	seedAdmins(t, f)
	assertPage(t, f.get(t, "/", ""), 200, "Masuk dengan Google")
	token := signGoogle(t, f, true)
	password := f.signIn(t)
	state := beginLogin(t, f, "/auth/google/start", "", nil)
	for _, cookie := range []string{"", "wrong"} {
		assertPage(t, callback(t, f, state, cookie), 401, "tidak punya akses")
	}
	if countRows(t, f, "SELECT count(*) FROM admin_login_attempts") != 3 {
		t.Fatal("attempts")
	}
	for range 8 {
		callback(t, f, state, "wrong")
	}
	assertPage(t, callback(t, f, state, state), 401, "tidak punya akses")
	assertPage(t, f.post(t, "/auth/google/start", nil, ""), 401, "tidak punya akses")
	f.console.GoogleLogin = admin.GoogleLogin{}
	f.h = f.console.Handler()
	if strings.Contains(f.get(t, "/", "").Body.String(), "Masuk dengan Google") || f.post(t, "/auth/google/start", nil, "").Code != 404 || f.get(t, "/auth/google/callback", "").Code != 404 {
		t.Fatal("unconfigured routes")
	}
	if f.get(t, "/operators", token).Code != 303 || f.get(t, "/operators", password).Code != 200 {
		t.Fatal("kill switch")
	}
}

func TestGoogleLiveAbsensiGrant(t *testing.T) {
	for _, change := range []string{"demote", "revoke", "delete", "pending", "disable"} {
		t.Run(change, func(t *testing.T) {
			f, _ := loginFixture(t)
			seedAdmins(t, f)
			token := signGoogle(t, f, true)
			ctx := t.Context()
			c, err := f.auth.SessionForToken(ctx, token)
			if err != nil || c.Label != "shop@example.org" || !c.CanManage || c.Source != "absensi" || c.PasswordEnabled || c.Method != "google" {
				t.Fatal("wrong principal")
			}
			assertPage(t, f.get(t, "/master-data", token), 200, "")
			assertPage(t, f.get(t, "/operators", token), 200, "Admin Absensi")
			assertPage(t, f.get(t, "/akun", token), 200, "Akses manajer dari Absensi")
			if countRows(t, f, "SELECT count(*) FROM attendance_audit_logs WHERE action='user.google_bound_via_console'") != 1 {
				t.Fatal("missing audit")
			}
			svc := f.console.Attendance
			switch change {
			case "demote":
				role := "STAFF"
				_, err = svc.UpdateUser(ctx, "other", "person", attendance.UserInput{Role: &role})
			case "revoke":
				_, err = svc.RevokeUserAccess(ctx, "other", "person")
			case "delete":
				err = svc.DeleteUser(ctx, "other", "person")
			case "pending":
				status := "PENDING"
				_, err = svc.UpdateUser(ctx, "other", "person", attendance.UserInput{Status: &status})
			case "disable":
				err = f.auth.RemoveWithActor(ctx, c.Label, operatorLabel)
			}
			if err != nil {
				t.Fatal(err)
			}
			if w := f.get(t, "/operators", token); w.Code != 303 || w.Header().Get("Location") != "/" {
				t.Fatal("revoked session survived")
			}
			signGoogle(t, f, false)
			if change == "disable" {
				if err = f.auth.Enable(ctx, c.Label, operatorLabel); err != nil {
					t.Fatal(err)
				}
				signGoogle(t, f, true)
				if f.get(t, "/operators", token).Code != 303 {
					t.Fatal("old session revived")
				}
			}
		})
	}
}

func TestGoogleLinkPasswordAndFallback(t *testing.T) {
	f, g := loginFixture(t)
	seedAdmins(t, f)
	ctx := t.Context()
	pw, err := f.auth.Add(ctx, "staff")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.auth.SetPassword(ctx, "staff", pw); err != nil {
		t.Fatal(err)
	}
	token := cookieNamed(f.post(t, "/login", url.Values{"username": {"staff"}, "password": {pw}}, ""), cookieName)
	page := f.get(t, "/akun", token)
	assertPage(t, page, 200, "Hubungkan Google")
	csrf := csrfFrom(t, page.Body.String())
	for _, path := range []string{"/akun/google/link", "/akun/google/unlink", "/operators/enable", "/operators/email", "/operators/add"} {
		if f.post(t, path, nil, token).Code != 403 {
			t.Fatalf("unguarded %s", path)
		}
	}
	state := beginLogin(t, f, "/akun/google/link", token, url.Values{"csrf": {csrf}})
	assertPage(t, callback(t, f, state, state), 200, `href="/akun"`)
	assertPage(t, callback(t, f, state, state), 401, "tidak punya akses")
	google := signGoogle(t, f, true)
	for _, session := range []string{token, google} {
		assertPage(t, f.get(t, "/operators", session), 200, "ya, dari Absensi")
	}
	if countRows(t, f, "SELECT count(*) FROM admin_credentials") != 2 {
		t.Fatal("duplicate")
	}
	role := "STAFF"
	if _, err = f.console.Attendance.UpdateUser(ctx, "other", "person", attendance.UserInput{Role: &role}); err != nil {
		t.Fatal(err)
	}
	if f.get(t, "/operators", google).Code != 403 {
		t.Fatal("demoted manager")
	}
	assertPage(t, f.get(t, "/akun", google), 200, "Putuskan Google")
	if _, err = f.auth.ResetPassword(ctx, "staff", operatorLabel); err != nil {
		t.Fatal(err)
	}
	if f.get(t, "/customers", token).Header().Get("Location") != "/password/set" || f.get(t, "/customers", google).Code != 200 {
		t.Fatal("method-specific must_change")
	}
	if err = f.auth.SetPassword(ctx, "staff", pw); err != nil {
		t.Fatal(err)
	}
	if f.post(t, "/akun/google/unlink", url.Values{"csrf": {csrf}}, token).Code != 303 {
		t.Fatal("unlink")
	}
	if f.get(t, "/akun", google).Code != 303 || f.get(t, "/akun", token).Code != 200 {
		t.Fatal("unlink sessions")
	}
	signGoogle(t, f, false)
	g.Sub = "different"
	signGoogle(t, f, false)
}

func TestGoogleReauthAndInvitation(t *testing.T) {
	f, g := loginFixture(t)
	seedAdmins(t, f)
	token := signGoogle(t, f, true)
	page := f.get(t, "/operators/reauth?action=add&label=new", token)
	assertPage(t, page, 200, "Konfirmasi dengan Google")
	csrf := csrfFrom(t, page.Body.String())
	data := url.Values{"csrf": {csrf}, "method": {"google"}, "action": {"add"}, "label": {"new"}, "invite": {"new@example.org"}}
	begin := func() string { return beginLogin(t, f, "/operators/reauth", token, data) }
	s := begin()
	g.Sub = "wrong"
	assertPage(t, callback(t, f, s, s), 401, "tidak punya akses")
	g.Sub = "subject"
	s = begin()
	w := callback(t, f, s, s)
	assertPage(t, w, 200, "/operators/add?")
	_, tail, ok := strings.Cut(html.UnescapeString(w.Body.String()), `href="/operators/add?`)
	if !ok {
		t.Fatal("no handoff")
	}
	query, _, _ := strings.Cut(tail, `"`)
	confirm := f.get(t, "/operators/add?"+query, token)
	assertPage(t, confirm, 200, `value="new@example.org"`)
	values, _ := url.ParseQuery(query)
	values.Set("email", "new@example.org")
	values.Set("csrf", csrfFrom(t, confirm.Body.String()))
	if f.post(t, "/operators/add", values, token).Code != 303 || f.post(t, "/operators/add", values, token).Code != 403 {
		t.Fatal("single use")
	}
	g.Email, g.Sub = "new@example.org", "new-sub"
	invited := signGoogle(t, f, true)
	cred, err := f.auth.SessionForToken(t.Context(), invited)
	if err != nil || cred.Label != "new" || cred.GoogleSub != g.Sub || cred.PasswordEnabled || cred.CanManage {
		t.Fatal("invite binding")
	}
	g.Sub = "wrong"
	signGoogle(t, f, false)
	s = begin()
	g.Email, g.Sub = "shop@example.org", "subject"
	if _, err = f.console.Attendance.RevokeUserAccess(t.Context(), "other", "person"); err != nil {
		t.Fatal(err)
	}
	assertPage(t, callback(t, f, s, s), 401, "tidak punya akses")
}

func TestGoogleUnknownAndMismatchedAttendance(t *testing.T) {
	f, g := loginFixture(t)
	signGoogle(t, f, false)
	if countRows(t, f, "SELECT count(*) FROM attendance_users") != 0 {
		t.Fatal("registered unknown user")
	}
	seedAdmins(t, f)
	if _, err := f.db.Exec("UPDATE attendance_users SET google_sub='bound' WHERE id='person'"); err != nil {
		t.Fatal(err)
	}
	signGoogle(t, f, false)
	g.Sub = "bound"
	g.EmailVerified = false
	signGoogle(t, f, false)
}

func TestManagerGoogleActionsRequireConfirmation(t *testing.T) {
	f, _ := loginFixture(t)
	seedAdmins(t, f)
	token := f.signIn(t)
	csrf := csrfFrom(t, f.get(t, "/akun", token).Body.String())
	signGoogle(t, f, true)
	ctx := t.Context()
	if err := f.auth.Remove(ctx, "shop@example.org"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, label, email string }{
		{"enable", "shop@example.org", ""},
		{"email", operatorLabel, "owner@example.org"},
	} {
		path := "/operators/" + tc.action
		form := url.Values{"action": {tc.action}, "label": {tc.label}, "csrf": {csrf}, "email": {tc.email}}
		if f.post(t, path, form, token).Code != 403 {
			t.Fatal("missing reauth accepted")
		}
		form.Set("password", f.password)
		form.Set("target", "https://example.org")
		w := f.post(t, "/operators/reauth", form, token)
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil || loc.IsAbs() || loc.Path != path {
			t.Fatal("untrusted redirect")
		}
		assertPage(t, f.get(t, loc.String(), token), 200, "Konfirmasi")
		form.Del("password")
		form.Del("csrf")
		form.Set("reauth", loc.Query().Get("reauth"))
		if f.post(t, path, form, token).Code != 403 {
			t.Fatal("missing CSRF accepted")
		}
		form.Set("csrf", csrf)
		if w = f.post(t, path, form, token); w.Code != 303 || w.Header().Get("Location") != "/operators?ok=1" {
			t.Fatal("action failed")
		}
	}
	signGoogle(t, f, true)
	c, err := f.auth.CredentialByLabel(ctx, operatorLabel)
	if err != nil || c.Email != "owner@example.org" {
		t.Fatal("manager email change failed")
	}
}

func TestGoogleLoginPresentation(t *testing.T) {
	for _, configured := range []bool{false, true} {
		f, _ := loginFixture(t)
		f.console.CallbackHost = "admin.example.org"
		if !configured {
			f.console.OAuth = nil
		}
		f.h = f.console.Handler()
		w := f.get(t, "/", "")
		body := w.Body.String()
		google, password := strings.Index(body, "Masuk dengan Google"), strings.Index(body, `action="/login"`)
		if password < 0 || (google >= 0) != configured || google >= password || strings.Contains(body, "callback") || strings.Contains(body, "<script") || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatal("unexpected public login presentation", configured)
		}
		manager, staff := f.signIn(t), signInNonManager(t, f)
		status := "belum aktif di server (alamat callback belum diatur)."
		if configured {
			status = "aktif · callback admin.example.org"
		}
		for _, path := range []string{"/akun", "/settings"} {
			assertPage(t, f.get(t, path, manager), 200, "Masuk dengan Google: "+status)
			if strings.Contains(f.get(t, path, staff).Body.String(), "Masuk dengan Google:") {
				t.Error(path, "leaks Google status")
			}
		}
	}
}
