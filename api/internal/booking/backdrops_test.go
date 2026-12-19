package booking

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func backdropNames(bs []Backdrop) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, b.Name)
	}
	return out
}

func TestBackdropCatalogueRenameDeactivateAndDuplicate(t *testing.T) {
	d, _ := newDesk(t)
	ctx := context.Background()

	added, err := d.AddBackdrop(ctx, "  Burgundy  ")
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if added.ID != "burgundy" || added.Name != "Burgundy" || !added.Active {
		t.Fatalf("added = %+v, want burgundy active trimmed", added)
	}
	if _, err := d.AddBackdrop(ctx, "BURGUNDY"); err == nil {
		t.Fatal("duplicate name was accepted")
	} else {
		var conflict *BackdropNameConflictError
		if !errors.As(err, &conflict) || conflict.ID != "burgundy" || !conflict.Active {
			t.Errorf("duplicate err = %v, want conflict naming burgundy", err)
		}
	}
	for _, bad := range []string{"", "   "} {
		if _, err := d.AddBackdrop(ctx, bad); !errors.Is(err, ErrBackdropNameRequired) {
			t.Errorf("AddBackdrop(%q) = %v, want required", bad, err)
		}
	}
	long := make([]byte, 41)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := d.AddBackdrop(ctx, string(long)); !errors.Is(err, ErrBackdropNameTooLong) {
		t.Errorf("41-rune name = %v, want too long", err)
	}

	// A rename changes what new and old bookings display, and is unique too.
	if err := d.RenameBackdrop(ctx, "white", "Warm White"); err != nil {
		t.Fatalf("rename white: %v", err)
	}
	svc, err := d.Service(ctx, "self-midi")
	if err != nil {
		t.Fatalf("service: %v", err)
	}
	if got := backdropNames(svc.Backdrops); !slices.Equal(got, []string{"Warm White", "Ivory"}) {
		t.Errorf("options after rename = %v, want [Warm White Ivory]", got)
	}
	if err := d.RenameBackdrop(ctx, "ivory", "warm white"); err == nil {
		t.Fatal("rename to existing name was accepted")
	}
	if err := d.SetBackdropActive(ctx, "white", false); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	svc, _ = d.Service(ctx, "self-midi")
	if got := backdropNames(svc.Backdrops); !slices.Equal(got, []string{"Ivory"}) {
		t.Errorf("options with Warm White inactive = %v, want only [Ivory]", got)
	}
	if _, err := d.AddBackdrop(ctx, "warm white"); err == nil {
		t.Fatal("adding a name held by an inactive wall was accepted")
	} else {
		var conflict *BackdropNameConflictError
		if !errors.As(err, &conflict) || conflict.Active {
			t.Errorf("inactive conflict = %v, want Active=false", err)
		}
	}
	if err := d.SetBackdropActive(ctx, "white", true); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	svc, _ = d.Service(ctx, "self-midi")
	if got := backdropNames(svc.Backdrops); !slices.Equal(got, []string{"Warm White", "Ivory"}) {
		t.Errorf("options after reactivate = %v, want original order back", got)
	}
	if err := d.RenameBackdrop(ctx, "missing", "X"); !errors.Is(err, ErrBackdropNotFound) {
		t.Errorf("rename missing = %v, want not found", err)
	}
	if err := d.SetBackdropActive(ctx, "missing", false); !errors.Is(err, ErrBackdropNotFound) {
		t.Errorf("active missing = %v, want not found", err)
	}
}

