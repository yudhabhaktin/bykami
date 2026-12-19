package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/httpapi"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

type fakeStore struct {
	key   string
	size  int64
	heads int
}

func (s *fakeStore) PutURL(key, mime string, size, expiry int64) (string, int64) {
	s.key = key
	return "https://example.invalid/" + key, 60
}
func (s *fakeStore) Head(_ context.Context, key string) (int64, error) {
	s.heads++
	if key != s.key || s.size == 0 {
		return 0, io.EOF
	}
	return s.size, nil
}
func (s *fakeStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	if key != s.key {
		return nil, io.EOF
	}
	return io.NopCloser(strings.NewReader("gif")), nil
}

type mediaAPI struct {
	*booths.Fleet
	h     http.Handler
	token string
	t     *testing.T
}

func newMedia(t *testing.T) *mediaAPI {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TT',0,0);
 INSERT INTO booths(id,name,outlet_id) VALUES('secretbooth','Test','o'),('other','Other','o')`)
	if err != nil {
		t.Fatal(err)
	}
	f := &booths.Fleet{DB: db}
	m := &mediaAPI{f, httpapi.New(httpapi.Config{Fleet: f, Log: slog.Default()}), "", t}
	m.login("secretbooth")
	return m
}
func (m *mediaAPI) login(id string) {
	code, err := m.Code(m.t.Context(), id, "op")
	if err != nil {
		m.t.Fatal(err)
	}
	_, m.token, err = m.Enroll(m.t.Context(), code, json.RawMessage("{}"))
	if err != nil {
		m.t.Fatal(err)
	}
}
func (m *mediaAPI) call(path, body string, want int) string {
	m.t.Helper()
	method := "GET"
	if !strings.HasPrefix(path, "/g/") {
		method = "POST"
		path = "/v1/booth/" + path
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Authorization", "Bearer "+m.token)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Bykami-Booth-Version", "1.0.0")
	r.Header.Set("Bykami-Booth-Component", "app")
	w := httptest.NewRecorder()
	m.h.ServeHTTP(w, r)
	if w.Code != want {
		m.t.Fatalf("%s: got %d want %d %s", path, w.Code, want, w.Body)
	}
	return w.Body.String()
}
func field(t *testing.T, body, name string) string {
	var fields map[string]any
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	s, _ := fields[name].(string)
	if s == "" {
		t.Fatal(body, name)
	}
	return s
}
func TestMedia(t *testing.T) {
	m := newMedia(t)
	session := `{"session_id":"session1"}`
	g := m.call("galleries", session, 200)
	token := field(t, g, "token")
	path := "/g/" + token
	if g != m.call("galleries", session, 200) || field(t, g, "url") != "https://gallery.bykami.id"+path {
		t.Fatal(g)
	}
	m.call("/g/unknown", "", 404)
	sum := strings.Repeat("a", 64)
	input := fmt.Sprintf(`{"gallery_token":%q,"photo_id":"p","kind":"clip","sha256":%q,"bytes":3,"content_type":"image/gif"}`, token, sum)
	m.call("uploads", input, 503)
	s := &fakeStore{}
	m.Store = s
	for _, bad := range []string{strings.Replace(input, "clip", "photo", 1), strings.Replace(input, sum, "x", 1), strings.Replace(input, ":3", ":16777217", 1), strings.Replace(input, "clip", "other", 1)} {
		m.call("uploads", bad, 400)
	}
	id := field(t, m.call("uploads", input, 200), "upload_id")
	bySession := strings.Replace(input, `"gallery_token":"`+token+`"`, `"session_id":"session1"`, 1)
	if field(t, m.call("uploads", bySession, 200), "upload_id") != id || s.key != "booth/secretbooth/session1/"+sum+".gif" {
		t.Fatal(s.key)
	}
	file := path + "/files/" + id
	m.call(file, "", 404)
	complete := "uploads/" + id + "/complete"
	m.call(complete, "", 503)
	s.size = 2
	m.call(complete, "", 409)
	s.size = 3
	m.call(complete, "", 200)
	m.call(complete, "", 200)
	m.token = ""
	m.call("uploads", input, 401)
	page := m.call(path, "", 200)
	if s.heads != 3 || !strings.Contains(page, file) || strings.Contains(page, "secretbooth") || strings.Contains(page, "session1") || m.call(file, "", 200) != "gif" {
		t.Fatal(page)
	}
	m.login("secretbooth")
	other := field(t, m.call("galleries", `{"session_id":"two"}`, 200), "token")
	m.call("/g/"+other+"/files/"+id, "", 404)
	m.call("uploads", strings.Replace(input, token, other, 1), 409)
	photo := strings.NewReplacer("clip", "photo", "image/gif", "image/jpeg", sum, strings.Repeat("b", 64)).Replace(input)
	m.call("uploads", photo, 200)
	m.login("other")
	m.call("uploads", input, 404)
	m.call(complete, "", 404)
	m.login("secretbooth")
	m.Store = nil
	m.call(file, "", 503)
	m.Store = s
	if _, err := m.DB.Exec("UPDATE booth_galleries SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	m.call(path, "", 410)
	m.call(file, "", 410)
	m.call(complete, "", 410)
	m.call("uploads", input, 410)
	m.call("galleries", session, 410)
}
