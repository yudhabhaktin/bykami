package booking

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func editFromService(s Service) PackageEdit {
	return PackageEdit{
		Name:            s.Name,
		Description:     s.Description,
		PrintsIncluded:  s.PrintsIncluded,
		PriceIDR:        s.PriceIDR,
		PricePerPerson:  s.PricePerPerson,
		PriceDisplay:    s.PriceDisplay,
		DurationMinutes: s.DurationMinutes,
		HeadcountMin:    s.HeadcountMin,
		HeadcountMax:    s.HeadcountMax,
		Operator:        "yudha",
	}
}

func TestBookingPriceSnapshotSurvivesPriceChange(t *testing.T) {
	d, _ := newDesk(t)
	ctx := context.Background()

	first, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 0), 3))
	if err != nil {
		t.Fatalf("first booking: %v", err)
	}
	if first.PriceIDR != 30_000 || !first.PricePerPerson || first.TotalIDR != 90_000 {
		t.Fatalf("first snapshot = %+v, want 30000/true/90000", first)
	}

	svc, err := d.Service(ctx, "photobox-y2k")
	if err != nil {
		t.Fatal(err)
	}
	edit := editFromService(svc)
	edit.PriceIDR = 35_000
	edit.Rev, _ = d.CatalogRevision(ctx)
	edit.Confirm = true
	edit.Reason = "harga naik"
	res, err := d.EditPackage(ctx, "photobox-y2k", edit)
	if err != nil {
		t.Fatalf("price edit: %v", err)
	}
	if !res.Applied || res.NeedsConfirm {
		t.Errorf("edit result = %+v, want applied", res)
	}

	got, err := d.Get(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PriceIDR != 30_000 || !got.PricePerPerson || got.TotalIDR != 90_000 {
		t.Errorf("existing booking repriced: %+v", got)
	}

	second, err := d.Book(ctx, request("photobox-y2k", wib(2026, 8, 12, 14, 30), 2))
	if err != nil {
		t.Fatalf("second booking: %v", err)
	}
	if second.PriceIDR != 35_000 || !second.PricePerPerson || second.TotalIDR != 70_000 {
		t.Errorf("new booking snapshot = %+v, want 35000/true/70000", second)
	}

	svc, err = d.Service(ctx, "photobox-y2k")
	if err != nil {
		t.Fatal(err)
	}
	if svc.PriceStatus != PriceStatusVerified {
		t.Errorf("price status after manager save = %q, want verified", svc.PriceStatus)
	}
}

