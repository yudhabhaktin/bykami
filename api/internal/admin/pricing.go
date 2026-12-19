package admin

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// Pricing master data on /master-data.
//
// Reads are staff-visible; every mutation route is wrapped in managerOnly and
// checks CSRF itself. Price/unit/display changes render a confirmation card
// with hidden submitted fields and write nothing until the confirmed POST
// carries confirm=1 — the same no-JS shape the backdrop deactivation uses.

type pricingHistoryView struct {
	At        string
	Operator  string
	KindLabel string
	Summary   string
	Reason    string
}

type pricingOfferView struct {
	ID                  string
	PackageID           string
	GroupID             string
	GroupName           string
	Name                string
	Description         string
	ResourceID          string
	ResourceName        string
	ServiceLine         string
	BookingMode         string
	Active              bool
	PriceIDR            int64
	PriceLabel          string
	PriceDisplay        string
	PriceStatus         string
	PricePerPerson      bool
	DurationMinutes     int
	BufferMinutes       int
	HeadcountMin        int
	HeadcountMax        int
	PrintsIncluded      int
	HasPrints           bool
	OrderIndex          int
	CanMoveUp           bool
	CanMoveDown         bool
	UpcomingBookings    int
	UpcomingOutsideBand int
	IsQuote             bool
	IsUnverified        bool
	IsVerified          bool
	History             []pricingHistoryView
}

type pricingGroupView struct {
	ID       string
	Name     string
	Note     string
	Depth    int
	Packages []pricingOfferView
}

type priceConfirmView struct {
	PackageID           string
	Name                string
	OldLabel            string
	NewLabel            string
	Percent             string
	Warning             bool
	UpcomingBookings    int
	UpcomingOutsideBand int
	NameInput           string
	DescriptionInput    string
	PrintsInput         string
	PriceInput          string
	PerPersonInput      string
	PriceDisplayInput   string
	DurationInput       string
	MinInput            string
	MaxInput            string
	ReasonInput         string
	RevInput            string
}

func statePriceLabel(st booking.CatalogState) string {
	if st.PriceDisplay == booking.DisplayQuote {
		return fmt.Sprintf("Tanya harga (acuan internal %s)", booking.FormatRupiah(st.PriceIDR))
	}
	return booking.PriceLabelFor(st.PriceIDR, st.PricePerPerson != 0, st.PriceDisplay, st.HeadcountMin, st.HeadcountMax)
}

func decodeCatalogState(raw string) (booking.CatalogState, bool) {
	var st booking.CatalogState
	if strings.TrimSpace(raw) == "" {
		return st, false
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return st, false
	}
	return st, true
}

func printsSummary(st booking.CatalogState) string {
	if st.PrintsIncluded == nil {
		return "—"
	}
	return strconv.Itoa(*st.PrintsIncluded)
}

func detailsHistorySummary(before, after booking.CatalogState) string {
	var parts []string
	if before.Name != after.Name {
		parts = append(parts, fmt.Sprintf("Nama: %s → %s", before.Name, after.Name))
	}
	if before.Description != after.Description {
		parts = append(parts, "Deskripsi diubah")
	}
	if printsSummary(before) != printsSummary(after) {
		parts = append(parts, fmt.Sprintf("Cetak: %s → %s", printsSummary(before), printsSummary(after)))
	}
	if before.DurationMinutes != after.DurationMinutes {
		parts = append(parts, fmt.Sprintf("Durasi: %d → %d mnt", before.DurationMinutes, after.DurationMinutes))
	}
	if before.HeadcountMin != after.HeadcountMin || before.HeadcountMax != after.HeadcountMax {
		parts = append(parts, fmt.Sprintf("Kapasitas: %d–%d → %d–%d orang",
			before.HeadcountMin, before.HeadcountMax, after.HeadcountMin, after.HeadcountMax))
	}
	if len(parts) == 0 {
		return "Detail diubah"
	}
	return strings.Join(parts, "; ")
}

