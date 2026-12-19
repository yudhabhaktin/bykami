package booths

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWuzSession(t *testing.T) {
	ctx := t.Context()
	for _, s := range []*WuzAPI{nil, {}, NewWuzAPI("bad", "fixture", nil)} {
		if s.Configured() || s.Connect(ctx) == nil || s.Logout(ctx) == nil || s.SendText(ctx, "", "") == nil {
			t.Fatal("unconfigured")
		}
		if _, err := s.Status(ctx); err == nil {
			t.Fatal("status")
		}
		if _, err := s.QR(ctx); err == nil {
			t.Fatal("QR")
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /session/status", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"Connected":true,"LoggedIn":true,"JID":"demo"}}`)
	})
	mux.HandleFunc("GET /session/qr", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"qrcode":"data:image/png;base64,YQ=="}}`)
	})
	mux.HandleFunc("POST /session/connect", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Subscribe []string
			Immediate bool
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || !in.Immediate || strings.Join(in.Subscribe, ",") != "Message" || r.Header.Get("token") != "fixture" {
			t.Error("connect")
		}
	})
	mux.HandleFunc("POST /session/logout", func(w http.ResponseWriter, r *http.Request) { http.Error(w, r.Header.Get("token"), 503) })
	server := httptest.NewServer(mux)
	defer server.Close()
	s := NewWuzAPI(server.URL, "fixture", server.Client())
	if got, err := s.Status(ctx); err != nil || got != (SessionStatus{true, true, "demo"}) {
		t.Fatal(got, err)
	}
	if qr, err := s.QR(ctx); qr != "data:image/png;base64,YQ==" || err != nil {
		t.Fatal(qr, err)
	}
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx); err == nil || err.Error() != "HTTP 503" {
		t.Fatal("unsafe HTTP failure")
	}
	server.Close()
	if err := s.Connect(ctx); err == nil || err.Error() != "transport error" {
		t.Fatal("unsafe transport failure")
	}
}

func TestValidateTemplate(t *testing.T) {
	for _, body := range []string{" ", "hello", "{other} {link}", strings.Repeat("é", 995) + "{link}"} {
		if ValidateTemplate(body) == nil {
			t.Error("accepted invalid template")
		}
	}
	if err := ValidateTemplate(strings.Repeat("é", 994) + "{link}"); err != nil {
		t.Fatal(err)
	}
}
