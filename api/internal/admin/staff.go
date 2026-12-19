package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

type staffShiftChoice struct {
	ID        string
	Name      string
	StartTime string
	EndTime   string
	IsActive  bool
	Checked   bool
}

type staffShiftGroup struct {
	Outlet attendance.Outlet
	Shifts []staffShiftChoice
}

type staffRow struct {
	User         attendance.User
	StatusLabel  string
	StatusClass  string
	OutletsLabel string
	ShiftsLabel  string
	ConsoleRole  string
	Credential   *adminauth.Credential
}

type staffTab struct {
	Status  string
	Label   string
	Count   int
	URL     string
	Current bool
}

// staffPage is embedded in page so staff views render against the same chrome
// as the rest of the console.
type staffPage struct {
	ReadOnly, Shared bool
	GrantBlocked     string
	Granted          map[string]bool
	Staff            []staffRow
	StaffUser        staffRow
	StaffTabs        []staffTab
	ShiftGroups      []staffShiftGroup
}

func (c *Console) staffRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /staff", c.outletAccess(manager, c.staff))
	mux.HandleFunc("GET /staff/{id}", c.outletAccess(manager, c.staff))
	for _, path := range []string{
		"/staff", "/staff/{id}", "/staff/{id}/revoke",
	} {
		mux.HandleFunc("POST "+path, c.outletAccess(manager, c.saveStaff))
	}
	for _, path := range []string{"/staff/{id}/approve", "/staff/{id}/delete", "/staff/{id}/grants"} {
		mux.HandleFunc("POST "+path, c.managerOnly(c.saveStaff))
	}
}

func (c *Console) staff(w http.ResponseWriter, r *http.Request, op string) {
	p := page{
		Title:     "Staf",
		Operator:  op,
		CanManage: true,
		CSRF:      csrfToken(r),
		Error:     r.URL.Query().Get("err"),
		SubTab:    "tim",
	}
	if r.URL.Query().Get("ok") == "1" {
		p.Notice = "Perubahan tersimpan."
	}
	ctx := r.Context()
	cred, _ := c.current(r)
	s := c.scopeOf(cred)
	all, err := c.Attendance.ConsoleUsers(ctx)
	if err != nil {
		c.serverError(w, r, "load staff", err, p)
		return
	}
	all = slices.DeleteFunc(all, func(u attendance.User) bool {
		return !s.visible(u)
	})
	grants, err := c.auth.Grants(ctx, "")
	if err != nil {
		c.serverError(w, r, "staff grants", err, p)
		return
	}
	byPerson := map[string]map[string]bool{}
	for _, g := range grants {
		if byPerson[g.PersonID] == nil {
			byPerson[g.PersonID] = map[string]bool{}
		}
		if g.App == "console" && g.Role == "manager" {
			byPerson[g.PersonID][g.OutletID] = true
		}
	}
	linked, err := c.linkedStaffCredentials(ctx, all)
	if err != nil {
		c.serverError(w, r, "load linked staff credentials", err, p)
		return
	}
	outlets, err := c.Attendance.ListOutlets(ctx)
	if err != nil {
		c.serverError(w, r, "load staff outlets", err, p)
		return
	}

	outlets = s.filter(outlets)
	p.Outlets = outlets
	if id := r.PathValue("id"); id != "" {
		var found *attendance.User
		for i := range all {
			if all[i].ID == id {
				found = &all[i]
				break
			}
		}
		if found == nil {
			http.NotFound(w, r)
			return
		}
		u := *found
		p.StaffUser = buildStaffRow(u, outlets, linked, byPerson[u.ID])
		p.Granted = byPerson[u.ID]
		account := linked[u.ID]
		live := account.Source == "console" && !account.Disabled
		p.ReadOnly = cred.Scoped && (u.Role != attendance.RoleStaff || p.Granted != nil || live)
		p.Shared = cred.Scoped && slices.ContainsFunc(u.OutletIDs, func(id string) bool { return !s.allows(id) })
		switch {
		case u.Role == attendance.RoleAdmin:
			p.GrantBlocked = "Admin sudah punya akses penuh."
		case u.Status != attendance.StatusActive:
			p.GrantBlocked = "Aktifkan staf dulu."
		case live:
			p.GrantBlocked = "Orang ini memakai akun konsol " + account.Label + "; nonaktifkan dulu di Akses konsol."
		}
		selected := make(map[string]bool, len(u.ShiftIDs))
		for _, sid := range u.ShiftIDs {
			selected[sid] = true
		}
		p.ShiftGroups = shiftGroups(outlets, selected)
		c.render(w, r, http.StatusOK, "staff-edit.html", p)
		return
	}

	status := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != attendance.StatusPending && status != attendance.StatusActive && status != attendance.StatusDisabled {
		status = ""
	}
	counts := map[string]int{}
	rows := make([]staffRow, 0, len(all))
	for _, u := range all {
		counts[u.Status]++
		if status != "" && u.Status != status {
			continue
		}
		rows = append(rows, buildStaffRow(u, outlets, linked, byPerson[u.ID]))
	}
	p.Staff = rows
	p.StaffTabs = []staffTab{
		{Status: attendance.StatusPending, Label: "Menunggu", Count: counts[attendance.StatusPending], URL: "/staff?status=PENDING", Current: status == attendance.StatusPending},
		{Status: attendance.StatusActive, Label: "Aktif", Count: counts[attendance.StatusActive], URL: "/staff?status=ACTIVE", Current: status == attendance.StatusActive},
		{Status: attendance.StatusDisabled, Label: "Nonaktif", Count: counts[attendance.StatusDisabled], URL: "/staff?status=DISABLED", Current: status == attendance.StatusDisabled},
		{Status: "", Label: "Semua", Count: len(all), URL: "/staff", Current: status == ""},
	}
	if cred.Scoped {
		p.StaffTabs = p.StaffTabs[1:]
	}
	p.ShiftGroups = shiftGroups(outlets, nil)
	c.render(w, r, http.StatusOK, "staff.html", p)
}

