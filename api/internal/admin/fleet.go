package admin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
	"github.com/bhaktiyudha/bykami/api/internal/booths"
	"github.com/bhaktiyudha/bykami/api/internal/releases"
	"github.com/bhaktiyudha/bykami/api/internal/store"
	"github.com/google/uuid"
)

func (c *Console) ConfigureFleet(f *booths.Fleet, outlets *attendance.Service) {
	c.fleet = f
	c.outlets = outlets
}

func (c *Console) fleetRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /booth-install", c.staffOnly(c.installPage))
	m.HandleFunc("GET /booth-install/asset/{name}", c.staffOnly(c.installAsset))
	m.HandleFunc("POST /booth-install/code", c.managerOnly(c.fleetWrite))
	m.HandleFunc("GET /whatsapp", c.managerOnly(c.whatsappPage))
	m.HandleFunc("GET /whatsapp/pair", c.managerOnly(c.whatsappPair))
	for _, path := range []string{"connect", "logout", "template", "test"} {
		m.HandleFunc("POST /whatsapp/"+path, c.managerOnly(c.fleetWrite))
	}
	for _, path := range []string{"/booths", "/booths/{id}", "/booth-settings"} {
		m.HandleFunc("GET "+path, c.staffOnly(c.fleetPage))
	}
	for _, path := range []string{"/outlets", "/booth-releases", "/booth-vendor"} {
		m.HandleFunc("GET "+path, c.managerOnly(c.fleetPage))
	}
	m.HandleFunc("GET /booth-diagnostics/{id}", c.staffOnly(c.downloadDiagnostics))
	for _, path := range []string{"/booths", "/booths/{id}/enroll", "/booths/{id}/revoke", "/booths/{id}/outlet", "/booths/{id}/devices", "/booths/{id}/release", "/booth-releases/refresh", "/booth-releases/{v}/channel", "/booth-vendor", "/outlets", "/outlets/{id}", "/outlets/{id}/delete"} {
		m.HandleFunc("POST "+path, c.managerOnly(c.fleetWrite))
	}
	m.HandleFunc("POST /booths/{id}/commands", c.staffOnly(c.fleetWrite))
	m.HandleFunc("POST /booth-settings", c.staffOnly(c.fleetWrite))
}

func (c *Console) fleetError(w http.ResponseWriter, err error) {
	var ae *attendance.APIError
	switch {
	case errors.As(err, &ae):
		http.Error(w, ae.Message, ae.Status)
	case errors.Is(err, booths.ErrRole):
		http.Error(w, "Konfirmasi manajer diperlukan.", 403)
	case errors.Is(err, booths.ErrInvalid), errors.Is(err, booths.ErrConfig), errors.Is(err, releases.ErrInvalid):
		http.Error(w, "Periksa data dan tanda tangan berkas.", 400)
	case errors.Is(err, sql.ErrNoRows), store.IsConstraint(err):
		http.Error(w, "Data tidak tersedia, sudah digunakan, atau syarat belum terpenuhi.", 409)
	default:
		c.log.Error("console booth", "err", err)
		http.Error(w, "Terjadi kesalahan.", 500)
	}
}

func (c *Console) downloadDiagnostics(w http.ResponseWriter, r *http.Request, op string) {
	var blob []byte
	err := c.fleet.DB.QueryRowContext(r.Context(), "SELECT blob FROM booth_diagnostics WHERE command_id=? AND received_at>unixepoch()-2592000", r.PathValue("id")).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		c.fleetError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="diagnostics.zip"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err = w.Write(blob); err != nil {
		c.log.Error("diagnostics download", "err", err)
	}
}

