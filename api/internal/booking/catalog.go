package booking

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Catalogue reads: groups, packages and the admin master-data snapshot.
//
// The brand-level package copy lives in catalog_packages (joined to every
// offer), while the sellable fields stay on booking_services. Keeping the join
// here means the booking API, admin calendar, Google event titles and the CLI
// all read the same name and description, in the same group/package order.

const serviceSelect = `
	SELECT s.id, COALESCE(s.package_id, ''), p.group_id, s.resource_id,
	       COALESCE((SELECT r.name FROM booking_resources r WHERE r.id = s.resource_id), s.resource_id),
	       p.name, s.service_line, p.description, p.prints_included,
	       s.price_idr, s.price_per_person, s.price_display,
	       CASE
	         WHEN s.price_display = 'quote' THEN 'quote'
	         WHEN EXISTS (
	           SELECT 1 FROM catalog_changes c
	            WHERE c.service_id = s.id AND c.kind IN ('price', 'confirm')
	         ) THEN 'verified'
	         ELSE 'unverified'
	       END,
	       s.duration_minutes, s.buffer_minutes,
	       s.headcount_min, s.headcount_max, p.order_index,
	       s.booking_mode, s.active
	FROM booking_services s
	JOIN catalog_packages p ON p.id = s.package_id
	JOIN catalog_groups g ON g.id = p.group_id
	LEFT JOIN catalog_groups pg ON pg.id = g.parent_id`

const (
	// DisplayShown means the price is public. DisplayQuote is chat-only and
	// makes PriceIDR an internal reference never sent to public clients.
	DisplayShown = "shown"
	DisplayQuote = "quote"

	// PriceStatus values exposed through the public catalogue and admin.
	PriceStatusVerified   = "verified"
	PriceStatusUnverified = "unverified"
	PriceStatusQuote      = "quote"
)

// Group is one heading/note in the catalogue: a landing tab (parent_id empty)
// or a subheading inside one.
type Group struct {
	ID         string
	ParentID   string
	Name       string
	Note       string
	OrderIndex int
}

// CatalogChange is one append-only row from catalog_changes.
type CatalogChange struct {
	ID         int64
	At         time.Time
	Operator   string
	PackageID  string
	ServiceID  string
	Kind       string
	BeforeJSON string
	AfterJSON  string
	Reason     string
}

// CatalogState is the JSON shape of before/after snapshots in catalog_changes.
// Booleans are stored as SQLite-style 0/1 so the migration and Go writes share
// one representation.
type CatalogState struct {
	PackageID       string `json:"package_id"`
	ServiceID       string `json:"service_id"`
	GroupID         string `json:"group_id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	PrintsIncluded  *int   `json:"prints_included"`
	PriceIDR        int64  `json:"price_idr"`
	PricePerPerson  int    `json:"price_per_person"`
	PriceDisplay    string `json:"price_display"`
	DurationMinutes int    `json:"duration_minutes"`
	BufferMinutes   int    `json:"buffer_minutes"`
	HeadcountMin    int    `json:"headcount_min"`
	HeadcountMax    int    `json:"headcount_max"`
	BookingMode     string `json:"booking_mode"`
	ServiceLine     string `json:"service_line"`
	OrderIndex      int    `json:"order_index"`
	Active          int    `json:"active"`
}

// OfferAdmin is one offer row with everything the master-data page shows.
type OfferAdmin struct {
	Service
	UpcomingBookings    int
	UpcomingOutsideBand int
	History             []CatalogChange
}

// CatalogMaster is the whole pricing master-data read in one snapshot.
type CatalogMaster struct {
	Groups   []Group
	Offers   []OfferAdmin
	Revision int64
}

func FormatRupiah(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	return sign + "Rp " + b.String()
}

// PriceLabelFor derives the human price label from the offer's fields. It is
// shared by the public API, admin cards and history so they cannot disagree.
func PriceLabelFor(priceIDR int64, perPerson bool, display string, headcountMin, headcountMax int) string {
	if display == DisplayQuote {
		return "Tanya harga"
	}
	label := FormatRupiah(priceIDR)
	if perPerson {
		return label + " /orang"
	}
	if headcountMin >= 2 && headcountMin == headcountMax {
		return fmt.Sprintf("%s /%d orang", label, headcountMin)
	}
	return label
}

// PriceLabel returns the derived human label for this offer.
func (s Service) PriceLabel() string {
	return PriceLabelFor(s.PriceIDR, s.PricePerPerson, s.PriceDisplay, s.HeadcountMin, s.HeadcountMax)
}

func (s Service) state() CatalogState {
	st := CatalogState{
		PackageID:       s.PackageID,
		ServiceID:       s.ID,
		GroupID:         s.GroupID,
		Name:            s.Name,
		Description:     s.Description,
		PriceIDR:        s.PriceIDR,
		PriceDisplay:    s.PriceDisplay,
		DurationMinutes: s.DurationMinutes,
		BufferMinutes:   s.BufferMinutes,
		HeadcountMin:    s.HeadcountMin,
		HeadcountMax:    s.HeadcountMax,
		BookingMode:     s.BookingMode,
		ServiceLine:     s.ServiceLine,
		OrderIndex:      s.OrderIndex,
	}
	if s.PrintsIncluded != nil {
		v := *s.PrintsIncluded
		st.PrintsIncluded = &v
	}
	if s.PricePerPerson {
		st.PricePerPerson = 1
	}
	if s.Active {
		st.Active = 1
	}
	return st
}

func marshalState(st CatalogState) (string, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return "", fmt.Errorf("booking: encode catalog state: %w", err)
	}
	return string(b), nil
}

// CatalogRevision is MAX(catalog_changes.id), the number landing builds and
// the admin concurrency guard compare. Zero means no catalogue rows yet.
func (d *Desk) CatalogRevision(ctx context.Context) (int64, error) {
	var rev int64
	if err := d.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(id), 0) FROM catalog_changes`).Scan(&rev); err != nil {
		return 0, fmt.Errorf("booking: catalog revision: %w", err)
	}
	return rev, nil
}

