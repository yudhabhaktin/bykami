package httpapi

import (
	"errors"
	"html/template"
	"io"
	"net/http"

	"github.com/bhaktiyudha/bykami/api/internal/booths"
)

func (a *API) mediaResult(w http.ResponseWriter, out any, err error) {
	switch {
	case errors.Is(err, booths.ErrExpired):
		a.fail(w, 410, "gallery expired")
	case errors.Is(err, booths.ErrConflict):
		a.fail(w, 409, "upload metadata mismatch")
	case errors.Is(err, booths.ErrUnavailable):
		a.fail(w, 503, "service unavailable")
	default:
		a.controlResult(w, out, err)
	}
}

func (a *API) gallery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session_id"`
	}
	if !a.decode(w, r, &in) {
		return
	}
	g, err := a.fleet.Gallery(r.Context(), current(r).ID, in.Session)
	a.mediaResult(w, g, err)
}
func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	var in booths.Upload
	if !a.decode(w, r, &in) {
		return
	}
	out, err := a.fleet.Upload(r.Context(), current(r).ID, in)
	a.mediaResult(w, out, err)
}
func (a *API) completeUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := a.fleet.Complete(r.Context(), current(r).ID, id)
	a.mediaResult(w, booths.Document{"upload_id": id, "state": "complete"}, err)
}

var galleryPage = template.Must(template.New("gallery").Parse(`<!doctype html>
<html lang="id"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Galeri kamu · bykami</title>
<style>
body{margin:0 auto;padding:2rem 6%;max-width:48rem;background:#faf8f3;color:#28251f;font:1rem/1.5 system-ui}
strong{letter-spacing:-.06em;font-size:1.4rem}h1{margin:2rem 0 0;font:2.4rem Georgia,serif}
main{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,15rem),1fr));gap:1.25rem;margin-top:2rem}
a{display:block;text-align:center;color:inherit;background:white;border-radius:1rem;overflow:hidden;padding-bottom:1rem}
img{display:block;width:100%;height:18rem;object-fit:contain;background:#eeeae2;margin-bottom:1rem}
</style>
<strong>bykami</strong><h1>Galeri kamu</h1><p>Galeri tersedia selama 30 hari sejak dibuat.</p>
<main>{{range .}}{{$label := "foto"}}{{if eq .Kind "clip"}}{{$label = "klip"}}{{end}}
<a download href="{{.Path}}"><img loading="lazy" src="{{.Path}}" alt="Pratinjau {{$label}}">Unduh {{$label}}</a>
{{else}}<p>Foto sedang diunggah. Muat ulang halaman ini sebentar lagi.</p>{{end}}</main></html>`))

func (a *API) publicGallery(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	id := r.PathValue("id")
	files, err := a.fleet.Files(r.Context(), r.PathValue("token"), id)
	if err != nil {
		a.mediaResult(w, nil, err)
		return
	}
	if id == "" {
		type preview struct{ Kind, Path string }
		var list []preview
		for _, file := range files {
			list = append(list, preview{file.Kind, r.URL.Path + "/files/" + file.ID})
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		if err := galleryPage.Execute(w, list); err != nil {
			a.log.Error("gallery render failed")
		}
		return
	}
	file := files[0]
	body, err := a.fleet.Store.Open(r.Context(), file.Key)
	if err != nil {
		a.mediaResult(w, nil, booths.ErrUnavailable)
		return
	}
	defer body.Close()
	h.Set("Content-Type", file.MIME)
	name := "foto.jpg"
	if file.Kind == "clip" {
		name = "klip.gif"
	}
	h.Set("Content-Disposition", "inline; filename="+name)
	if _, err := io.Copy(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (a *API) delivery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session_id"`
		Phone   string
		Consent string `json:"consent_version"`
	}
	if !a.decode(w, r, &in) {
		return
	}
	out, err := a.fleet.QueueDelivery(r.Context(), current(r).ID, in.Session, in.Phone, in.Consent)
	a.mediaResult(w, out, err)
}