func TestPriceChangeNeedsConfirmationAndWritesAuditRows(t *testing.T) {
	d, db := newDesk(t)
	ctx := context.Background()

	svc, err := d.Service(ctx, "self-midi")
	if err != nil {
		t.Fatal(err)
	}
	if svc.PriceIDR != 70_000 || svc.PriceStatus != PriceStatusUnverified {
		t.Fatalf("seed service = %+v, want 70000 unverified", svc)
	}

	rev, _ := d.CatalogRevision(ctx)
	edit := editFromService(svc)
	edit.PriceIDR = 75_000
	edit.Reason = "uji harga"
	edit.Rev = rev
	res, err := d.EditPackage(ctx, "self-midi", edit)
	if err != nil {
		t.Fatalf("preview edit: %v", err)
	}
	if !res.NeedsConfirm || res.Applied {
		t.Fatalf("unconfirmed price edit = %+v, want NeedsConfirm only", res)
	}
	if !strings.Contains(res.PercentText, "7%") {
		t.Errorf("percent = %q, want ~+7%%", res.PercentText)
	}

	var count int
	db.QueryRow(`SELECT COUNT(*) FROM catalog_changes`).Scan(&count)
	if count != 0 {
		t.Fatalf("unconfirmed preview wrote %d audit rows, want 0", count)
	}
	svc, _ = d.Service(ctx, "self-midi")
	if svc.PriceIDR != 70_000 {
		t.Fatalf("unconfirmed preview changed price to %d", svc.PriceIDR)
	}

	edit.Confirm = true
	res, err = d.EditPackage(ctx, "self-midi", edit)
	if err != nil {
		t.Fatalf("confirmed edit: %v", err)
	}
	if !res.Applied || res.NeedsConfirm {
		t.Fatalf("confirmed edit result = %+v", res)
	}
	var kind, operator, reason string
	if err := db.QueryRow(`SELECT kind, operator, reason FROM catalog_changes ORDER BY id DESC LIMIT 1`).
		Scan(&kind, &operator, &reason); err != nil {
		t.Fatal(err)
	}
	if kind != "price" || operator != "yudha" || reason != "uji harga" {
		t.Errorf("audit row = %q/%q/%q, want price/yudha/uji harga", kind, operator, reason)
	}
	svc, _ = d.Service(ctx, "self-midi")
	if svc.PriceIDR != 75_000 || svc.PriceStatus != PriceStatusVerified {
		t.Errorf("saved service = %+v, want 75000 verified", svc)
	}

	// The separate Konfirmasi button records confirm without changing price.
	newRev, _ := d.CatalogRevision(ctx)
	if err := d.ConfirmPrice(ctx, "self-midi", "yudha", newRev, ""); err != nil {
		t.Fatalf("confirm price: %v", err)
	}
	db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "confirm" {
		t.Errorf("latest kind = %q, want confirm", kind)
	}
	svc, _ = d.Service(ctx, "self-midi")
	if svc.PriceIDR != 75_000 {
		t.Errorf("confirm button changed price to %d", svc.PriceIDR)
	}

	// A stale revision is refused and writes nothing.
	stale := editFromService(svc)
	stale.PriceIDR = 80_000
	stale.Rev = rev
	stale.Confirm = true
	if _, err := d.EditPackage(ctx, "self-midi", stale); !errors.Is(err, ErrStaleCatalogRevision) {
		t.Errorf("stale edit error = %v, want ErrStaleCatalogRevision", err)
	}
	db.QueryRow(`SELECT COUNT(*) FROM catalog_changes`).Scan(&count)
	if count != 2 {
		t.Errorf("stale edit wrote audit rows: count = %d, want 2", count)
	}

	// Name uniqueness is case-insensitive within a group.
	dup := editFromService(svc)
	dup.Name = "mini"
	dup.Rev, _ = d.CatalogRevision(ctx)
	if _, err := d.EditPackage(ctx, "self-midi", dup); !errors.Is(err, ErrPackageNameTaken) {
		t.Errorf("duplicate name error = %v, want ErrPackageNameTaken", err)
	}
}

