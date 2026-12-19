package releases

import (
	"context"
	"crypto/ecdsa"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Poller struct {
	DB             *sql.DB
	Key, VendorKey *ecdsa.PublicKey
	Client         *http.Client
	BaseURL, Repo  string
	mu             sync.Mutex
}

func (p *Poller) Run(ctx context.Context, log *slog.Logger) {
	if p.Key == nil {
		return
	}
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := p.Refresh(ctx); err != nil {
				log.Warn("booth release poll", "err", err)
			}
		}
	}
}

func (p *Poller) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("github: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, ErrInvalid
	}
	return b, err
}

type entry struct {
	Tag    string `json:"tag_name"`
	Draft  bool
	Body   string
	Assets []struct {
		Name string
		URL  string `json:"browser_download_url"`
	}
}

func (p *Poller) Refresh(ctx context.Context) error {
	if p.Key == nil {
		return errors.New("release key missing")
	}
	if !p.mu.TryLock() {
		return errors.New("refresh in progress")
	}
	defer p.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	base := p.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	repo := p.Repo
	if repo == "" {
		repo = "yudhabhaktin/bykami"
	}
	var failures []error
	for page := 1; ; page++ {
		data, err := p.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=100&page=%d", base, repo, page), 16<<20)
		if err != nil {
			return err
		}
		var list []entry
		if err = json.Unmarshal(data, &list); err != nil {
			return err
		}
		for _, e := range list {
			v, ok := strings.CutPrefix(e.Tag, "booth-v")
			if !ok || !Version(v) || e.Draft {
				continue
			}
			if err := p.ingest(ctx, e, v); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", e.Tag, err))
			}
		}
		if len(list) < 100 {
			return errors.Join(failures...)
		}
	}
}

func (p *Poller) ingest(ctx context.Context, e entry, v string) error {
	var known bool
	if err := p.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM booth_releases WHERE version=?)", v).Scan(&known); err != nil || known {
		return err
	}
	assets := map[string]string{}
	for _, a := range e.Assets {
		if strings.HasPrefix(a.URL, "https://github.com/") || p.BaseURL != "" && strings.HasPrefix(a.URL, p.BaseURL+"/") {
			assets[a.Name] = a.URL
		}
	}
	stem := "bykami-booth-" + v
	zip := stem + "-win-x64.zip"
	if assets[zip] == "" || assets[stem+".manifest.json"] == "" || assets[stem+".manifest.sig"] == "" {
		return ErrInvalid
	}
	body, err := p.get(ctx, assets[stem+".manifest.json"], 1<<20)
	if err != nil {
		return err
	}
	raw, err := p.get(ctx, assets[stem+".manifest.sig"], 1024)
	if err != nil {
		return err
	}
	sig, err := Signature(raw)
	if err != nil {
		return err
	}
	m, err := verify(p.Key, body, sig)
	if err != nil || m.Type != "release" || m.Version != v || !Version(m.Min) || Below(v, m.Min) || len(m.Files) != 1 || m.Files[0].Name != zip || m.Files[0].Size <= 0 {
		return ErrInvalid
	}
	digest, err := hex.DecodeString(m.Files[0].SHA256)
	if err != nil || len(digest) != 32 {
		return ErrInvalid
	}
	_, err = p.DB.ExecContext(ctx, `INSERT INTO booth_releases(version,tag,manifest,signature,min_secure_version,notes,url) VALUES(?,?,?,?,?,?,?)`, v, e.Tag, body, sig, m.Min, e.Body, assets[zip])
	return err
}