// CatalogGroups returns the display hierarchy in depth-first order: each root
// followed by its children, both ordered by order_index then id.
func (d *Desk) CatalogGroups(ctx context.Context) ([]Group, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, COALESCE(parent_id, ''), name, note, order_index
		 FROM catalog_groups ORDER BY order_index, id`)
	if err != nil {
		return nil, fmt.Errorf("booking: catalog groups: %w", err)
	}
	defer rows.Close()

	var all []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.ParentID, &g.Name, &g.Note, &g.OrderIndex); err != nil {
			return nil, fmt.Errorf("booking: catalog groups: %w", err)
		}
		all = append(all, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("booking: catalog groups: %w", err)
	}

	byParent := map[string][]Group{}
	for _, g := range all {
		byParent[g.ParentID] = append(byParent[g.ParentID], g)
	}
	for k := range byParent {
		sort.SliceStable(byParent[k], func(i, j int) bool {
			a, b := byParent[k][i], byParent[k][j]
			if a.OrderIndex != b.OrderIndex {
				return a.OrderIndex < b.OrderIndex
			}
			return a.ID < b.ID
		})
	}
	seen := map[string]bool{}
	out := make([]Group, 0, len(all))
	var visit func(string)
	visit = func(parent string) {
		for _, g := range byParent[parent] {
			if seen[g.ID] {
				continue
			}
			seen[g.ID] = true
			out = append(out, g)
			visit(g.ID)
		}
	}
	visit("")
	// Any orphan/cycle that a hand-edited database may hold is still shown
	// rather than silently disappearing from the admin page.
	for _, g := range all {
		if !seen[g.ID] {
			seen[g.ID] = true
			out = append(out, g)
		}
	}
	return out, nil
}

// PricingMaster reads every offer (active or not) with its catalogue package,
// derived verification state, upcoming-booking counts and recent history.
func (d *Desk) PricingMaster(ctx context.Context) (CatalogMaster, error) {
	groups, err := d.CatalogGroups(ctx)
	if err != nil {
		return CatalogMaster{}, err
	}
	rev, err := d.CatalogRevision(ctx)
	if err != nil {
		return CatalogMaster{}, err
	}

	rows, err := d.db.QueryContext(ctx,
		serviceSelect+`
		 ORDER BY COALESCE(pg.order_index, g.order_index),
		          CASE WHEN pg.id IS NULL THEN 0 ELSE 1 END,
		          g.order_index, p.order_index, p.id, s.id`)
	if err != nil {
		return CatalogMaster{}, fmt.Errorf("booking: pricing master: %w", err)
	}
	var offers []OfferAdmin
	for rows.Next() {
		svc, err := scanService(rows)
		if err != nil {
			rows.Close()
			return CatalogMaster{}, fmt.Errorf("booking: pricing master: %w", err)
		}
		offers = append(offers, OfferAdmin{Service: svc})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return CatalogMaster{}, fmt.Errorf("booking: pricing master: %w", err)
	}
	rows.Close()

	// Upcoming counts are warnings on the admin cards and confirmation step;
	// they never block an edit.
	upcoming, err := d.db.QueryContext(ctx,
		`SELECT b.service_id, COUNT(*),
		        SUM(CASE WHEN b.headcount < s.headcount_min OR b.headcount > s.headcount_max THEN 1 ELSE 0 END)
		 FROM bookings b
		 JOIN booking_services s ON s.id = b.service_id
		 WHERE b.status = 'confirmed' AND b.starts_at >= ?
		 GROUP BY b.service_id`, d.now().UTC().Unix())
	if err != nil {
		return CatalogMaster{}, fmt.Errorf("booking: upcoming bookings: %w", err)
	}
	type upcomingCount struct{ total, outside int }
	upcomingByService := map[string]upcomingCount{}
	for upcoming.Next() {
		var id string
		var total, outside int
		if err := upcoming.Scan(&id, &total, &outside); err != nil {
			upcoming.Close()
			return CatalogMaster{}, fmt.Errorf("booking: upcoming bookings: %w", err)
		}
		upcomingByService[id] = upcomingCount{total, outside}
	}
	if err := upcoming.Err(); err != nil {
		upcoming.Close()
		return CatalogMaster{}, fmt.Errorf("booking: upcoming bookings: %w", err)
	}
	upcoming.Close()
	for i := range offers {
		if c, ok := upcomingByService[offers[i].ID]; ok {
			offers[i].UpcomingBookings = c.total
			offers[i].UpcomingOutsideBand = c.outside
		}
	}

	// Recent history is one descending read, grouped in memory; keeping one
	// query avoids a query per package on the single-connection pool.
	histRows, err := d.db.QueryContext(ctx,
		`SELECT id, at, operator, COALESCE(package_id, ''), COALESCE(service_id, ''),
		        kind, before_json, after_json, reason
		 FROM catalog_changes ORDER BY id DESC LIMIT 500`)
	if err != nil {
		return CatalogMaster{}, fmt.Errorf("booking: catalog history: %w", err)
	}
	byService := map[string]int{}
	byPackage := map[string][]int{}
	for i := range offers {
		byService[offers[i].ID] = i
		byPackage[offers[i].PackageID] = append(byPackage[offers[i].PackageID], i)
	}
	for histRows.Next() {
		var ch CatalogChange
		var at int64
		if err := histRows.Scan(&ch.ID, &at, &ch.Operator, &ch.PackageID, &ch.ServiceID,
			&ch.Kind, &ch.BeforeJSON, &ch.AfterJSON, &ch.Reason); err != nil {
			histRows.Close()
			return CatalogMaster{}, fmt.Errorf("booking: catalog history: %w", err)
		}
		ch.At = time.Unix(at, 0).UTC()
		var targets []int
		if ch.ServiceID != "" {
			if i, ok := byService[ch.ServiceID]; ok {
				targets = []int{i}
			}
		} else if ch.PackageID != "" {
			targets = byPackage[ch.PackageID]
		}
		for _, i := range targets {
			if len(offers[i].History) < 5 {
				offers[i].History = append(offers[i].History, ch)
			}
		}
	}
	if err := histRows.Err(); err != nil {
		histRows.Close()
		return CatalogMaster{}, fmt.Errorf("booking: catalog history: %w", err)
	}
	histRows.Close()

	return CatalogMaster{Groups: groups, Offers: offers, Revision: rev}, nil
}

// serviceByQuery reads one service with its package, optionally within a
// transaction (used by the admin write path to validate against current state).
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func serviceByID(ctx context.Context, q rowQuerier, id string) (Service, error) {
	svc, err := scanService(q.QueryRowContext(ctx, serviceSelect+` WHERE s.id = ?`, id))
	if err == sql.ErrNoRows {
		return Service{}, ErrPackageNotFound
	}
	if err != nil {
		return Service{}, fmt.Errorf("booking: service: %w", err)
	}
	return svc, nil
}