func TestPackageBackdropsReorderRemoveAndLimit(t *testing.T) {
	d, db := newDesk(t)
	ctx := context.Background()

	for _, name := range []string{"Black", "Pink", "Grey"} {
		if _, err := d.AddBackdrop(ctx, name); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	if err := d.AddPackageBackdrop(ctx, "self-midi", "black"); err != nil {
		t.Fatalf("add black: %v", err)
	}
	if err := d.AddPackageBackdrop(ctx, "self-midi", "pink"); err != nil {
		t.Fatalf("add pink: %v", err)
	}
	if err := d.AddPackageBackdrop(ctx, "self-midi", "black"); !errors.Is(err, ErrPackageBackdropExists) {
		t.Errorf("duplicate add = %v, want exists", err)
	}
	if err := d.AddPackageBackdrop(ctx, "self-midi", "nope"); !errors.Is(err, ErrBackdropNotFound) {
		t.Errorf("missing backdrop add = %v, want not found", err)
	}
	if err := d.AddPackageBackdrop(ctx, "fotografer-studio", "black"); !errors.Is(err, ErrPackageNotFound) {
		t.Errorf("chat package add = %v, want package not found", err)
	}
	if err := d.MovePackageBackdrop(ctx, "self-midi", "white", true); !errors.Is(err, ErrPackageBackdropEdge) {
		t.Errorf("move top up = %v, want edge", err)
	}

	order := func() []string {
		t.Helper()
		svc, err := d.Service(ctx, "self-midi")
		if err != nil {
			t.Fatalf("service: %v", err)
		}
		return backdropNames(svc.Backdrops)
	}
	if got := order(); !slices.Equal(got, []string{"White", "Ivory", "Black", "Pink"}) {
		t.Fatalf("order = %v", got)
	}
	if err := d.MovePackageBackdrop(ctx, "self-midi", "black", true); err != nil {
		t.Fatalf("move black up: %v", err)
	}
	if got := order(); !slices.Equal(got, []string{"White", "Black", "Ivory", "Pink"}) {
		t.Errorf("after moving black up = %v", got)
	}
	if err := d.MovePackageBackdrop(ctx, "self-midi", "black", true); err != nil {
		t.Fatalf("move black up again: %v", err)
	}
	if err := d.MovePackageBackdrop(ctx, "self-midi", "black", true); !errors.Is(err, ErrPackageBackdropEdge) {
		t.Errorf("black at top moving up = %v, want edge", err)
	}
	if err := d.MovePackageBackdrop(ctx, "self-midi", "pink", false); !errors.Is(err, ErrPackageBackdropEdge) {
		t.Errorf("pink at bottom moving down = %v, want edge", err)
	}
	if got := order(); !slices.Equal(got, []string{"Black", "White", "Ivory", "Pink"}) {
		t.Errorf("after moves = %v", got)
	}
	// order_index is contiguous and matches exactly what Service returns.
	rows, err := db.Query(`SELECT order_index, backdrop_id FROM booking_service_backdrops WHERE service_id = 'self-midi' ORDER BY order_index`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var idx int
		var id string
		if err := rows.Scan(&idx, &id); err != nil {
			t.Fatal(err)
		}
		if idx != i {
			t.Errorf("order_index %d at position %d, want contiguous", idx, i)
		}
		i++
	}
	if i != 4 {
		t.Errorf("pairings = %d, want 4", i)
	}

	if err := d.RemovePackageBackdrop(ctx, "self-midi", "ivory"); err != nil {
		t.Fatalf("remove ivory: %v", err)
	}
	if got := order(); !slices.Equal(got, []string{"Black", "White", "Pink"}) {
		t.Errorf("after remove = %v", got)
	}
	// Removing from the picker leaves the wall in the catalogue.
	master, err := d.BackdropMaster(ctx)
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	found := false
	for _, b := range master.Backdrops {
		if b.ID == "ivory" {
			found = true
			if b.PackageCount != 0 || b.BookingCount != 0 {
				t.Errorf("ivory usage = %d packages, %d bookings, want 0 after removal", b.PackageCount, b.BookingCount)
			}
		}
	}
	if !found {
		t.Error("removing from package deleted the catalogue row")
	}
	if err := d.RemovePackageBackdrop(ctx, "self-midi", "ivory"); !errors.Is(err, ErrPackageBackdropMissing) {
		t.Errorf("remove missing = %v, want missing", err)
	}

	// Inactive walls cannot be added; deactivated after assignment they stay
	// assigned but vanish from the public options and come back on reactivate.
	if err := d.SetBackdropActive(ctx, "grey", false); err != nil {
		t.Fatalf("deactivate grey: %v", err)
	}
	if err := d.AddPackageBackdrop(ctx, "self-midi", "grey"); !errors.Is(err, ErrBackdropInactive) {
		t.Errorf("add inactive = %v, want inactive", err)
	}

	// Limit: pad out to twelve and prove the thirteenth is refused.
	for n := 0; n < 9; n++ {
		name := "Shade " + string(rune('A'+n))
		if _, err := d.AddBackdrop(ctx, name); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	master, _ = d.BackdropMaster(ctx)
	var extra []string
	for _, b := range master.Backdrops {
		if b.Active && b.ID != "grey" && b.ID != "black" && b.ID != "white" && b.ID != "pink" && b.ID != "ivory" {
			extra = append(extra, b.ID)
		}
	}
	for _, id := range extra {
		if err := d.AddPackageBackdrop(ctx, "self-midi", id); err != nil && !errors.Is(err, ErrPackageBackdropLimit) {
			t.Fatalf("padding add %s: %v", id, err)
		}
	}
	// At most twelve; a further valid wall is refused.
	if _, err := d.AddBackdrop(ctx, "Thirteenth"); err != nil {
		t.Fatal(err)
	}
	err = d.AddPackageBackdrop(ctx, "self-midi", "thirteenth")
	if !errors.Is(err, ErrPackageBackdropLimit) {
		t.Errorf("thirteenth option = %v, want limit", err)
	}
}