func (c *Console) saveStaff(w http.ResponseWriter, r *http.Request, _ string) {
	if !validCSRF(r) {
		http.Error(w, "bad or missing CSRF token", http.StatusForbidden)
		return
	}
	cred, ok := c.current(r)
	if !ok || (!cred.CanManage && !cred.Scoped) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	errDest := "/staff"
	if id != "" {
		errDest += "/" + url.PathEscape(id)
	}
	okDest := errDest
	if r.Pattern == "POST /staff/{id}/delete" {
		okDest = "/staff"
	}
	actor := actorFor(cred)
	if cred.Scoped && id != "" {
		users, err := c.Attendance.ConsoleUsers(r.Context())
		if err != nil {
			http.Error(w, "error", 500)
			return
		}
		s := c.scopeOf(cred)
		if !slices.ContainsFunc(users, func(u attendance.User) bool { return u.ID == id && s.visible(u) }) {
			http.NotFound(w, r)
			return
		}
	}
	if cred.Scoped && id == "" {
		f := r.PostForm
		if f.Has("role") && strings.ToUpper(strings.TrimSpace(f.Get("role"))) != attendance.RoleStaff {
			http.Error(w, "forbidden", 403)
			return
		}
		f.Set("role", attendance.RoleStaff)
		f.Set("status", attendance.StatusActive)
	}
	if cred.Scoped {
		f := r.PostForm
		if id != "" && (f.Has("role") || f.Has("email")) {
			http.Error(w, "forbidden", 403)
			return
		}
		if f.Has("shift_ids[]") || f.Has("shift_ids") {
			f.Set("shift_ids_sent", "1")
		}
		in := staffUserInput(f, id != "")
		if id == "" && (in.ShiftIDs == nil || len(*in.ShiftIDs) == 0) {
			c.redirect(w, r, "/staff?err="+url.QueryEscape("Pilih setidaknya satu shift."))
			return
		}
		if in.ShiftIDs != nil {
			outlets, err := c.Attendance.ListOutlets(r.Context())
			if err != nil {
				http.Error(w, "error", 500)
				return
			}
			allowed := map[string]bool{}
			for _, o := range c.scopeOf(cred).filter(outlets) {
				for _, sh := range o.Shifts {
					allowed[sh.ID] = true
				}
			}
			for _, sid := range *in.ShiftIDs {
				if !allowed[sid] {
					http.Error(w, "forbidden", 403)
					return
				}
			}
		}
	}
	if err := c.changeStaff(r, actor, id); err != nil {
		if errors.Is(err, attendance.ErrStaffScope) {
			http.Error(w, "forbidden", 403)
			return
		}
		c.redirect(w, r, errDest+"?err="+url.QueryEscape(attendanceMessage(err)))
		return
	}
	c.log.Info("admin: attendance staff updated", "actor", actor, "route", r.Pattern, "staff", id)
	c.redirect(w, r, okDest+"?ok=1")
}

