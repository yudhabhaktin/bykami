package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// Exercise the deployed mux and env wiring. Run with an empty environment
// apart from the test floor, so developer credentials never reach a worker.
func TestBoothBinary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TEST',0,0);
 INSERT INTO booths(id,name,outlet_id) VALUES('b','Test','o')`)
	if err != nil {
		t.Fatal(err)
	}
	f := booths.Fleet{DB: db}
	code, err := f.Code(t.Context(), "b", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bykami")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-db", path, "-addr", addr)
	cmd.Dir = dir
	cmd.Env = []string{"BOOTH_MIN_VERSION=1.0.0"}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	base := "http://" + addr
	for {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if ctx.Err() != nil {
			t.Fatal("API did not start", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	token := ""
	request := func(method, path, body string, want int) map[string]any {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, base+"/v1/booth/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = apiHost
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("Bykami-Booth-Component", "supervisor")
		r.Header.Set("Bykami-Booth-Version", "1.0.0")
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s status %d", path, resp.StatusCode)
		}
		var doc map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	enroll := request("POST", "enroll", `{"code":"`+code+`","machine":{"name":"test","windows_build":"11","fingerprint":"local"}}`, 200)
	token, _ = enroll["token"].(string)
	if token == "" {
		t.Fatal("missing token")
	}
	beat := request("POST", "heartbeat", `{"app":{"state":"idle"},"versions":{"app":"1.0.0"}}`, 200)
	config := request("GET", "config", "", 200)
	if beat["config_version"] != config["version"] || beat["min_version"] != "1.0.0" || config["version"] != float64(1) {
		t.Fatal("config mismatch")
	}
	request("GET", "frames", "", 200)
}
