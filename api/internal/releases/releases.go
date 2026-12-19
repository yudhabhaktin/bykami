// Package releases verifies immutable booth artifacts before making them selectable.
package releases

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

const prefix = "bykami-booth-manifest-v1\n"

var ErrInvalid = errors.New("invalid signed artifact")
var slug = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,63}$")

func Version(v string) bool {
	return strings.Count(strings.SplitN(strings.SplitN(v, "+", 2)[0], "-", 2)[0], ".") == 2 && semver.IsValid("v"+v)
}
func Below(v, min string) bool {
	return min != "" && (!Version(v) || semver.Compare("v"+v, "v"+min) < 0)
}

func PublicKey(s string) (*ecdsa.PublicKey, error) {
	if s == "" {
		return nil, nil
	}
	block, _ := pem.Decode([]byte(s))
	if block != nil {
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if k, ok := key.(*ecdsa.PublicKey); err == nil && ok && k.Curve == elliptic.P256() {
			return k, nil
		}
	}
	return nil, errors.New("expected P-256 PUBLIC KEY PEM")
}

type manifest struct {
	Type, Product, Version, Name, SHA256 string
	Min                                  string `json:"min_secure_version"`
	Files                                []struct {
		Name, SHA256 string
		Size         int64
	}
	Urgent bool
}

func verify(key *ecdsa.PublicKey, body, sig []byte) (manifest, error) {
	var m manifest
	sum := sha256.Sum256(append([]byte(prefix), body...))
	if key == nil || len(sig) != 64 || !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) ||
		json.Unmarshal(body, &m) != nil || m.Product != "bykami-booth" || !Version(m.Version) {
		return m, ErrInvalid
	}
	return m, nil
}

func Signature(b []byte) ([]byte, error) {
	if len(b) == 64 {
		return b, nil
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(sig) != 64 {
		return nil, ErrInvalid
	}
	return sig, nil
}

func (p *Poller) Upload(ctx context.Context, op string, body, signature, blob []byte) error {
	sig, err := Signature(signature)
	if err != nil {
		return err
	}
	m, err := verify(p.VendorKey, body, sig)
	sum := fmt.Sprintf("%x", sha256.Sum256(blob))
	if err != nil || m.Type != "vendor-pack" || !slug.MatchString(m.Name) || m.SHA256 != sum || len(blob) == 0 {
		return ErrInvalid
	}
	_, err = p.DB.ExecContext(ctx, `INSERT INTO booth_vendor_packs(name,version,sha256,manifest,signature,blob,uploaded_by) VALUES(?,?,?,?,?,?,?)`, m.Name, m.Version, sum, body, sig, blob, op)
	return err
}

type Release struct {
	Version   string   `json:"version"`
	Manifest  []byte   `json:"manifest_b64"`
	Signature []byte   `json:"signature_b64"`
	URLs      []string `json:"urls"`
	Urgent    bool     `json:"urgent"`
}

type Queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Desired uses stable for the public installer (empty booth id).
func Desired(ctx context.Context, q Queryer, id string) (*Release, error) {
	var r Release
	var url string
	err := q.QueryRowContext(ctx, `SELECT version,manifest,signature,url,coalesce(json_extract(cast(manifest as text),'$.urgent'),0)
 FROM booth_releases WHERE version=CASE WHEN ?='' THEN (SELECT version FROM booth_release_channels WHERE channel='stable')
 ELSE (SELECT coalesce(b.release_pin,c.version) FROM booths b LEFT JOIN booth_release_channels c ON c.channel=b.channel WHERE b.id=?) END`, id, id).Scan(&r.Version, &r.Manifest, &r.Signature, &url, &r.Urgent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	r.URLs = []string{url}
	return &r, err
}

// Assign requires a live pilot on the same build and human confirmation of
// clean operation. A repeated assignment must not restart the observation.
func (p *Poller) Assign(ctx context.Context, channel, v, op string, clean bool) error {
	res, err := p.DB.ExecContext(ctx, `INSERT INTO booth_release_channels(channel,version,assigned_by)
 SELECT ?,?,? WHERE ?='pilot' OR (?='stable' AND ? AND EXISTS(
 SELECT 1 FROM booth_status s JOIN booths b ON b.id=s.booth_id JOIN booth_release_channels c ON c.channel=b.channel
 WHERE b.channel='pilot' AND b.revoked_at IS NULL AND b.release_pin IS NULL AND c.version=?
 AND s.pilot_since>=c.assigned_at AND s.pilot_since<=unixepoch()-259200 AND s.heartbeat_at>unixepoch()-90))
 ON CONFLICT(channel) DO UPDATE SET version=excluded.version,assigned_by=excluded.assigned_by,assigned_at=unixepoch()
 WHERE version<>excluded.version`, channel, v, op, channel, channel, clean, v)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