func buildPricingHistory(changes []booking.CatalogChange) []pricingHistoryView {
	out := make([]pricingHistoryView, 0, len(changes))
	for _, ch := range changes {
		before, beforeOK := decodeCatalogState(ch.BeforeJSON)
		after, afterOK := decodeCatalogState(ch.AfterJSON)
		label, summary := "Perubahan", ""
		switch ch.Kind {
		case "baseline":
			label = "Harga awal"
			if afterOK {
				summary = statePriceLabel(after)
			}
		case "price":
			label = "Harga diubah"
			if beforeOK && afterOK {
				summary = statePriceLabel(before) + " → " + statePriceLabel(after)
			} else if afterOK {
				summary = statePriceLabel(after)
			}
		case "confirm":
			label = "Harga dikonfirmasi"
			if afterOK {
				summary = statePriceLabel(after)
			}
		case "details":
			label = "Detail diubah"
			if beforeOK && afterOK {
				summary = detailsHistorySummary(before, after)
			} else {
				summary = "Detail paket diubah"
			}
		case "order":
			label = "Urutan diubah"
			if beforeOK && afterOK {
				summary = fmt.Sprintf("Urutan %d → %d", before.OrderIndex+1, after.OrderIndex+1)
			}
		case "active":
			label = "Status diubah"
			if beforeOK && afterOK {
				a, b := "nonaktif", "nonaktif"
				if before.Active != 0 {
					a = "aktif"
				}
				if after.Active != 0 {
					b = "aktif"
				}
				summary = fmt.Sprintf("Status: %s → %s", a, b)
			}
		default:
			label = ch.Kind
		}
		out = append(out, pricingHistoryView{
			At:        ch.At.In(wib).Format("2006-01-02 15:04"),
			Operator:  ch.Operator,
			KindLabel: label,
			Summary:   summary,
			Reason:    ch.Reason,
		})
	}
	return out
}

func buildPricingGroups(master booking.CatalogMaster) []pricingGroupView {
	groupsByID := make(map[string]booking.Group, len(master.Groups))
	for _, g := range master.Groups {
		groupsByID[g.ID] = g
	}
	byGroup := map[string][]pricingOfferView{}
	for _, off := range master.Offers {
		g := groupsByID[off.GroupID]
		view := pricingOfferView{
			ID:                  off.ID,
			PackageID:           off.PackageID,
			GroupID:             off.GroupID,
			GroupName:           g.Name,
			Name:                off.Name,
			Description:         off.Description,
			ResourceID:          off.ResourceID,
			ResourceName:        off.ResourceName,
			ServiceLine:         off.ServiceLine,
			BookingMode:         off.BookingMode,
			Active:              off.Active,
			PriceIDR:            off.PriceIDR,
			PriceLabel:          off.PriceLabel(),
			PriceDisplay:        off.PriceDisplay,
			PriceStatus:         off.PriceStatus,
			PricePerPerson:      off.PricePerPerson,
			DurationMinutes:     off.DurationMinutes,
			BufferMinutes:       off.BufferMinutes,
			HeadcountMin:        off.HeadcountMin,
			HeadcountMax:        off.HeadcountMax,
			OrderIndex:          off.OrderIndex,
			UpcomingBookings:    off.UpcomingBookings,
			UpcomingOutsideBand: off.UpcomingOutsideBand,
			IsQuote:             off.PriceDisplay == booking.DisplayQuote || off.PriceStatus == booking.PriceStatusQuote,
			IsUnverified:        off.PriceStatus == booking.PriceStatusUnverified,
			IsVerified:          off.PriceStatus == booking.PriceStatusVerified,
			History:             buildPricingHistory(off.History),
		}
		if off.PrintsIncluded != nil {
			view.HasPrints = true
			view.PrintsIncluded = *off.PrintsIncluded
		}
		byGroup[off.GroupID] = append(byGroup[off.GroupID], view)
	}
	var out []pricingGroupView
	for _, g := range master.Groups {
		packages := byGroup[g.ID]
		for i := range packages {
			packages[i].CanMoveUp = i > 0
			packages[i].CanMoveDown = i < len(packages)-1
		}
		depth := 0
		if g.ParentID != "" {
			depth = 1
		}
		out = append(out, pricingGroupView{
			ID: g.ID, Name: g.Name, Note: g.Note, Depth: depth, Packages: packages,
		})
	}
	return out
}

