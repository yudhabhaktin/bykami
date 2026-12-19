package main

import (
	"context"
	"slices"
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
