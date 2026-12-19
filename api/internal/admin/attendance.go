package admin

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

const attendancePageSize = 50

// attendancePage is embedded in page so the read-only logs view shares the
// console chrome. Field names are distinct from outletPage/staffPage because
// page embeds all three.
type attendancePage struct {
	AttendanceLogs        []attendance.LogItem
	AttendanceUsers       []attendance.User
	AttendanceToday       attendance.Dashboard
	AttendanceDate        string
	AttendanceOutlet      string
	AttendanceUser        string
	AttendanceTotal       int
	AttendanceOffset      int
	AttendanceLimit       int
	AttendancePrevURL     string
	AttendanceNextURL     string
	AttendanceHasPrev     bool
	AttendanceHasNext     bool
	AttendanceExportURL   string
	AttendanceBackURL     string
	AttendancePhoto       *attendance.LogItem
	AttendancePhotoExpiry string
}

type attendanceFilters struct {
	date   string
	outlet string
	user   string
}

func (f attendanceFilters) logFilter() attendance.LogFilter {
	lf := attendance.LogFilter{OutletID: f.outlet, UserID: f.user}
	if f.date != "" {
		lf.DateFrom = f.date
		lf.DateTo = f.date
	}
	return lf
}

func (f attendanceFilters) values() url.Values {
	v := url.Values{}
	if f.date != "" {
		v.Set("date", f.date)
	}
	if f.outlet != "" {
		v.Set("outlet", f.outlet)
	}
	if f.user != "" {
		v.Set("user", f.user)
	}
	return v
}

func attendanceListURL(f attendanceFilters, offset int) string {
	q := f.values()
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	if len(q) == 0 {
		return "/attendance"
	}
	return "/attendance?" + q.Encode()
}

func attendanceExportURL(f attendanceFilters) string {
	q := f.values()
	if len(q) == 0 {
		return "/attendance/export.csv"
	}
	return "/attendance/export.csv?" + q.Encode()
}

// parseAttendanceFilters validates the console's read filters. Empty values
// mean "all". A malformed date or an unknown outlet/staff id is reported in
// Indonesian instead of being silently passed to the query.
func parseAttendanceFilters(r *http.Request, outlets []attendance.Outlet, users []attendance.User) (attendanceFilters, string) {
	q := r.URL.Query()
	f := attendanceFilters{
		date:   strings.TrimSpace(q.Get("date")),
		outlet: strings.TrimSpace(q.Get("outlet")),
		user:   strings.TrimSpace(q.Get("user")),
	}
	if f.date != "" {
		parsed, err := time.Parse("2006-01-02", f.date)
		if err != nil || parsed.Format("2006-01-02") != f.date {
			return f, "Tanggal tidak valid. Gunakan format YYYY-MM-DD."
		}
	}
	if f.outlet != "" && !slices.ContainsFunc(outlets, func(o attendance.Outlet) bool { return o.ID == f.outlet }) {
		return f, "Outlet tidak ditemukan."
	}
	if f.user != "" && !slices.ContainsFunc(users, func(u attendance.User) bool { return u.ID == f.user }) {
		return f, "Staf tidak ditemukan."
	}
	return f, ""
}

func (c *Console) attendanceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /attendance", c.managerOnly(c.attendanceLogs))
	mux.HandleFunc("GET /attendance/export.csv", c.managerOnly(c.attendanceExport))
	mux.HandleFunc("GET /attendance/{id}/photo", c.managerOnly(c.attendancePhoto))
}