func parseRupiahInput(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r == '.' || r == ' ' || r == '\t':
			continue
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			return 0, false
		}
	}
	if b.Len() == 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(b.String(), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseBoolUnit(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "orang", "per_orang", "per orang":
		return true, true
	case "0", "false", "off", "sesi", "per_sesi", "per sesi":
		return false, true
	}
	return false, false
}

func pricingErrorMessage(err error, edit booking.PackageEdit) string {
	switch {
	case errors.Is(err, booking.ErrStaleCatalogRevision):
		return "Data sudah diubah orang lain — muat ulang."
	case errors.Is(err, booking.ErrPackageNotFound), errors.Is(err, booking.ErrNoService):
		return "Paket tidak ditemukan."
	case errors.Is(err, booking.ErrPackageNameRequired):
		return "Nama paket wajib diisi."
	case errors.Is(err, booking.ErrPackageNameTooLong):
		return "Nama paket maksimal 40 karakter."
	case errors.Is(err, booking.ErrPackageNameTaken):
		return "Nama paket sudah dipakai di grup ini."
	case errors.Is(err, booking.ErrDescriptionTooLong):
		return "Deskripsi maksimal 200 karakter."
	case errors.Is(err, booking.ErrPrintsOutOfRange):
		return "Jumlah cetak harus 0–50."
	case errors.Is(err, booking.ErrPriceTooLow):
		if edit.PriceDisplay == booking.DisplayQuote {
			return "Harga acuan internal minimal Rp 0."
		}
		return "Harga minimal Rp 1.000."
	case errors.Is(err, booking.ErrPriceTooHigh):
		return "Harga maksimal Rp 10.000.000."
	case errors.Is(err, booking.ErrDurationOutOfRange):
		return "Durasi harus 5–480 menit."
	case errors.Is(err, booking.ErrHeadcountOutOfRange):
		return "Jumlah orang harus 1–50."
	case errors.Is(err, booking.ErrHeadcountOrder):
		return "Jumlah orang minimum tidak boleh melebihi maksimum."
	case errors.Is(err, booking.ErrReasonTooLong):
		return "Alasan maksimal 200 karakter."
	case errors.Is(err, booking.ErrPriceDisplayLocked):
		return "Paket booking online hanya bisa menampilkan harga."
	case errors.Is(err, booking.ErrPriceDisplayInvalid):
		return "Tampilan harga tidak valid."
	default:
		return "Gagal menyimpan paket. Coba lagi."
	}
}

