package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// The backdrop catalogue is master data once the studio has it. Re-running the
// seed (a deploy cron or an operator following an old runbook) must not
// resurrect a removed package option, undo a rename, or reorder a picker.
func TestSeedBackdropsOnlyOnFirstRun(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	desk := booking.New(db, 0)

	if err := bookingSeed(ctx, db); err != nil {
		t.Fatalf("first seed: %v", err)
	}
	svc, err := desk.Service(ctx, "self-mini")
	if err != nil {
		t.Fatalf("service after seed: %v", err)
	}
	got := make([]string, 0, len(svc.Backdrops))
	for _, b := range svc.Backdrops {
		got = append(got, b.Name)
	}
	want := []string{"White", "Black", "Burgundy", "Pink", "Ivory", "Grey"}
	if !slices.Equal(got, want) {
		t.Fatalf("fresh self-mini options = %v, want %v", got, want)
	}
	master, err := desk.BackdropMaster(ctx)
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	for _, b := range master.Backdrops {
		if b.ID == "duck-egg" {
			t.Error("fresh seed still contains Duck Egg")
		}
	}

	// Admin edits through the same write path /master-data uses.
	if err := desk.RenameBackdrop(ctx, "burgundy", "Wine"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := desk.SetBackdropActive(ctx, "pink", false); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if err := desk.RemovePackageBackdrop(ctx, "self-mini", "grey"); err != nil {
		t.Fatalf("remove grey: %v", err)
	}
	if err := desk.MovePackageBackdrop(ctx, "self-mini", "ivory", true); err != nil {
		t.Fatalf("move ivory: %v", err)
	}

	if err := bookingSeed(ctx, db); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	svc, err = desk.Service(ctx, "self-mini")
	if err != nil {
		t.Fatalf("service after second seed: %v", err)
	}
	got = got[:0]
	for _, b := range svc.Backdrops {
		got = append(got, b.Name)
	}
	if !slices.Equal(got, []string{"White", "Black", "Wine", "Ivory"}) {
		t.Errorf("self-mini options after reseed = %v, want admin-edited [White Black Wine Ivory]", got)
	}
	master, err = desk.BackdropMaster(ctx)
	if err != nil {
		t.Fatalf("master after reseed: %v", err)
	}
	for _, b := range master.Backdrops {
		if b.ID == "pink" && b.Active {
			t.Error("second seed reactivated a wall the admin had deactivated")
		}
	}
}

func TestSeedCatalogBaselinesAndAdminEditsSurvive(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	desk := booking.New(db, 0)

	if err := bookingSeed(ctx, db); err != nil {
		t.Fatalf("first seed: %v", err)
	}

	count := func(query string) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query).Scan(&n); err != nil {
			t.Fatalf("count %q: %v", query, err)
		}
		return n
	}
	if got := count(`SELECT COUNT(*) FROM catalog_groups`); got != 8 {
		t.Errorf("catalog groups = %d, want 8", got)
	}
	if got := count(`SELECT COUNT(*) FROM catalog_packages`); got != 19 {
		t.Errorf("catalog packages = %d, want 19", got)
	}
	if got := count(`SELECT COUNT(*) FROM booking_services`); got != 19 {
		t.Errorf("booking services = %d, want 19", got)
	}
	if got := count(`SELECT COUNT(*) FROM booking_services WHERE package_id IS NULL`); got != 0 {
		t.Errorf("%d services have no package_id", got)
	}
	if got := count(`SELECT COUNT(*) FROM booking_services WHERE price_display = 'quote' AND booking_mode = 'chat'`); got != 5 {
		t.Errorf("quote chat services = %d, want 5", got)
	}
	if got := count(`SELECT COUNT(*) FROM booking_services WHERE price_display = 'shown' AND booking_mode = 'web'`); got != 14 {
		t.Errorf("shown web services = %d, want 14", got)
	}
	if got := count(`SELECT COUNT(*) FROM catalog_changes WHERE kind = 'baseline' AND operator = 'system' AND reason LIKE '%belum dikonfirmasi%'`); got != 19 {
		t.Errorf("baseline rows = %d, want 19", got)
	}

	// The landing copy decisions made it into the seed.
	var name, description string
	var prints *int
	if err := db.QueryRow(`SELECT name, description, prints_included FROM catalog_packages WHERE id = 'pas-formal'`).
		Scan(&name, &description, &prints); err != nil {
		t.Fatal(err)
	}
	if name != "Pas Foto (close up)" || prints == nil || *prints != 1 ||
		!strings.Contains(description, "Maksimal 10x take") {
		t.Errorf("pas-formal copy = %q / %q / %v", name, description, prints)
	}
	var photoboxName string
	db.QueryRow(`SELECT name FROM catalog_packages WHERE id = 'photobox-y2k'`).Scan(&photoboxName)
	if photoboxName != "Y2K" {
		t.Errorf("photobox package name = %q, want bare Y2K", photoboxName)
	}

	svc, err := desk.Service(ctx, "self-mini")
	if err != nil {
		t.Fatal(err)
	}
	if svc.PriceStatus != booking.PriceStatusUnverified {
		t.Errorf("seeded price_status = %q, want unverified", svc.PriceStatus)
	}
	if svc.Name != "MINI" || svc.PriceLabel() != "Rp 45.000" || svc.PrintsIncluded == nil || *svc.PrintsIncluded != 1 {
		t.Errorf("self-mini service = %+v", svc)
	}
	chat, err := desk.Service(ctx, "photographer-1h")
	if err != nil {
		t.Fatal(err)
	}
	if chat.BookingMode != booking.ModeChat || chat.PriceDisplay != booking.DisplayQuote ||
		chat.PriceStatus != booking.PriceStatusQuote || chat.PriceIDR != 350_000 {
		t.Errorf("chat quote service = %+v, want quote with internal reference 350000", chat)
	}

	// A manager edit and confirmation survive a rerun of the seed, and the
	// second seed adds no baseline rows for the already-seeded catalogue.
	rev, err := desk.CatalogRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	midi, err := desk.Service(ctx, "self-midi")
	if err != nil {
		t.Fatal(err)
	}
	edit := booking.PackageEdit{
		Name: "MIDI Baru", Description: midi.Description, PrintsIncluded: midi.PrintsIncluded,
		PriceIDR: 72_000, PricePerPerson: midi.PricePerPerson, PriceDisplay: midi.PriceDisplay,
		DurationMinutes: midi.DurationMinutes, HeadcountMin: midi.HeadcountMin, HeadcountMax: midi.HeadcountMax,
		Reason: "uji seed", Operator: "yudha", Rev: rev, Confirm: true,
	}
	if _, err := desk.EditPackage(ctx, "self-midi", edit); err != nil {
		t.Fatalf("manager edit: %v", err)
	}

	if err := bookingSeed(ctx, db); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if got := count(`SELECT COUNT(*) FROM catalog_packages WHERE name = 'MIDI Baru'`); got != 1 {
		t.Errorf("second seed overwrote the package name: %d rows named MIDI Baru", got)
	}
	midi, _ = desk.Service(ctx, "self-midi")
	if midi.PriceIDR != 72_000 || midi.PriceStatus != booking.PriceStatusVerified {
		t.Errorf("second seed reset price/status: %+v", midi)
	}
	if got := count(`SELECT COUNT(*) FROM catalog_changes WHERE kind = 'baseline'`); got != 19 {
		t.Errorf("baseline rows after reseed = %d, want 19 (no duplicates)", got)
	}
}