// The password step only renders a confirmation form. Bind the single-use
// token to the session, action and exact scope/patch shown in that form.
func (c *Console) confirmed(w http.ResponseWriter, r *http.Request, op, action string) bool {
	scope, id, body := r.PostFormValue("scope"), r.PostFormValue("scope_id"), r.PostFormValue("body")
	fields, _ := json.Marshal([]string{csrfToken(r), r.URL.Path, scope, id, body})
	binding := fmt.Sprintf("fleet:%x:", sha256.Sum256(fields))
	if token := r.PostFormValue("reauth"); token != "" {
		if c.consumeFleetToken(r, binding) {
			return true
		}
		http.Error(w, "Konfirmasi kedaluwarsa.", 403)
		return false
	}
	ip := callerIP(r)
	locked, err := c.auth.IsLockedOut(r.Context(), ip)
	if err != nil {
		c.log.Error("admin: check lockout", "err", err)
	}
	if locked {
		http.Error(w, "Terlalu banyak percobaan kata sandi. Coba lagi dalam 15 menit.", 403)
		return false
	}
	cred, err := c.auth.VerifyByLabel(r.Context(), op, r.PostFormValue("password"))
	if err != nil || !cred.CanManage {
		if recordErr := c.auth.RecordAttempt(r.Context(), ip); recordErr != nil {
			c.log.Error("admin: record attempt", "err", recordErr)
		}
		http.Error(w, "Konfirmasi kata sandi diperlukan.", 403)
		return false
	}
	v := fleetView{Mode: "confirm", Scope: scope, ScopeID: id, Body: body}
	switch action {
	case "Simpan pesan WhatsApp":
		v.Preview = c.fleet.Preview(body)
	case "Putuskan tautan WhatsApp":
		var queued int
		if c.fleet != nil {
			_ = c.fleet.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM booth_deliveries WHERE state='queued'`).Scan(&queued)
		}
		v.Note = fmt.Sprintf("Perangkat bykami akan dihapus dari Perangkat tertaut di ponsel. Pengiriman galeri berhenti; %d pesan di antrean menunggu sampai nomor ditautkan lagi.", queued)
	}
	c.render(w, r, 200, "fleet.html", page{Operator: op, Title: "Konfirmasi", CSRF: csrfToken(r), CanManage: true, ReauthTarget: r.URL.Path, ReauthToken: c.mintFleetToken(sessionDigest(r), binding), ConfirmAction: action, Fleet: v})
	return false
}

func (c *Console) fleetWrite(w http.ResponseWriter, r *http.Request, op string) {
	if r.Pattern == "POST /booth-vendor" && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		r.Body = http.MaxBytesReader(w, r.Body, 66<<20)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "Berkas tidak valid atau terlalu besar.", 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Data tidak valid.", 400)
			return
		}
	}
	if !validCSRF(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	_, manager, _, _, _ := c.operator(r)
	ctx := r.Context()
	id := r.PathValue("id")
	f := r.PostFormValue
	back := "/booths/" + id
	var err error
	switch r.Pattern {
	case "POST /whatsapp/connect", "POST /whatsapp/logout", "POST /whatsapp/template", "POST /whatsapp/test":
		c.whatsappWrite(w, r, op)
		return
	case "POST /booth-install/code":
		if c.confirmed(w, r, op, "Buat kode dan perintah instalasi") {
			c.installPage(w, r, op)
		}
		return
	case "POST /booths":
		id = "bth_" + uuid.NewString()
		back = "/booths/" + id
		err = c.place(ctx, id, f("name"), f("outlet_id"), f("placement"), true)
	case "POST /booths/{id}/outlet":
		err = c.place(ctx, id, "", f("outlet_id"), f("placement"), false)
	case "POST /booths/{id}/enroll":
		if !c.confirmed(w, r, op, "Buat kode pendaftaran") {
			return
		}
		var code string
		code, err = c.fleet.Code(ctx, id, op)
		if err == nil {
			c.render(w, r, 200, "fleet.html", page{Operator: op, Title: "Kode pendaftaran", CanManage: true, Fleet: fleetView{Mode: "code", Code: code, ScopeID: id}})
			return
		}
	case "POST /booths/{id}/revoke":
		if !c.confirmed(w, r, op, "Cabut akses booth") {
			return
		}
		err = c.fleet.Revoke(ctx, id)
	case "POST /booths/{id}/commands":
		err = c.fleet.Queue(ctx, id, f("kind"), op, f("force") != "", manager)
	case "POST /booths/{id}/release":
		_, err = c.fleet.DB.ExecContext(ctx, `UPDATE booths SET channel=?,release_pin=nullif(?,'') WHERE id=? AND revoked_at IS NULL`, f("channel"), f("pin"), id)
	case "POST /booths/{id}/devices":
		var drivers map[string]any
		if json.Unmarshal([]byte(f("drivers")), &drivers) != nil || drivers == nil {
			err = booths.ErrConfig
			break
		}
		err = c.fleet.Publish(ctx, "booth", id, op, booths.Document{"desired_drivers": drivers}, manager, false)
	case "POST /booth-settings":
		var patch booths.Document
		if json.Unmarshal([]byte(f("body")), &patch) != nil {
			err = booths.ErrConfig
			break
		}
		_, prices := patch["catalog"]
		if prices {
			if !manager {
				err = booths.ErrRole
				break
			}
			if !c.confirmed(w, r, op, "Terbitkan katalog dan harga") {
				return
			}
		}
		err = c.fleet.Publish(ctx, f("scope"), f("scope_id"), op, patch, manager, prices)
		back = "/booth-settings?scope=" + url.QueryEscape(f("scope")) + "&scope_id=" + url.QueryEscape(f("scope_id"))
	case "POST /booth-releases/refresh":
		ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
		defer cancel()
		err = c.fleet.Releases.Refresh(ctx)
		back = "/booth-releases"
	case "POST /booth-releases/{v}/channel":
		err = c.fleet.Releases.Assign(ctx, f("channel"), r.PathValue("v"), op, f("clean") == "yes")
		back = "/booth-releases"
	case "POST /booth-vendor":
		if !c.confirmed(w, r, op, "Unggah paket vendor") {
			return
		}
		err = c.uploadVendor(r, op)
		back = "/booth-vendor"
	case "POST /outlets", "POST /outlets/{id}", "POST /outlets/{id}/delete":
		err = c.saveOutlet(r, id)
		back = "/outlets"
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		c.fleetError(w, err)
		return
	}
	c.redirect(w, r, back)
}

var outletSlug = regexp.MustCompile("^[a-z0-9][a-z0-9-]{1,31}$")

func (c *Console) place(ctx context.Context, id, name, outlet, placement string, create bool) error {
	// Check active status and slug compatibility in the assignment itself
	// so an attendance edit cannot race the validation.
	var res sql.Result
	var err error
	if create {
		res, err = c.fleet.DB.ExecContext(ctx, `INSERT INTO booths(id,name,outlet_id,placement)
 SELECT ?,?,id,? FROM outlets WHERE id=? AND is_active=1 AND lower(code) NOT GLOB '*[^a-z0-9-]*'`, id, strings.TrimSpace(name), placement, outlet)
	} else {
		res, err = c.fleet.DB.ExecContext(ctx, `UPDATE booths SET outlet_id=?,placement=? WHERE id=? AND revoked_at IS NULL AND EXISTS(
 SELECT 1 FROM outlets WHERE id=? AND is_active=1 AND lower(code) NOT GLOB '*[^a-z0-9-]*')`, outlet, placement, id, outlet)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return booths.ErrInvalid
	}
	return nil
}

func (c *Console) saveOutlet(r *http.Request, id string) error {
	ctx := r.Context()
	f := r.PostFormValue
	if r.Pattern == "POST /outlets/{id}/delete" {
		// Never cascade away staff assignments or multiple shifts.
		if f("confirm") != "yes" {
			return booths.ErrInvalid
		}
		res, err := c.fleet.DB.ExecContext(ctx, `DELETE FROM outlets WHERE id=?
 AND NOT EXISTS(SELECT 1 FROM attendance_outlet_assignments WHERE outlet_id=outlets.id)
 AND NOT EXISTS(SELECT 1 FROM attendance_shift_staff a JOIN attendance_shifts s ON a.shift_id=s.id WHERE s.outlet_id=outlets.id)
 AND (SELECT count(*) FROM attendance_shifts WHERE outlet_id=outlets.id)<=1`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	}
	code, name, address, zone, active := strings.ToLower(f("code")), f("name"), f("address"), f("timezone"), f("active") == "yes"
	lat, e1 := strconv.ParseFloat(f("latitude"), 64)
	lon, e2 := strconv.ParseFloat(f("longitude"), 64)
	if e1 != nil || e2 != nil || !outletSlug.MatchString(code) || zone == "" {
		return booths.ErrInvalid
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return booths.ErrInvalid
	}
	in := attendance.OutletInput{Code: &code, Name: &name, Address: &address, Timezone: &zone, Latitude: &lat, Longitude: &lon, IsActive: &active}
	// Console operators have no attendance_users id. The service accepts a
	// null audit actor and maintains the default shift and attendance settings.
	if id == "" {
		_, err := c.outlets.CreateOutlet(ctx, "", in)
		return err
	}
	_, err := c.outlets.UpdateOutlet(ctx, "", id, in)
	return err
}

func (c *Console) uploadVendor(r *http.Request, op string) error {
	read := func(name string, max int64) ([]byte, error) {
		file, h, err := r.FormFile(name)
		if err != nil {
			return nil, booths.ErrInvalid
		}
		defer file.Close()
		if h.Size > max {
			return nil, booths.ErrInvalid
		}
		return io.ReadAll(file)
	}
	manifest, err := read("manifest", 1<<20)
	if err != nil {
		return err
	}
	sig, err := read("signature", 1024)
	if err != nil {
		return err
	}
	blob, err := read("pack", 64<<20)
	if err != nil {
		return err
	}
	return c.fleet.Releases.Upload(r.Context(), op, manifest, sig, blob)
}
