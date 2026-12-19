package admin

import (
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

type roomChoice struct {
	ID, Name, Current string
	Checked           bool
}
type outletPage struct {
	Rooms    []roomChoice
	Managers []string
	Apps     []attendance.OutletApp
	Usage    map[string]attendance.OutletUsage
	Outlets  []attendance.Outlet
	Outlet   attendance.Outlet
	Zones    []string
	NewShift attendance.Shift
}

var outletZones = []string{"Asia/Jakarta", "Asia/Makassar", "Asia/Jayapura"}

func activeShifts(shifts []attendance.Shift) int {
	n := 0
	for _, sh := range shifts {
		if sh.IsActive {
			n++
		}
	}
	return n
}

func legacyCode(code string) bool { return strings.Contains(code, "_") }

type shiftDay struct {
	Number  int
	Label   string
	Checked bool
}

func shiftDays(sh attendance.Shift) []shiftDay {
	var days []shiftDay
	for i, label := range []string{"Sen", "Sel", "Rab", "Kam", "Jum", "Sab", "Min"} {
		days = append(days, shiftDay{i + 1, label, sh.ID == "" || slices.Contains(sh.Days, i+1)})
	}
	return days
}

func (c *Console) outletRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /outlets", c.outletAccess(manager, c.outlets))
	mux.HandleFunc("GET /outlets/{id}", c.outletAccess(manager, c.outlets))
	for _, path := range []string{
		"/outlets/{id}",
		"/outlets/{id}/shifts", "/outlets/{id}/shifts/{shift}", "/outlets/{id}/shifts/{shift}/delete",
	} {
		mux.HandleFunc("POST "+path, c.outletAccess(manager, c.saveOutlet))
	}
	for _, path := range []string{"/outlets", "/outlets/{id}/active", "/outlets/{id}/delete", "/outlets/{id}/rooms"} {
		mux.HandleFunc("POST "+path, c.managerOnly(c.saveOutlet))
	}
}

func (c *Console) outlets(w http.ResponseWriter, r *http.Request, op string) {
	p := page{Title: "Outlet", Operator: op, CanManage: true, CSRF: csrfToken(r), Error: r.URL.Query().Get("err")}
	if r.URL.Query().Get("ok") == "1" {
		p.Notice = "Perubahan tersimpan."
	}
	p.Zones = outletZones
	p.Outlet = attendance.DefaultOutlet()
	name := "outlets.html"
	var err error
	ctx := r.Context()
	cred, _ := c.current(r)
	s := c.scopeOf(cred)
	if id := r.PathValue("id"); id != "" {
		if !s.allows(id) {
			http.NotFound(w, r)
			return
		}
		name = "outlet-edit.html"
		p.Outlet, err = c.Attendance.OutletByID(ctx, id)
		if err == nil {
			p.Outlet.Shifts, err = c.Attendance.ListShifts(ctx, id)
		}
		if err == nil {
			p.Apps, err = c.Attendance.OutletApps(ctx, id)
		}
		if err == nil {
			err = c.outletLinks(r, &p, s)
		}
	} else {
		p.Outlets, err = c.Attendance.ListOutlets(ctx)
		p.Outlets = s.filter(p.Outlets)
	}
	if err == nil {
		p.Usage, err = c.Attendance.OutletUsage(ctx)
	}
	if err != nil {
		var e *attendance.APIError
		if errors.As(err, &e) && e.Code == "OUTLET_NOT_FOUND" {
			http.NotFound(w, r)
			return
		}
		c.serverError(w, r, "load outlets", err, p)
		return
	}
	c.render(w, r, 200, name, p)
}

