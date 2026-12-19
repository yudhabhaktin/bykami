package admin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// Master data: the dropdown choices whose values belong to the studio, not to
// code. Backgrounds are the first (and for now only) section: one catalogue of
// walls, and the ordered picker options for each bookable package.
//
// No JavaScript. Every action is a normal POST that renumbers inside one
// transaction and redirects back to the package card's anchor, so the operator
// lands on the row they just changed.

type backdropOptionView struct {
	ID     string
	Name   string
	Active bool
}

type backdropPackageView struct {
	ID        string
	Name      string
	Backdrops []backdropOptionView
	Addable   []backdropOptionView
	AtLimit   bool
}

type backdropGroupView struct {
	ID       string
	Title    string
	Packages []backdropPackageView
	ReadOnly bool
}

func (c *Console) masterData(w http.ResponseWriter, r *http.Request, op string) {
	_, canManage, _, _, _ := c.operator(r)
	p := page{
		Title:     "Master data",
		Operator:  op,
		CanManage: canManage,
		CSRF:      csrfToken(r),
	}
	okMsg, errMsg, pkg := r.URL.Query().Get("ok"), r.URL.Query().Get("err"), r.URL.Query().Get("pkg")
	p.NoticeSection = r.URL.Query().Get("sec")
	if pkg != "" {
		p.PkgTarget = pkg
		p.PackageNotice = okMsg
		p.PackageError = errMsg
	} else {
		p.Notice = okMsg
		p.Error = errMsg
	}

	if !c.fillMasterData(r, op, &p) {
		c.render(w, r, http.StatusInternalServerError, "masterdata.html", p)
		return
	}
	if r.URL.Query().Get("confirm") == "nonaktif" {
		id := r.URL.Query().Get("id")
		for _, b := range p.BackdropCatalog {
			if b.ID == id && b.Active {
				p.ConfirmBackdropID = id
				p.ConfirmBackdropName = b.Name
				p.ConfirmBackdropPackages = b.PackageCount
				break
			}
		}
	}

	c.render(w, r, http.StatusOK, "masterdata.html", p)
}

// fillMasterData loads both master-data sections into p. It returns false when
// either read failed and p.Error has been set for the caller to render.
func (c *Console) fillMasterData(r *http.Request, op string, p *page) bool {
	master, err := c.booking.BackdropMaster(r.Context())
	if err != nil {
		c.log.Error("admin: master data backdrops", "err", err)
		p.Error = "Gagal memuat data background."
		return false
	}
	p.BackdropCatalog = master.Backdrops

	groups := []backdropGroupView{
		{ID: "self-photo", Title: "Self photo"},
		{ID: "pas-foto", Title: "Pas Foto"},
		{ID: "motif", Title: "Motif"},
		{ID: "photobox", Title: "Photobox", ReadOnly: true},
	}
	groupIdx := map[string]int{}
	for i, g := range groups {
		groupIdx[g.ID] = i
	}
	for _, pkgCfg := range master.Packages {
		groupID := ""
		switch {
		case pkgCfg.ServiceLine == "photobox":
			groupID = "photobox"
		case pkgCfg.ServiceLine == "pas-foto":
			groupID = "pas-foto"
		case pkgCfg.ServiceLine == "self-photo" && strings.HasPrefix(pkgCfg.ID, "motif-"):
			groupID = "motif"
		case pkgCfg.ServiceLine == "self-photo":
			groupID = "self-photo"
		default:
			continue
		}
		gi, ok := groupIdx[groupID]
		if !ok {
			continue
		}
		view := backdropPackageView{ID: pkgCfg.ID, Name: pkgCfg.Name}
		assigned := map[string]bool{}
		for _, b := range pkgCfg.Backdrops {
			view.Backdrops = append(view.Backdrops, backdropOptionView{ID: b.ID, Name: b.Name, Active: b.Active})
			assigned[b.ID] = true
		}
		if len(view.Backdrops) >= 12 {
			view.AtLimit = true
		}
		if !groups[gi].ReadOnly && !view.AtLimit {
			for _, b := range master.Backdrops {
				if b.Active && !assigned[b.ID] {
					view.Addable = append(view.Addable, backdropOptionView{ID: b.ID, Name: b.Name, Active: true})
				}
			}
		}
		groups[gi].Packages = append(groups[gi].Packages, view)
	}
	p.BackdropGroups = groups

	pricing, err := c.booking.PricingMaster(r.Context())
	if err != nil {
		c.log.Error("admin: master data pricing", "err", err)
		p.Error = "Gagal memuat data paket dan harga."
		return false
	}
	p.PricingRevision = pricing.Revision
	p.WebsiteRevision = c.Publishing.websiteRevision(r.Context())
	p.DirectPublish = c.Publishing.Token != ""
	p.PricingGroups = buildPricingGroups(pricing)
	for _, g := range p.PricingGroups {
		for _, pkg := range g.Packages {
			p.PricingHasCatalog = true
			if pkg.IsUnverified {
				p.PricingUnverified++
			}
		}
	}
	return true
}