func TestPackageDetailsOrderAndActive(t *testing.T) {
	d, db := newDesk(t)
	ctx := context.Background()

	svc, err := d.Service(ctx, "self-mini")
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := d.CatalogRevision(ctx)
	edit := editFromService(svc)
	edit.Name = "MINI Baru"
	edit.Description = "Deskripsi baru"
	edit.PrintsIncluded = nil
	edit.DurationMinutes = 10
	edit.HeadcountMin = 1
	edit.HeadcountMax = 3
	edit.Operator = "yudha"
	edit.Rev = rev
	if _, err := d.EditPackage(ctx, "self-mini", edit); err != nil {
		t.Fatalf("details edit: %v", err)
	}
	var kind string
	db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "details" {
		t.Errorf("details audit kind = %q, want details", kind)
	}
	svc, _ = d.Service(ctx, "self-mini")
	if svc.Name != "MINI Baru" || svc.Description != "Deskripsi baru" || svc.PrintsIncluded != nil ||
		svc.DurationMinutes != 10 || svc.HeadcountMax != 3 || svc.PriceStatus != PriceStatusUnverified {
		t.Errorf("details save = %+v", svc)
	}

	// Reorder self-mini and self-midi inside Basic: move self-midi up.
	newRev, _ := d.CatalogRevision(ctx)
	if err := d.MovePackage(ctx, "self-midi", "yudha", newRev, true, ""); err != nil {
		t.Fatalf("move package: %v", err)
	}
	db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "order" {
		t.Errorf("order audit kind = %q, want order", kind)
	}
	services, err := d.Services(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var basicIDs []string
	for _, s := range services {
		if s.GroupID == "self-basic" {
			basicIDs = append(basicIDs, s.ID)
		}
	}
	if len(basicIDs) != 2 || basicIDs[0] != "self-midi" || basicIDs[1] != "self-mini" {
		t.Errorf("basic order after move = %v, want self-midi,self-mini", basicIDs)
	}
	newRev, _ = d.CatalogRevision(ctx)
	if err := d.MovePackage(ctx, "self-midi", "yudha", newRev, true, ""); !errors.Is(err, ErrOrderEdge) {
		t.Errorf("top edge error = %v, want ErrOrderEdge", err)
	}

	rev, _ = d.CatalogRevision(ctx)
	if err := d.SetPackageActive(ctx, "self-mini", "yudha", rev, false, "sementara"); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	db.QueryRow(`SELECT kind FROM catalog_changes ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if kind != "active" {
		t.Errorf("active audit kind = %q, want active", kind)
	}
	services, _ = d.Services(ctx)
	for _, s := range services {
		if s.ID == "self-mini" {
			t.Error("inactive package still listed by Services")
		}
	}
	if _, err := d.Service(ctx, "self-mini"); err != nil {
		t.Errorf("inactive package unreadable for old bookings: %v", err)
	}
}

func TestCatalogShapeTriggers(t *testing.T) {
	_, db := newDesk(t)

	// Missing package_id.
	_, err := db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, price_display, created_at)
		VALUES ('x-1', 'self-photo', 'X', 'self-photo', 10000, 0, 10, 0, 1, 1, 'web', 'shown', 1)`)
	if !store.IsConstraint(err) || !strings.Contains(err.Error(), "booking_services_shape") {
		t.Errorf("missing package insert err = %v, want shape constraint", err)
	}
	// Shown price zero.
	_, err = db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, package_id, price_display, created_at)
		VALUES ('self-mini2', 'self-photo', 'X', 'self-photo', 0, 0, 10, 0, 1, 1, 'web', 'self-mini', 'shown', 1)`)
	if !store.IsConstraint(err) || !strings.Contains(err.Error(), "booking_services_shape") {
		t.Errorf("zero shown price insert err = %v, want shape constraint", err)
	}
	// Quote on a web package.
	_, err = db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, package_id, price_display, created_at)
		VALUES ('self-mini3', 'self-photo', 'X', 'self-photo', 10000, 0, 10, 0, 1, 1, 'web', 'self-mini', 'quote', 1)`)
	if !store.IsConstraint(err) || !strings.Contains(err.Error(), "booking_services_shape") {
		t.Errorf("quote-on-web insert err = %v, want shape constraint", err)
	}
	// Quote on a chat service with a positive reference price is allowed.
	if _, err := db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, package_id, price_display, created_at)
		VALUES ('x-chat', 'photographer', 'X', 'outdoor-photographer', 850000, 0,
		        180, 0, 1, 30, 'chat', 'photographer-3h', 'quote', 1)`); err != nil {
		t.Errorf("valid chat quote insert: %v", err)
	}
	// Booking without a snapshot is refused.
	_, err = db.Exec(`INSERT INTO bookings
		(id, resource_id, service_id, starts_at, ends_at, headcount, name, phone, created_at)
		VALUES ('bk-nosnap', 'self-photo', 'self-mini', 100, 1000, 1, 'A', '+62811', 1)`)
	if !store.IsConstraint(err) || !strings.Contains(err.Error(), "bookings_price_snapshot") {
		t.Errorf("booking without snapshot err = %v, want snapshot constraint", err)
	}
}
