package booths

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrExpired     = errors.New("gallery expired")
	ErrUnavailable = errors.New("service unavailable")
	ErrConflict    = errors.New("upload metadata mismatch")
	mediaID        = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)
	digest         = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Gallery struct {
	ID      string    `json:"gallery_id"`
	Token   string    `json:"token"`
	URL     string    `json:"url"`
	Expires time.Time `json:"expires_at"`
}

func (f *Fleet) galleryURL(token string) string {
	base := strings.TrimRight(f.GalleryBase, "/")
	if base == "" {
		base = "https://gallery.bykami.id"
	}
	return base + "/g/" + token
}

func (f *Fleet) Gallery(ctx context.Context, booth, session string) (Gallery, error) {
	var g Gallery
	if !mediaID.MatchString(session) {
		return g, ErrInvalid
	}
	var expiry int64
	err := f.DB.QueryRowContext(ctx, `INSERT INTO booth_galleries(id,token,booth_id,session_id) VALUES(?,?,?,?)
 ON CONFLICT(booth_id,session_id) DO UPDATE SET session_id=excluded.session_id
 RETURNING id,token,expires_at`, rand.Text(), rand.Text(), booth, session).Scan(&g.ID, &g.Token, &expiry)
	if err != nil {
		return g, err
	}
	if expiry <= time.Now().Unix() {
		return g, ErrExpired
	}
	g.Expires = time.Unix(expiry, 0).UTC()
	g.URL = f.galleryURL(g.Token)
	return g, nil
}

type Upload struct {
	Session string `json:"session_id"`
	Token   string `json:"gallery_token"`
	Photo   string `json:"photo_id"`
	Kind    string
	SHA256  string
	Bytes   int64
	MIME    string `json:"content_type"`
}

func (f *Fleet) Upload(ctx context.Context, booth string, in Upload) (Document, error) {
	if f.Store == nil {
		return nil, ErrUnavailable
	}
	in.SHA256 = strings.ToLower(in.SHA256)
	if (in.Session == "") == (in.Token == "") || !mediaID.MatchString(in.Photo) || !digest.MatchString(in.SHA256) || in.Bytes < 1 || in.Bytes > 16<<20 {
		return nil, ErrInvalid
	}
	ext := ".jpg"
	switch {
	case in.Kind == "photo" && in.MIME == "image/jpeg":
	case in.Kind == "clip" && in.MIME == "image/gif":
		ext = ".gif"
	default:
		return nil, ErrInvalid
	}
	var gallery, session, id string
	var expires int64
	err := f.DB.QueryRowContext(ctx, `SELECT id,session_id,expires_at FROM booth_galleries
 WHERE booth_id=? AND (session_id=? OR token=?)`, booth, in.Session, in.Token).Scan(&gallery, &session, &expires)
	if err != nil {
		return nil, err
	}
	if expires <= time.Now().Unix() {
		return nil, ErrExpired
	}
	key := "booth/" + booth + "/" + session + "/" + in.SHA256 + ext
	// A hash collision across sessions must never grant write access to another gallery.
	err = f.DB.QueryRowContext(ctx, `INSERT INTO booth_uploads(id,gallery_id,booth_id,session_id,photo_id,kind,sha256,content_type,bytes,object_key)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(booth_id,sha256) DO UPDATE SET sha256=excluded.sha256
 WHERE gallery_id=excluded.gallery_id AND bytes=excluded.bytes AND kind=excluded.kind RETURNING id`,
		rand.Text(), gallery, booth, session, in.Photo, in.Kind, in.SHA256, in.MIME, in.Bytes, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	url, ttl := f.Store.PutURL(key, in.MIME, in.Bytes, expires)
	if ttl <= 0 {
		return nil, ErrExpired
	}
	return Document{"upload_id": id, "put_url": url, "expires_in": ttl}, nil
}

func (f *Fleet) Complete(ctx context.Context, booth, id string) error {
	if f.Store == nil {
		return ErrUnavailable
	}
	var key, state string
	var size, expiry int64
	err := f.DB.QueryRowContext(ctx, `SELECT object_key,state,bytes,expires_at FROM booth_uploads u JOIN booth_galleries g ON g.id=u.gallery_id WHERE u.booth_id=? AND u.id=?`, booth, id).Scan(&key, &state, &size, &expiry)
	if err != nil {
		return err
	}
	if expiry <= time.Now().Unix() {
		return ErrExpired
	}
	if state == "complete" {
		return nil
	}
	actual, err := f.Store.Head(ctx, key)
	if err != nil {
		return ErrUnavailable
	}
	if actual != size {
		return ErrConflict
	}
	res, err := f.DB.ExecContext(ctx, `UPDATE booth_uploads SET state='complete',completed_at=coalesce(completed_at,unixepoch()) WHERE id=? AND unixepoch()<?`, id, expiry)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrExpired
		}
	}
	return err
}

type GalleryFile struct{ ID, Kind, MIME, Key string }

func (f *Fleet) Files(ctx context.Context, token, id string) ([]GalleryFile, error) {
	var gallery string
	var expires int64
	err := f.DB.QueryRowContext(ctx, "SELECT id,expires_at FROM booth_galleries WHERE token=?", token).Scan(&gallery, &expires)
	if err != nil {
		return nil, err
	}
	if expires <= time.Now().Unix() {
		return nil, ErrExpired
	}
	rows, err := f.DB.QueryContext(ctx, `SELECT id,kind,content_type,object_key FROM booth_uploads
 WHERE gallery_id=? AND state='complete' AND (?='' OR id=?) ORDER BY created_at,rowid`, gallery, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []GalleryFile
	for rows.Next() {
		var v GalleryFile
		if err := rows.Scan(&v.ID, &v.Kind, &v.MIME, &v.Key); err != nil {
			return nil, err
		}
		files = append(files, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(files) == 0 && id != "" {
		return nil, sql.ErrNoRows
	}
	if len(files) > 0 && f.Store == nil {
		return nil, ErrUnavailable
	}
	return files, nil
}