func (c *Console) changeStaff(r *http.Request, actor, id string) error {
	ctx := r.Context()
	f := r.PostForm
	svc := c.Attendance
	cred, _ := c.current(r)
	switch r.Pattern {
	case "POST /staff/{id}/grants":
		return c.auth.SetConsoleGrants(ctx, cred.ID, id, f["outlets[]"])
	case "POST /staff":
		_, err := svc.CreateUser(ctx, actor, staffUserInput(f, false))
		return err
	case "POST /staff/{id}":
		in := staffUserInput(f, true)
		if cred.Scoped {
			in.ConsoleOutlets = cred.Outlets
		}
		_, err := svc.UpdateUser(ctx, actor, id, in)
		return err
	case "POST /staff/{id}/approve":
		u, err := svc.UserByID(ctx, id)
		if err != nil {
			return err
		}
		if u.Status != attendance.StatusPending {
			return formError("USER_NOT_PENDING")
		}
		active := attendance.StatusActive
		_, err = svc.UpdateUser(ctx, actor, id, attendance.UserInput{Status: &active})
		return err
	case "POST /staff/{id}/revoke":
		if f.Get("confirm") != "yes" {
			return formError("CONFIRM_REQUIRED")
		}
		_, err := svc.RevokeOutletStaff(ctx, actor, id, cred.Outlets)
		return err
	case "POST /staff/{id}/delete":
		if f.Get("confirm") != "yes" {
			return formError("CONFIRM_REQUIRED")
		}
		return svc.DeleteUser(ctx, actor, id)
	}
	return formError("BAD_REQUEST")
}

func staffUserInput(f url.Values, update bool) attendance.UserInput {
	var in attendance.UserInput
	if !update {
		in.Email = trimmedFormValue(f, "email")
	}
	in.FullName = trimmedFormValue(f, "full_name")
	in.EmployeeCode = trimmedFormValue(f, "employee_code")
	if role := trimmedFormValue(f, "role"); role != nil {
		upper := strings.ToUpper(*role)
		in.Role = &upper
	}
	if status := trimmedFormValue(f, "status"); status != nil {
		upper := strings.ToUpper(*status)
		in.Status = &upper
	}
	if f.Get("shift_ids_sent") == "1" {
		ids := []string{}
		if values, ok := f["shift_ids[]"]; ok {
			ids = append(ids, values...)
		} else if values, ok := f["shift_ids"]; ok {
			ids = append(ids, values...)
		}
		in.ShiftIDs = &ids
	}
	return in
}

func trimmedFormValue(f url.Values, key string) *string {
	if !f.Has(key) {
		return nil
	}
	v := strings.TrimSpace(f.Get(key))
	return &v
}