func (c *Console) attendanceLogs(w http.ResponseWriter, r *http.Request, op string) {
	p := page{
		Title:      "Kehadiran",
		Operator:   op,
		CanManage:  true,
		CSRF:       csrfToken(r),
		AbsensiTab: "attendance",
	}
	ctx := r.Context()
	outlets, err := c.Attendance.ListOutlets(ctx)
	if err != nil {
		c.serverError(w, r, "load attendance outlets", err, p)
		return
	}
	users, err := c.Attendance.ListUsers(ctx)
	if err != nil {
		c.serverError(w, r, "load attendance staff", err, p)
		return
	}
	p.Outlets = outlets
	p.AttendanceUsers = users
	p.AttendanceLimit = attendancePageSize
	p.AttendanceBackURL = "/attendance"

	filters, filterErr := parseAttendanceFilters(r, outlets, users)
	p.AttendanceDate = filters.date
	p.AttendanceOutlet = filters.outlet
	p.AttendanceUser = filters.user
	p.AttendanceExportURL = attendanceExportURL(filters)

	if filterErr != "" {
		p.Error = filterErr
	} else {
		offset := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				offset = n
			}
		}
		logs, total, err := c.Attendance.Logs(ctx, filters.logFilter(), attendancePageSize, offset)
		if err != nil {
			c.serverError(w, r, "load attendance logs", err, p)
			return
		}
		p.AttendanceLogs = logs
		p.AttendanceTotal = total
		p.AttendanceOffset = offset
		p.AttendanceHasPrev = offset > 0
		if offset > 0 {
			prev := offset - attendancePageSize
			if prev < 0 {
				prev = 0
			}
			p.AttendancePrevURL = attendanceListURL(filters, prev)
		}
		if offset+len(logs) < total {
			p.AttendanceHasNext = true
			p.AttendanceNextURL = attendanceListURL(filters, offset+attendancePageSize)
		}
	}

	today, err := c.Attendance.DashboardToday(ctx)
	if err != nil {
		c.serverError(w, r, "load attendance today", err, p)
		return
	}
	p.AttendanceToday = today
	c.render(w, r, http.StatusOK, "attendance.html", p)
}

func (c *Console) attendanceExport(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	outlets, err := c.Attendance.ListOutlets(ctx)
	if err != nil {
		c.log.Error("admin: attendance export outlets", "err", err)
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Gagal memuat data kehadiran.", http.StatusInternalServerError)
		return
	}
	users, err := c.Attendance.ListUsers(ctx)
	if err != nil {
		c.log.Error("admin: attendance export staff", "err", err)
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Gagal memuat data kehadiran.", http.StatusInternalServerError)
		return
	}
	filters, filterErr := parseAttendanceFilters(r, outlets, users)
	if filterErr != "" {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, filterErr, http.StatusBadRequest)
		return
	}
	name := "attendance"
	if filters.date != "" {
		name += "-" + filters.date
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="`+name+`.csv"`)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if err := c.Attendance.ExportCSV(ctx, filters.logFilter(), w); err != nil {
		c.log.Error("admin: attendance csv export", "err", err)
	}
}

func (c *Console) attendancePhoto(w http.ResponseWriter, r *http.Request, op string) {
	id := r.PathValue("id")
	data, mime, err := c.Attendance.GetPhotoForAdmin(r.Context(), id)
	if err == nil {
		h := w.Header()
		h.Set("Content-Type", safePhotoMime(mime))
		h.Set("Content-Length", strconv.Itoa(len(data)))
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Disposition", `inline; filename="attendance-photo.jpg"`)
		w.WriteHeader(http.StatusOK)
		if _, werr := w.Write(data); werr != nil {
			c.log.Error("admin: write attendance photo", "id", id, "err", werr)
		}
		return
	}
	var apiErr *attendance.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "NOT_FOUND", "PHOTO_NOT_FOUND":
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.NotFound(w, r)
			return
		case "PHOTO_EXPIRED":
			c.attendancePhotoTombstone(w, r, op, id)
			return
		}
	}
	c.log.Error("admin: attendance photo", "id", id, "err", err)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "Gagal memuat foto.", http.StatusInternalServerError)
}

func safePhotoMime(mime string) string {
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return mime
	default:
		return "image/jpeg"
	}
}

func (c *Console) attendancePhotoTombstone(w http.ResponseWriter, r *http.Request, op, id string) {
	p := page{
		Title:      "Foto Kehadiran",
		Operator:   op,
		CanManage:  true,
		CSRF:       csrfToken(r),
		AbsensiTab: "attendance",
		Error:      "Foto sudah dihapus otomatis (retensi 7 hari).",
	}
	p.AttendanceBackURL = "/attendance"
	item, err := c.Attendance.LogByID(r.Context(), id)
	if err == nil {
		p.AttendancePhoto = &item
		if expires, perr := time.Parse(time.RFC3339Nano, item.PhotoExpiresAt); perr == nil {
			p.AttendancePhotoExpiry = tanggalWIB(expires.In(wib)) + " pukul " + expires.In(wib).Format("15:04") + " WIB"
			p.Error = "Foto sudah dihapus otomatis pada " + p.AttendancePhotoExpiry + " (retensi 7 hari)."
		}
	}
	c.render(w, r, http.StatusGone, "attendance-photo.html", p)
}