func masterRedirect(w http.ResponseWriter, r *http.Request, okMsg, errMsg, pkg, anchor string) {
	masterRedirectSection(w, r, okMsg, errMsg, pkg, anchor, "")
}

func masterRedirectSection(w http.ResponseWriter, r *http.Request, okMsg, errMsg, pkg, anchor, section string) {
	q := url.Values{}
	if errMsg != "" {
		q.Set("err", errMsg)
	} else if okMsg != "" {
		q.Set("ok", okMsg)
	}
	if pkg != "" {
		q.Set("pkg", pkg)
	}
	if section != "" {
		q.Set("sec", section)
	}
	loc := "/master-data"
	if enc := q.Encode(); enc != "" {
		loc += "?" + enc
	}
	if anchor != "" {
		loc += "#" + anchor
	}
	http.Redirect(w, r, loc, http.StatusSeeOther)
}

func (c *Console) masterBackdropAdd(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	added, err := c.booking.AddBackdrop(r.Context(), r.FormValue("name"))
	if err != nil {
		masterRedirect(w, r, "", backdropErrorMessage(err), "", "katalog")
		return
	}
	c.log.Info("admin: backdrop added", "operator", op, "backdrop", added.ID, "name", added.Name)
	masterRedirect(w, r, fmt.Sprintf("%s ditambahkan.", added.Name), "", "", "katalog")
}

func (c *Console) masterBackdropRename(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	name := strings.TrimSpace(r.FormValue("name"))
	if err := c.booking.RenameBackdrop(r.Context(), id, name); err != nil {
		masterRedirect(w, r, "", backdropErrorMessage(err), "", "bd-"+url.PathEscape(id))
		return
	}
	c.log.Info("admin: backdrop renamed", "operator", op, "backdrop", id, "name", name)
	masterRedirect(w, r, "Nama background disimpan.", "", "", "bd-"+url.PathEscape(id))
}

func (c *Console) masterBackdropActive(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	active := r.FormValue("active") == "1"
	master, err := c.booking.BackdropMaster(r.Context())
	if err != nil {
		c.log.Error("admin: backdrop active lookup", "err", err)
		masterRedirect(w, r, "", "Gagal menyimpan background.", "", "katalog")
		return
	}
	var name string
	var packageCount int
	found := false
	for _, b := range master.Backdrops {
		if b.ID == id {
			name, packageCount, found = b.Name, b.PackageCount, true
			break
		}
	}
	if !found {
		masterRedirect(w, r, "", "Background tidak ditemukan.", "", "katalog")
		return
	}
	if !active && packageCount > 0 && r.FormValue("confirm") != "1" {
		http.Redirect(w, r, "/master-data?confirm=nonaktif&id="+url.QueryEscape(id)+"#bd-"+url.PathEscape(id), http.StatusSeeOther)
		return
	}
	if err := c.booking.SetBackdropActive(r.Context(), id, active); err != nil {
		masterRedirect(w, r, "", backdropErrorMessage(err), "", "bd-"+url.PathEscape(id))
		return
	}
	c.log.Info("admin: backdrop active set", "operator", op, "backdrop", id, "active", active)
	if active {
		masterRedirect(w, r, fmt.Sprintf("%s diaktifkan.", name), "", "", "bd-"+url.PathEscape(id))
		return
	}
	masterRedirect(w, r, fmt.Sprintf("%s dinonaktifkan.", name), "", "", "bd-"+url.PathEscape(id))
}

func (c *Console) masterPackageBackdropAdd(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	serviceID := r.PathValue("service")
	backdropID := r.FormValue("backdrop_id")
	if err := c.booking.AddPackageBackdrop(r.Context(), serviceID, backdropID); err != nil {
		masterRedirect(w, r, "", backdropErrorMessage(err), serviceID, "pkg-"+url.PathEscape(serviceID))
		return
	}
	master, err := c.booking.BackdropMaster(r.Context())
	msg := "Background ditambahkan."
	if err == nil {
		if pkgName, bdName := namesFor(master, serviceID, backdropID); pkgName != "" && bdName != "" {
			msg = fmt.Sprintf("%s ditambahkan ke %s.", bdName, pkgName)
		}
	}
	c.log.Info("admin: package backdrop added", "operator", op, "service", serviceID, "backdrop", backdropID)
	masterRedirect(w, r, msg, "", serviceID, "pkg-"+url.PathEscape(serviceID))
}

