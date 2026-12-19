package admin

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Publishing is set once before serving requests. The zero value disables
// outbound requests. GitHubBase is injectable for local HTTP tests only.
type Publishing struct {
	Token, Repository, StudioURL, GitHubBase string
}

func (p Publishing) websiteRevision(ctx context.Context) int64 {
	if p.StudioURL == "" {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.StudioURL, "/")+"/catalog-version.txt", nil)
	if err != nil {
		return 0
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil || len(b) == 64 {
		return 0
	}
	version, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 63)
	if err != nil {
		return 0
	}
	return int64(version)
}

const (
	publishAccepted    = "Permintaan terbit dikirim. Website biasanya diperbarui dalam 5–10 menit."
	publishUnavailable = "Penerbitan langsung belum dikonfigurasi. Tunggu sinkronisasi otomatis (biasanya 5–10 menit) atau jalankan Deploy sites secara manual."
	publishFailed      = "Permintaan terbit gagal. Coba terbitkan ulang atau tunggu sinkronisasi otomatis (biasanya 5–10 menit)."
)

// Return only fixed notices. Neither GitHub responses nor transport errors
// may reach logs or redirect URLs.
func (p Publishing) dispatch(ctx context.Context) string {
	if p.Token == "" {
		return publishUnavailable
	}
	base := cmp.Or(p.GitHubBase, "https://api.github.com")
	repo := cmp.Or(p.Repository, "yudhabhaktin/bykami")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/repos/"+repo+"/actions/workflows/deploy.yml/dispatches", strings.NewReader(`{"ref":"main"}`))
	if err != nil {
		return publishFailed
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Token)
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return publishFailed
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return publishFailed
	}
	return publishAccepted
}

func (c *Console) masterPublish(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	msg := c.Publishing.dispatch(r.Context())
	if msg == publishAccepted {
		masterRedirectSection(w, r, msg, "", "", "paket-harga", "harga")
	} else {
		masterRedirectSection(w, r, "", msg, "", "paket-harga", "harga")
	}
}

func (c *Console) pricingSaved(w http.ResponseWriter, r *http.Request, serviceID, msg string) {
	notice := c.Publishing.dispatch(r.Context())
	masterRedirectSection(w, r, msg+" "+notice, "", serviceID, "pkg-"+serviceID, "harga")
}