func (c *Console) saveOutlet(w http.ResponseWriter, r *http.Request, _ string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", 403)
		return
	}
	cred, ok := c.current(r)
	if !ok || (!cred.CanManage && !cred.Scoped) {
		http.Error(w, "forbidden", 403)
		return
	}
	id := r.PathValue("id")
	if cred.Scoped {
		if !c.scopeOf(cred).allows(id) {
			http.NotFound(w, r)
			return
		}
		if sid := r.PathValue("shift"); sid != "" {
			shifts, err := c.Attendance.ListShifts(r.Context(), id)
			if err != nil || !slices.ContainsFunc(shifts, func(sh attendance.Shift) bool { return sh.ID == sid }) {
				http.Error(w, "forbidden", 403)
				return
			}
		}
	}
	dest := "/outlets"
	if id != "" {
		dest += "/" + url.PathEscape(id)
	}
	actor := actorFor(cred)
	if err := c.changeOutlet(r, actor, id); err != nil {
		c.redirect(w, r, dest+"?err="+url.QueryEscape(attendanceMessage(err)))
		return
	}
	c.log.Info("admin: attendance updated", "actor", actor, "route", r.Pattern, "outlet", id)
	if r.Pattern == "POST /outlets/{id}/delete" {
		dest = "/outlets"
	}
	c.redirect(w, r, dest+"?ok=1")
}

func (c *Console) changeOutlet(r *http.Request, actor, id string) error {
	ctx := r.Context()
	f := r.PostForm
	svc := c.Attendance
	switch r.Pattern {
	case "POST /outlets/{id}/rooms":
		if c.booking == nil {
			return formError("BAD_REQUEST")
		}
		if err := c.booking.SetResourceOutlets(ctx, id, f["rooms[]"]); err != nil {
			return err
		}
		c.log.Info("admin: room mapping", "actor", actor, "outlet", id, "rooms", f["rooms[]"])
		return nil
	case "POST /outlets/{id}/active":
		active := f.Get("active")
		if active != "0" && active != "1" {
			return formError("ACTIVE_INVALID")
		}
		_, err := svc.UpdateOutlet(ctx, actor, id, attendance.OutletInput{IsActive: new(active == "1")})
		return err
	case "POST /outlets/{id}/delete":
		if f.Get("confirm") != "yes" {
			return formError("CONFIRM_REQUIRED")
		}
		return svc.DeleteOutlet(ctx, actor, id)
	case "POST /outlets", "POST /outlets/{id}":
		in, err := outletInput(f)
		if err != nil {
			return err
		}
		if cred, _ := c.current(r); cred.Scoped {
			in.Code = nil
			in.IsActive = nil
		} else if legacyCode(*in.Code) {
			if id == "" {
				return formError("OUTLET_CODE_INVALID")
			}
			current, err := svc.OutletByID(ctx, id)
			if err != nil {
				return err
			}
			if current.Code != *in.Code {
				return formError("OUTLET_CODE_INVALID")
			}
			in.Code = nil
		}
		if id != "" {
			_, err = svc.UpdateOutlet(ctx, actor, id, in)
			return err
		}
		if f.Get("shift_name") != "" || f.Get("start_time") != "" || f.Get("end_time") != "" || f.Get("grace_minutes") != "" {
			sh, err := shiftInput(f)
			if err != nil {
				return err
			}
			in.Shifts = &[]attendance.ShiftInput{sh}
		}
		_, err = svc.CreateOutlet(ctx, actor, in)
		return err
	}
	sid := r.PathValue("shift")
	if sid != "" {
		shifts, err := svc.ListShifts(ctx, id)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(shifts, func(sh attendance.Shift) bool { return sh.ID == sid }) {
			return formError("SHIFT_NOT_FOUND")
		}
		if r.Pattern == "POST /outlets/{id}/shifts/{shift}/delete" {
			if f.Get("confirm") != "yes" {
				return formError("CONFIRM_REQUIRED")
			}
			return svc.DeleteShift(ctx, actor, sid)
		}
	}
	sh, err := shiftInput(f)
	if err != nil {
		return err
	}
	if sid == "" {
		_, err = svc.CreateShift(ctx, actor, id, sh)
	} else {
		if f.Has("edit_active") {
			sh.IsActive = new(f.Has("is_active"))
		}
		_, err = svc.UpdateShift(ctx, actor, sid, sh)
	}
	return err
}

func shiftInput(f url.Values) (attendance.ShiftInput, error) {
	sh := attendance.ShiftInput{Name: new(f.Get("shift_name")), StartTime: new(f.Get("start_time")), EndTime: new(f.Get("end_time"))}
	grace, err := strconv.Atoi(f.Get("grace_minutes"))
	if err != nil && f.Get("grace_minutes") != "" {
		return sh, formError("GRACE_MINUTES_INVALID")
	}
	sh.GraceMinutes = &grace
	var days []int
	for _, v := range f["days[]"] {
		d, err := strconv.Atoi(v)
		if err != nil {
			return sh, formError("SHIFT_DAYS_INVALID")
		}
		days = append(days, d)
	}
	sh.Days = &days
	return sh, nil
}