func (c *Console) linkedStaffCredentials(ctx context.Context, users []attendance.User) (map[string]adminauth.Credential, error) {
	out := map[string]adminauth.Credential{}
	if c.auth == nil {
		return out, nil
	}
	creds, err := c.auth.List(ctx)
	if err != nil {
		return nil, err
	}
	byEmail := map[string]string{}
	for _, u := range users {
		byEmail[strings.ToLower(u.Email)] = u.ID
	}
	for _, cred := range creds {
		if cred.AttendanceUserID != "" {
			out[cred.AttendanceUserID] = cred
		}
	}
	for _, cred := range creds {
		if cred.Source == "console" && !cred.Disabled {
			if id := byEmail[strings.ToLower(cred.Email)]; id != "" {
				out[id] = cred
			}
		}
	}
	return out, nil
}

func buildStaffRow(u attendance.User, outlets []attendance.Outlet, linked map[string]adminauth.Credential, grants map[string]bool) staffRow {
	row := staffRow{
		User:        u,
		ConsoleRole: "—",
	}
	row.StatusLabel, row.StatusClass = staffStatusDisplay(u.Status)
	cred, linkedUser := linked[u.ID]
	if linkedUser {
		row.Credential = &cred
	}
	switch {
	case cred.Disabled:
		row.ConsoleRole = "Dinonaktifkan"
	case u.Role == attendance.RoleAdmin && u.Status == attendance.StatusActive:
		row.ConsoleRole = "Manajer (via Admin)"
	case cred.CanManage:
		row.ConsoleRole = "Manajer"
	case cred.Source == "console":
		row.ConsoleRole = "Operator"
	case len(grants) > 0 && u.Status == attendance.StatusActive:
		var codes []string
		for _, o := range outlets {
			if grants[o.ID] {
				codes = append(codes, o.Code)
			}
		}
		row.ConsoleRole = "Manajer outlet"
		if len(codes) > 0 {
			row.ConsoleRole += " · " + strings.Join(codes, ", ")
		}
	}
	assigned := make(map[string]bool, len(u.ShiftIDs))
	for _, sid := range u.ShiftIDs {
		assigned[sid] = true
	}
	var outletNames, shiftNames []string
	for _, o := range outlets {
		outletUsed := slices.Contains(u.OutletIDs, o.ID)
		for _, sh := range o.Shifts {
			if !assigned[sh.ID] {
				continue
			}
			outletUsed = true
			label := o.Name + " · " + sh.Name + " (" + sh.StartTime + "–" + sh.EndTime + ")"
			if !sh.IsActive {
				label += " · nonaktif"
			}
			shiftNames = append(shiftNames, label)
		}
		if outletUsed {
			outletNames = append(outletNames, o.Name)
		}
	}
	row.OutletsLabel = strings.Join(outletNames, ", ")
	row.ShiftsLabel = strings.Join(shiftNames, ", ")
	return row
}

func staffStatusDisplay(status string) (label, class string) {
	switch status {
	case attendance.StatusPending:
		return "Menunggu", "warn"
	case attendance.StatusActive:
		return "Aktif", "on"
	case attendance.StatusDisabled:
		return "Nonaktif", "off"
	default:
		return status, "off"
	}
}

func shiftGroups(outlets []attendance.Outlet, selected map[string]bool) []staffShiftGroup {
	groups := []staffShiftGroup{}
	for _, o := range outlets {
		g := staffShiftGroup{Outlet: o}
		for _, sh := range o.Shifts {
			checked := selected[sh.ID]
			if !sh.IsActive && !checked {
				continue
			}
			g.Shifts = append(g.Shifts, staffShiftChoice{
				ID:        sh.ID,
				Name:      sh.Name,
				StartTime: sh.StartTime,
				EndTime:   sh.EndTime,
				IsActive:  sh.IsActive,
				Checked:   checked,
			})
		}
		if len(g.Shifts) > 0 {
			groups = append(groups, g)
		}
	}
	return groups
}
