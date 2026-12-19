package releases

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func sign(t *testing.T, key *ecdsa.PrivateKey, b []byte) []byte {
	t.Helper()
	d := sha256.Sum256(append([]byte(prefix), b...))
	r, s, err := ecdsa.Sign(rand.Reader, key, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
}

func TestIngestion(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	type artifact struct{ body, sig []byte }
	items := map[string]artifact{}
	var list []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/yudhabhaktin/bykami/releases" {
			json.NewEncoder(w).Encode(list)
			return
		}
		a := items[r.URL.Path[1:len(r.URL.Path)-1]]
		if strings.HasSuffix(r.URL.Path, "m") {
			w.Write(a.body)
		} else {
			fmt.Fprint(w, base64.StdEncoding.EncodeToString(a.sig))
		}
	}))
	defer server.Close()
	for i, mode := range []string{"wrong product", "wrong version", "tamper", "DER", "min", "type", "valid", "valid"} {
		v := fmt.Sprintf("1.0.%d", i)
		stem := "bykami-booth-" + v
		doc := map[string]any{"type": "release", "product": "bykami-booth", "version": v, "min_secure_version": "1.0.0", "files": []any{map[string]any{"name": stem + "-win-x64.zip", "sha256": strings.Repeat("0", 64), "size": 12}}}
		switch mode {
		case "wrong product":
			doc["product"] = "agent"
		case "wrong version":
			doc["version"] = "1.1.1"
		case "min":
			doc["min_secure_version"] = "1.2.0"
		case "type":
			doc["type"] = "vendor-pack"
		}
		body, _ := json.Marshal(doc)
		sig := sign(t, key, body)
		if mode == "tamper" {
			body = append(body, ' ')
		}
		if mode == "DER" {
			d := sha256.Sum256(append([]byte(prefix), body...))
			sig, err = ecdsa.SignASN1(rand.Reader, key, d[:])
			if err != nil {
				t.Fatal(err)
			}
		}
		items[v] = artifact{body, sig}
		var assets []map[string]string
		for ext, id := range map[string]string{".manifest.json": "m", ".manifest.sig": "s", "-win-x64.zip": "z"} {
			assets = append(assets, map[string]string{"name": stem + ext, "browser_download_url": server.URL + "/" + v + id})
		}
		list = append(list, map[string]any{"tag_name": "booth-v" + v, "assets": assets})
	}
	p := Poller{DB: db, Key: &key.PublicKey, BaseURL: server.URL, Client: server.Client()}
	if p.Refresh(ctx) == nil {
		t.Fatal("ignored invalid releases")
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM booth_releases").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if got, err := Desired(ctx, db, ""); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if err = p.Assign(ctx, "pilot", "1.0.6", "manager", false); err != nil {
		t.Fatal(err)
	}
	if err = p.Assign(ctx, "stable", "1.0.6", "manager", true); err == nil {
		t.Fatal("early promotion")
	}
	_, err = db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TT',0,0);
 INSERT INTO booths(id,name,outlet_id,channel) VALUES('b','Test','o','pilot');
 UPDATE booth_release_channels SET assigned_at=unixepoch()-260000;
 INSERT INTO booth_status(booth_id,pilot_since,heartbeat_at) VALUES('b',unixepoch()-259201,unixepoch())`)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Assign(ctx, "stable", "1.0.6", "manager", true); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE booths SET release_pin='1.0.7'"); err != nil {
		t.Fatal(err)
	}
	for id, v := range map[string]string{"": "1.0.6", "b": "1.0.7"} {
		got, err := Desired(ctx, db, id)
		if err != nil || got == nil || got.Version != v || string(got.Manifest) != string(items[v].body) {
			t.Fatal(got, err)
		}
	}
	vendor, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p.VendorKey = &vendor.PublicKey
	blob := []byte("vendor")
	body := fmt.Appendf(nil, `{"type":"vendor-pack","product":"bykami-booth","version":"1.0.0","name":"canon","sha256":"%x"}`, sha256.Sum256(blob))
	if p.Upload(ctx, "manager", body, sign(t, key, body), blob) == nil || p.Upload(ctx, "manager", body, sign(t, vendor, body), []byte("other")) == nil {
		t.Fatal("invalid vendor pack accepted")
	}
	if err = p.Upload(ctx, "manager", body, sign(t, vendor, body), blob); err != nil {
		t.Fatal(err)
	}
}
