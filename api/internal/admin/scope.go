package admin

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

type scope struct {
	global  bool
	outlets map[string]bool
}

func (c *Console) scopeOf(cred adminauth.Credential) scope {
	s := scope{!cred.Scoped, map[string]bool{}}
	for _, id := range cred.Outlets {
		if id != "" {
			s.outlets[id] = true
		}
	}
	return s
}
func (s scope) allows(id string) bool { return s.global || s.outlets[id] }
func (s scope) filter(outlets []attendance.Outlet) []attendance.Outlet {
	return slices.DeleteFunc(outlets, func(o attendance.Outlet) bool { return !s.allows(o.ID) })
}

func (s scope) visible(u attendance.User) bool {
	return s.global || (u.Status != attendance.StatusPending && slices.ContainsFunc(u.OutletIDs, s.allows))
}

type level int

const (
	operator level = iota
	manager
	globalStaff
)

type principalKey struct{}

// Pin the authenticated principal for this request so a concurrent role
// change cannot make a scoped handler fall back to an empty global credential.
func (c *Console) outletAccess(minGlobal level, h staffHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cred, ok := c.current(r)
		if !ok {
			c.redirect(w, r, "/")
			return
		}
		if cred.Scoped && minGlobal == globalStaff {
			if (r.Method == "GET" || r.Method == "HEAD") && !strings.HasPrefix(r.URL.Path, "/attendance") {
				c.redirect(w, r, "/bookings")
			} else {
				http.Error(w, "forbidden", 403)
			}
			return
		}
		if cred.MustChange && cred.Method == "password" && r.URL.Path != "/password/set" {
			c.redirect(w, r, "/password/set")
			return
		}
		if minGlobal == manager && !cred.Scoped && !cred.CanManage {
			http.Error(w, "forbidden", 403)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, cred)), cred.Label)
	}
}