func outletInput(f url.Values) (attendance.OutletInput, error) {
	in := attendance.OutletInput{
		Code:            new(strings.TrimSpace(f.Get("code"))),
		Name:            new(f.Get("name")),
		Address:         new(f.Get("address")),
		Timezone:        new(f.Get("timezone")),
		RequireCheckout: new(f.Has("require_checkout")),
	}
	if !slices.Contains(outletZones, *in.Timezone) {
		return in, formError("TIMEZONE_INVALID")
	}
	radius, err := strconv.Atoi(f.Get("radius_meters"))
	if err != nil {
		return in, formError("RADIUS_INVALID")
	}
	accuracy, err := strconv.Atoi(f.Get("max_accuracy_meters"))
	if err != nil {
		return in, formError("MAX_ACCURACY_INVALID")
	}
	before, err := strconv.Atoi(f.Get("checkin_open_before_minutes"))
	if err != nil {
		return in, formError("OPEN_BEFORE_INVALID")
	}
	in.RadiusMeters, in.MaxAccuracyMeters, in.CheckinOpenBeforeMinutes = &radius, &accuracy, &before
	lat, lng := strings.TrimSpace(f.Get("latitude")), strings.TrimSpace(f.Get("longitude"))
	if f.Has("use_maps") || (lat == "" && lng == "" && f.Get("maps_url") != "") {
		var ok bool
		lat, lng, ok = mapsCoordinates(f.Get("maps_url"))
		if !ok {
			return in, formError("MAPS_INVALID")
		}
	}
	x, ex := strconv.ParseFloat(lat, 64)
	y, ey := strconv.ParseFloat(lng, 64)
	if ex != nil || ey != nil || math.IsNaN(x) || math.IsNaN(y) || math.Abs(x) > 90 || math.Abs(y) > 180 {
		return in, formError("OUTLET_COORDINATES_INVALID")
	}
	in.Latitude, in.Longitude = &x, &y
	return in, nil
}

const coordinate = `(-?[0-9]+(?:\.[0-9]+)?)`

var (
	mapsPin    = regexp.MustCompile(`!3d` + coordinate + `!4d` + coordinate + `(?:!|$|/)`)
	mapsCenter = regexp.MustCompile(`@` + coordinate + "," + coordinate + `(?:,|$|/)`)
	mapsQuery  = regexp.MustCompile("^" + coordinate + `,\s*` + coordinate + "$")
)

// Parse locally only. A place pin is more precise than the viewport center.
func mapsCoordinates(raw string) (string, string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "google.com", "www.google.com", "maps.google.com", "google.co.id", "www.google.co.id", "maps.google.co.id":
	default:
		return "", "", false
	}
	for _, m := range [][]string{mapsPin.FindStringSubmatch(u.Path), mapsQuery.FindStringSubmatch(strings.TrimSpace(u.Query().Get("q"))), mapsCenter.FindStringSubmatch(u.Path)} {
		if m != nil {
			return m[1], m[2], true
		}
	}
	return "", "", false
}

func (c *Console) outletLinks(r *http.Request, p *page, s scope) error {
	ctx := r.Context()
	names, err := c.auth.OutletManagers(ctx, p.Outlet.ID)
	if err != nil {
		return err
	}
	p.Managers = names
	if c.booking == nil {
		return nil
	}
	rooms, err := c.booking.Resources(ctx)
	if err != nil {
		return err
	}
	codes := map[string]string{}
	if s.global {
		outlets, err := c.Attendance.ListOutlets(ctx)
		if err != nil {
			return err
		}
		for _, o := range outlets {
			codes[o.ID] = o.Code + " — " + o.Name
		}
	}
	for _, room := range rooms {
		checked := room.OutletID == p.Outlet.ID
		if s.global || checked {
			p.Rooms = append(p.Rooms, roomChoice{room.ID, room.Name, codes[room.OutletID], checked})
		}
	}
	return nil
}