func parseRev(r *http.Request) int64 {
	raw := strings.TrimSpace(r.PostForm.Get("rev"))
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func formValue(r *http.Request, key string) (string, bool) {
	vals, ok := r.PostForm[key]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

func printsFormValue(prints *int) string {
	if prints == nil {
		return ""
	}
	return strconv.Itoa(*prints)
}

func (c *Console) masterPackageSave(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		masterRedirectSection(w, r, "", "Formulir tidak valid.", r.PathValue("service"), "pkg-"+r.PathValue("service"), "harga")
		return
	}
	serviceID := r.PathValue("service")
	current, err := c.booking.Service(r.Context(), serviceID)
	if err != nil {
		msg := "Paket tidak ditemukan."
		if !errors.Is(err, booking.ErrNoService) {
			c.log.Error("admin: pricing package lookup", "err", err, "service", serviceID)
			msg = "Gagal memuat paket."
		}
		masterRedirectSection(w, r, "", msg, serviceID, "pkg-"+serviceID, "harga")
		return
	}

	edit := booking.PackageEdit{
		Name:            current.Name,
		Description:     current.Description,
		PrintsIncluded:  current.PrintsIncluded,
		PriceIDR:        current.PriceIDR,
		PricePerPerson:  current.PricePerPerson,
		PriceDisplay:    current.PriceDisplay,
		DurationMinutes: current.DurationMinutes,
		HeadcountMin:    current.HeadcountMin,
		HeadcountMax:    current.HeadcountMax,
		Reason:          strings.TrimSpace(r.PostForm.Get("reason")),
		Operator:        op,
		Rev:             parseRev(r),
		Confirm:         r.PostForm.Get("confirm") == "1",
	}
	if v, ok := formValue(r, "name"); ok {
		edit.Name = v
	}
	if v, ok := formValue(r, "description"); ok {
		edit.Description = v
	}
	if v, ok := formValue(r, "prints"); ok {
		v = strings.TrimSpace(v)
		if v == "" {
			edit.PrintsIncluded = nil
		} else {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 50 {
				masterRedirectSection(w, r, "", "Jumlah cetak harus 0–50.", serviceID, "pkg-"+serviceID, "harga")
				return
			}
			edit.PrintsIncluded = &n
		}
	}
	if v, ok := formValue(r, "price"); ok {
		n, ok := parseRupiahInput(v)
		if !ok {
			masterRedirectSection(w, r, "", "Harga harus berupa angka rupiah (boleh pakai titik atau spasi).", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.PriceIDR = n
	} else if v, ok := formValue(r, "reference_price"); ok {
		n, ok := parseRupiahInput(v)
		if !ok {
			masterRedirectSection(w, r, "", "Harga harus berupa angka rupiah (boleh pakai titik atau spasi).", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.PriceIDR = n
	}
	if v, ok := formValue(r, "price_per_person"); ok {
		b, ok := parseBoolUnit(v)
		if !ok {
			masterRedirectSection(w, r, "", "Satuan harga tidak valid.", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.PricePerPerson = b
	} else if v, ok := formValue(r, "unit"); ok {
		b, ok := parseBoolUnit(v)
		if !ok {
			masterRedirectSection(w, r, "", "Satuan harga tidak valid.", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.PricePerPerson = b
	}
	if v, ok := formValue(r, "price_display"); ok {
		edit.PriceDisplay = strings.TrimSpace(v)
	}
	if v, ok := formValue(r, "duration_minutes"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			masterRedirectSection(w, r, "", "Durasi harus 5–480 menit.", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.DurationMinutes = n
	}
	if v, ok := formValue(r, "headcount_min"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			masterRedirectSection(w, r, "", "Jumlah orang harus 1–50.", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.HeadcountMin = n
	}
	if v, ok := formValue(r, "headcount_max"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			masterRedirectSection(w, r, "", "Jumlah orang harus 1–50.", serviceID, "pkg-"+serviceID, "harga")
			return
		}
		edit.HeadcountMax = n
	}

	result, err := c.booking.EditPackage(r.Context(), serviceID, edit)
	if err != nil {
		masterRedirectSection(w, r, "", pricingErrorMessage(err, edit), serviceID, "pkg-"+serviceID, "harga")
		return
	}
	if result.NeedsConfirm {
		p := page{
			Title:     "Master data",
			Operator:  op,
			CanManage: true,
			CSRF:      csrfToken(r),
		}
		if !c.fillMasterData(r, op, &p) {
			c.render(w, r, http.StatusInternalServerError, "masterdata.html", p)
			return
		}
		p.ConfirmPrice = &priceConfirmView{
			PackageID:           serviceID,
			Name:                result.Proposed.Name,
			OldLabel:            result.OldLabel,
			NewLabel:            result.NewLabel,
			Percent:             result.PercentText,
			Warning:             result.Warning,
			UpcomingBookings:    result.UpcomingBookings,
			UpcomingOutsideBand: result.UpcomingOutsideBand,
			NameInput:           result.Proposed.Name,
			DescriptionInput:    result.Proposed.Description,
			PrintsInput:         printsFormValue(result.Proposed.PrintsIncluded),
			PriceInput:          strconv.FormatInt(result.Proposed.PriceIDR, 10),
			PerPersonInput:      boolInput(result.Proposed.PricePerPerson),
			PriceDisplayInput:   result.Proposed.PriceDisplay,
			DurationInput:       strconv.Itoa(result.Proposed.DurationMinutes),
			MinInput:            strconv.Itoa(result.Proposed.HeadcountMin),
			MaxInput:            strconv.Itoa(result.Proposed.HeadcountMax),
			ReasonInput:         strings.TrimSpace(edit.Reason),
			RevInput:            strconv.FormatInt(edit.Rev, 10),
		}
		c.render(w, r, http.StatusOK, "masterdata.html", p)
		return
	}
	c.log.Info("admin: package saved", "operator", op, "service", serviceID,
		"price_changed", result.PriceChanged, "details_changed", result.DetailsChanged)
	c.pricingSaved(w, r, serviceID, fmt.Sprintf("Paket %s disimpan.", result.Proposed.Name))
}

func boolInput(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func (c *Console) masterPackageConfirm(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	serviceID := r.PathValue("service")
	rev := parseRev(r)
	reason := strings.TrimSpace(r.PostForm.Get("reason"))
	if err := c.booking.ConfirmPrice(r.Context(), serviceID, op, rev, reason); err != nil {
		masterRedirectSection(w, r, "", pricingErrorMessage(err, booking.PackageEdit{}),
			serviceID, "pkg-"+serviceID, "harga")
		return
	}
	name := serviceID
	if svc, err := c.booking.Service(r.Context(), serviceID); err == nil {
		name = svc.Name
	}
	c.log.Info("admin: price confirmed", "operator", op, "service", serviceID)
	c.pricingSaved(w, r, serviceID, fmt.Sprintf("Harga %s dikonfirmasi.", name))
}

func (c *Console) masterPackageMove(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	serviceID := r.PathValue("service")
	dir := r.PostForm.Get("dir")
	if dir != "up" && dir != "down" {
		masterRedirectSection(w, r, "", "Arah urutan tidak valid.", serviceID, "pkg-"+serviceID, "harga")
		return
	}
	up := dir == "up"
	rev := parseRev(r)
	reason := strings.TrimSpace(r.PostForm.Get("reason"))
	if err := c.booking.MovePackage(r.Context(), serviceID, op, rev, up, reason); err != nil {
		msg := pricingErrorMessage(err, booking.PackageEdit{})
		if errors.Is(err, booking.ErrOrderEdge) {
			if up {
				msg = "Paket sudah di urutan paling atas."
			} else {
				msg = "Paket sudah di urutan paling bawah."
			}
		}
		masterRedirectSection(w, r, "", msg, serviceID, "pkg-"+serviceID, "harga")
		return
	}
	name := serviceID
	if svc, err := c.booking.Service(r.Context(), serviceID); err == nil {
		name = svc.Name
	}
	c.log.Info("admin: package order saved", "operator", op, "service", serviceID, "up", up)
	c.pricingSaved(w, r, serviceID, fmt.Sprintf("Urutan %s disimpan.", name))
}

func (c *Console) masterPackageActive(w http.ResponseWriter, r *http.Request, op string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	serviceID := r.PathValue("service")
	active := r.PostForm.Get("active") == "1"
	rev := parseRev(r)
	reason := strings.TrimSpace(r.PostForm.Get("reason"))
	before, lookupErr := c.booking.Service(r.Context(), serviceID)
	if err := c.booking.SetPackageActive(r.Context(), serviceID, op, rev, active, reason); err != nil {
		masterRedirectSection(w, r, "", pricingErrorMessage(err, booking.PackageEdit{}),
			serviceID, "pkg-"+serviceID, "harga")
		return
	}
	if lookupErr == nil && before.Active == active {
		masterRedirectSection(w, r, "Status paket tidak berubah.", "", serviceID, "pkg-"+serviceID, "harga")
		return
	}
	name := cmp.Or(before.Name, serviceID)
	c.log.Info("admin: package active set", "operator", op, "service", serviceID, "active", active)
	msg := fmt.Sprintf("%s dinonaktifkan.", name)
	if active {
		msg = fmt.Sprintf("%s diaktifkan.", name)
	}
	c.pricingSaved(w, r, serviceID, msg)
}