func (c *Console) masterPackageBackdropRemove(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	serviceID := r.PathValue("service")
	backdropID := r.PathValue("backdrop")
	if err := c.booking.RemovePackageBackdrop(r.Context(), serviceID, backdropID); err != nil {
		masterRedirect(w, r, "", backdropErrorMessage(err), serviceID, "pkg-"+url.PathEscape(serviceID))
		return
	}
	master, err := c.booking.BackdropMaster(r.Context())
	msg := "Background dihapus dari paket."
	if err == nil {
		if pkgName, bdName := namesFor(master, serviceID, backdropID); pkgName != "" && bdName != "" {
			msg = fmt.Sprintf("%s dihapus dari %s.", bdName, pkgName)
		}
	}
	c.log.Info("admin: package backdrop removed", "operator", op, "service", serviceID, "backdrop", backdropID)
	masterRedirect(w, r, msg, "", serviceID, "pkg-"+url.PathEscape(serviceID))
}

func (c *Console) masterPackageBackdropMove(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	serviceID := r.PathValue("service")
	backdropID := r.PathValue("backdrop")
	up := r.FormValue("dir") == "up"
	err := c.booking.MovePackageBackdrop(r.Context(), serviceID, backdropID, up)
	if err != nil {
		if errors.Is(err, booking.ErrPackageBackdropEdge) {
			msg := "Pilihan sudah di urutan paling bawah."
			if up {
				msg = "Pilihan sudah di urutan paling atas."
			}
			masterRedirect(w, r, "", msg, serviceID, "pkg-"+url.PathEscape(serviceID))
			return
		}
		masterRedirect(w, r, "", backdropErrorMessage(err), serviceID, "pkg-"+url.PathEscape(serviceID))
		return
	}
	master, err := c.booking.BackdropMaster(r.Context())
	msg := "Urutan disimpan."
	if err == nil {
		if pkgName, _ := namesFor(master, serviceID, backdropID); pkgName != "" {
			msg = fmt.Sprintf("Urutan %s disimpan.", pkgName)
		}
	}
	c.log.Info("admin: package backdrop moved", "operator", op, "service", serviceID, "backdrop", backdropID, "up", up)
	masterRedirect(w, r, msg, "", serviceID, "pkg-"+url.PathEscape(serviceID))
}

func namesFor(master booking.BackdropMaster, serviceID, backdropID string) (string, string) {
	pkgName, bdName := "", ""
	for _, p := range master.Packages {
		if p.ID == serviceID {
			pkgName = p.Name
			for _, b := range p.Backdrops {
				if b.ID == backdropID {
					bdName = b.Name
				}
			}
		}
	}
	if bdName == "" {
		for _, b := range master.Backdrops {
			if b.ID == backdropID {
				bdName = b.Name
			}
		}
	}
	return pkgName, bdName
}

func backdropErrorMessage(err error) string {
	var conflict *booking.BackdropNameConflictError
	switch {
	case errors.As(err, &conflict):
		if !conflict.Active {
			return fmt.Sprintf("Nama sudah dipakai oleh %q (nonaktif) — aktifkan saja.", conflict.Name)
		}
		return "Nama background sudah dipakai."
	case errors.Is(err, booking.ErrBackdropNameRequired):
		return "Nama wajib diisi."
	case errors.Is(err, booking.ErrBackdropNameTooLong):
		return "Nama background maksimal 40 karakter."
	case errors.Is(err, booking.ErrBackdropNotFound):
		return "Background tidak ditemukan."
	case errors.Is(err, booking.ErrBackdropInactive):
		return "Background sedang nonaktif. Aktifkan dulu untuk menambahkannya."
	case errors.Is(err, booking.ErrPackageNotFound):
		return "Paket tidak ditemukan."
	case errors.Is(err, booking.ErrPackageBackdropLimit):
		return "Maksimal 12 pilihan per paket."
	case errors.Is(err, booking.ErrPackageBackdropExists):
		return "Sudah ada di paket ini."
	case errors.Is(err, booking.ErrPackageBackdropMissing):
		return "Pilihan itu tidak ada di paket ini."
	case errors.Is(err, booking.ErrPackageBackdropEdge):
		return "Pilihan sudah di batas urutan."
	default:
		return "Gagal menyimpan perubahan. Coba lagi."
	}
}
