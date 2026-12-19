package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/frames"
	"github.com/bhaktiyudha/bykami/api/internal/httpapi"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func TestNativeFleet(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TT',0,0);
 INSERT INTO booths(id,name,outlet_id) VALUES('b','Test','o')`)
	f := &booths.Fleet{DB: db, MinVersion: "1.0.0"}
	h := httpapi.New(httpapi.Config{Fleet: f, Booths: frames.NewBooths(db), Frames: frames.New(db), BoothToken: "old", Log: slog.Default()})
	version, token, etag, content := "0.9.0", "", "", "application/json"
	call := func(path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/v1/booth/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Bykami-Booth-Version", version)
		r.Header.Set("Bykami-Booth-Component", "supervisor")
		r.Header.Set("Content-Type", content)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d %s", path, w.Code, want, w.Body.String())
		}
		return w
	}
	mint := func() string {
		code, err := f.Code(ctx, "b", "op")
		if err != nil || len(code) != 8 {
			t.Fatal(code, err)
		}
		return fmt.Sprintf(`{"code":%q,"machine":{"name":"pc","windows_build":"11","fingerprint":"fp"}}`, code)
	}
	expired := mint()
	exec("UPDATE booth_enrollments SET expires_at=0")
	call("enroll", expired, 410)
	req := mint()
	var enrolled struct{ Token string }
	if err = json.Unmarshal(call("enroll", req, 200).Body.Bytes(), &enrolled); err != nil || enrolled.Token == "" {
		t.Fatal(err)
	}
	call("enroll", req, 410)
	token = "old"
	call("heartbeat", "{}", 401)
	call("vendor/a/1", "", 401)
	token = enrolled.Token
	call("vendor/a/1", "", 404)
	call("releases/stable", "", 404)
	if !strings.Contains(call("config", "", 426).Body.String(), "upgrade_required") {
		t.Fatal("floor")
	}
	if err = f.Queue(ctx, "b", "collect_diagnostics", "op", false, false); err != nil {
		t.Fatal(err)
	}
	var cmd string
	if err = db.QueryRow("SELECT id FROM booth_commands").Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("heartbeat", `{"app":{"state":"idle"},"inventory":["camera"]}`, 200).Body.String(), cmd) {
		t.Fatal("missing command")
	}
	if strings.Contains(call("heartbeat", `{"inventory":null}`, 200).Body.String(), cmd) {
		t.Fatal("repeated command")
	}
	call("heartbeat", fmt.Sprintf(`{"acks":[{"id":%q,"status":"done"}]}`, cmd), 200)
	var ok bool
	if err = db.QueryRow(`SELECT status='done' AND acked_at IS NOT NULL AND last_used_at IS NOT NULL AND last_seen_supervisor IS NOT NULL AND inventory='["camera"]' FROM booth_commands,booth_tokens,booth_status`).Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
	version = "1.2.3"
	call("frames", "", 200)
	call("templates", `{"outlet":"wrong"}`, 409)
	call("templates", `{"templates":[]}`, 200)
	etag = call("config", "", 200).Header().Get("ETag")
	call("config", "", 304)
	for scope, id := range map[string]string{"booth": "b", "outlet": "o"} {
		if err = f.Publish(ctx, scope, id, "op", booths.Document{"texts": booths.Document{scope: "yes"}}, false, false); err != nil {
			t.Fatal(err)
		}
	}
	w := call("config", "", 200)
	etag = w.Header().Get("ETag")
	if etag != `"3"` || !strings.Contains(w.Body.String(), `"booth":"yes","outlet":"yes","welcome"`) {
		t.Fatal(w.Body.String())
	}
	exec("UPDATE outlets SET name='Edited'")
	call("config", "", 200)
	events := `{"events":[{"id":"e","at":"2026-12-01T00:00:00Z","kind":"print.done","data":{"copies":2}}]}`
	for _, key := range []string{"accepted", "duplicates"} {
		if !strings.Contains(call("events", events, 200).Body.String(), `"`+key+`":["e"]`) {
			t.Fatal(key)
		}
	}
	call("events", strings.Replace(events, `"copies":2`, `"phone":"123"`, 1), 400)
	for size, status := range map[int]int{10<<20 + 1: 413, 12: 200} {
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		form.WriteField("command_id", cmd)
		file, err := form.CreateFormFile("bundle", "diag.zip")
		if err != nil {
			t.Fatal(err)
		}
		file.Write(make([]byte, size))
		form.Close()
		content = form.FormDataContentType()
		call("diagnostics", buf.String(), status)
	}
	exec("UPDATE booth_events SET received_at=0; UPDATE booth_diagnostics SET received_at=0")
	if err = f.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM booth_events) AND NOT EXISTS(SELECT 1 FROM booth_diagnostics)").Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
	if err = f.Revoke(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	call("config", "", 401)
}
