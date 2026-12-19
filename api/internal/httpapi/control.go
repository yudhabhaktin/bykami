package httpapi

import (
	"archive/zip"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

func (a *API) controlResult(w http.ResponseWriter, body any, err error) {
	switch {
	case errors.Is(err, booths.ErrInvalid):
		a.fail(w, 400, "invalid booth payload")
	case errors.Is(err, sql.ErrNoRows):
		a.fail(w, 404, "not found")
	case err != nil:
		a.internal(w, "booth control", err)
	default:
		a.write(w, 200, body)
	}
}

func (a *API) enroll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Bykami-Server-Time", time.Now().UTC().Format(time.RFC3339))
	var in struct {
		Code    string
		Machine struct {
			Name         string `json:"name"`
			WindowsBuild string `json:"windows_build"`
			Fingerprint  string `json:"fingerprint"`
		}
	}
	if !a.decode(w, r, &in) {
		return
	}
	if len(in.Code) != 8 || in.Machine.Name == "" || in.Machine.Fingerprint == "" {
		a.fail(w, 400, "code and machine required")
		return
	}
	raw, _ := json.Marshal(in.Machine)
	b, token, err := a.fleet.Enroll(r.Context(), in.Code, raw)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, 410, "code expired or used")
		return
	}
	a.controlResult(w, booths.Document{"server_time": time.Now().UTC(), "booth_id": b.ID, "outlet": b.Outlet, "token": token}, err)
}

func (a *API) heartbeat(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if !a.decodeLimited(w, r, &raw, 1<<20) {
		return
	}
	out, err := a.fleet.Heartbeat(r.Context(), current(r).ID, raw)
	a.controlResult(w, out, err)
}

func (a *API) config(w http.ResponseWriter, r *http.Request) {
	tx, err := a.fleet.DB.BeginTx(r.Context(), nil)
	if err != nil {
		a.internal(w, "config", err)
		return
	}
	doc, _, err := booths.Resolve(r.Context(), tx, current(r).ID)
	tx.Rollback()
	if err != nil {
		a.controlResult(w, nil, err)
		return
	}
	tag := fmt.Sprintf(`"%d"`, doc["version"])
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(304)
		return
	}
	a.write(w, 200, doc)
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	var in struct{ Events []booths.Event }
	if !a.decodeLimited(w, r, &in, maxReport) {
		return
	}
	if in.Events == nil {
		a.fail(w, 400, "events required")
		return
	}
	out, err := a.fleet.Events(r.Context(), current(r).ID, in.Events)
	a.controlResult(w, out, err)
}

func (a *API) diagnostics(w http.ResponseWriter, r *http.Request) {
	const limit = 10 << 20
	r.Body = http.MaxBytesReader(w, r.Body, limit+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			a.fail(w, 413, "bundle too large")
		} else {
			a.fail(w, 400, "multipart required")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("bundle")
	if err != nil {
		a.fail(w, 400, "bundle required")
		return
	}
	defer file.Close()
	if header.Size > limit {
		a.fail(w, 413, "bundle too large")
		return
	}
	data, err := io.ReadAll(file)
	if err != nil || len(data) == 0 {
		a.fail(w, 400, "invalid bundle")
		return
	}
	cmd := r.PostFormValue("command_id")
	var saved string
	err = a.fleet.DB.QueryRowContext(r.Context(), `INSERT INTO booth_diagnostics(command_id,booth_id,blob)
 SELECT id,booth_id,? FROM booth_commands WHERE id=? AND booth_id=? AND kind='collect_diagnostics' AND delivered_at IS NOT NULL AND expires_at>unixepoch()
 ON CONFLICT(command_id) DO UPDATE SET command_id=excluded.command_id RETURNING command_id`, data, cmd, current(r).ID).Scan(&saved)
	a.controlResult(w, booths.Document{"command_id": saved, "server_time": time.Now().UTC()}, err)
}

func (a *API) stable(w http.ResponseWriter, r *http.Request) {
	rel, err := releases.Desired(r.Context(), a.fleet.DB, "")
	if err != nil {
		a.internal(w, "stable", err)
		return
	}
	if rel == nil {
		a.fail(w, 404, "no stable release")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Bykami-Server-Time", time.Now().UTC().Format(time.RFC3339))
	a.write(w, 200, rel)
}

func (a *API) vendor(w http.ResponseWriter, r *http.Request) {
	var manifest, sig, blob []byte
	err := a.fleet.DB.QueryRowContext(r.Context(), "SELECT manifest,signature,blob FROM booth_vendor_packs WHERE name=? AND version=?", r.PathValue("name"), r.PathValue("version")).Scan(&manifest, &sig, &blob)
	if err != nil {
		a.controlResult(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "private, no-store")
	z := zip.NewWriter(w)
	for name, data := range map[string][]byte{"manifest.json": manifest, "manifest.sig": []byte(base64.StdEncoding.EncodeToString(sig)), "pack.zip": blob} {
		dst, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err == nil {
			_, err = dst.Write(data)
		}
		if err != nil {
			a.log.Error("vendor download", "err", err)
			return
		}
	}
	if err = z.Close(); err != nil {
		a.log.Error("vendor download", "err", err)
	}
}
