package store

import (
	"database/sql"
	"io/fs"
	"sort"
	"strings"
	"testing"
)

func openPrePricingDB(t *testing.T) *sql.DB {
	t.Helper()
	return openBeforeMigration(t, "0019_")
}

func openBeforeMigration(t *testing.T, prefix string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	for _, name := range names {
		if name >= "migrations/"+prefix {
			break
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (name, applied_at) VALUES (?, 1)`, name); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestPricingMigrationBackfillsExistingSeededDatabase(t *testing.T) {
	db := openPrePricingDB(t)
	defer db.Close()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("setup %q: %v", query, err)
		}
	}
	exec(`INSERT INTO booking_resources (id, name, google_calendar_id, created_at)
	      VALUES ('self-photo', 'Self photo', 'studio@group.calendar.google.com', 1),
	             ('photographer', 'Fotografer', '', 1)`)

	type oldService struct {
		id, resource, line string
		price              int64
		perPerson          int
		mode               string
	}
	old := []oldService{
		{"self-mini", "self-photo", "self-photo", 45000, 0, "web"},
		{"self-midi", "self-photo", "self-photo", 70000, 0, "web"},
		{"self-maxi", "self-photo", "self-photo", 95000, 0, "web"},
		{"self-big-maxi", "self-photo", "self-photo", 165000, 0, "web"},
		{"motif-midi", "self-photo", "self-photo", 80000, 0, "web"},
		{"motif-family", "self-photo", "self-photo", 120000, 0, "web"},
		{"motif-squad", "self-photo", "self-photo", 180000, 0, "web"},
		{"photobox-y2k", "self-photo", "photobox", 30000, 1, "web"},
		{"photobox-vintage", "self-photo", "photobox", 25000, 1, "web"},
		{"photobox-maroon", "self-photo", "photobox", 25000, 1, "web"},
		{"photobox-lighting", "self-photo", "photobox", 30000, 1, "web"},
		{"pas-formal", "self-photo", "pas-foto", 50000, 1, "web"},
		{"pas-marry-me", "self-photo", "pas-foto", 90000, 0, "web"},
		{"pas-kedinasan", "self-photo", "pas-foto", 250000, 0, "web"},
		{"fotografer-studio", "photographer", "outdoor-photographer", 0, 0, "chat"},
		{"photographer-1h", "photographer", "outdoor-photographer", 350000, 0, "chat"},
		{"photographer-90m", "photographer", "outdoor-photographer", 500000, 0, "chat"},
		{"photographer-3h", "photographer", "outdoor-photographer", 850000, 0, "chat"},
		{"videographer-3h", "photographer", "videographer", 650000, 0, "chat"},
		// An unexpected existing row outside the 19 canonical ids.
		{"foto-lama", "self-photo", "outdoor-photographer", 123000, 0, "web"},
	}
	for i, s := range old {
		exec(`INSERT INTO booking_services
		      (id, resource_id, name, service_line, description, price_idr, price_per_person,
		       duration_minutes, buffer_minutes, headcount_min, headcount_max, order_index,
		       booking_mode, created_at)
		      VALUES (?, ?, ?, ?, ?, ?, ?, 10, 0, 1, 5, ?, ?, 1)`,
			s.id, s.resource, s.id, s.line, "desc "+s.id, s.price, s.perPerson, i, s.mode)
	}
	exec(`INSERT INTO bookings
	      (id, resource_id, service_id, starts_at, ends_at, headcount, name, phone, created_at)
	      VALUES ('bk-per', 'self-photo', 'photobox-y2k', 1000, 2000, 3, 'Rina', '+62811', 1),
	             ('bk-flat', 'self-photo', 'self-mini', 3000, 4000, 2, 'Sari', '+62812', 1)`)
	exec(`INSERT INTO booking_backdrops (id, name, active, created_at)
	      VALUES ('white', 'White', 1, 1)`)
	exec(`INSERT INTO booking_service_backdrops (service_id, backdrop_id, order_index)
	      VALUES ('self-mini', 'white', 0)`)
	exec(`INSERT INTO booking_calendar_busy (resource_id, starts_at, ends_at)
	      VALUES ('self-photo', 1, 2)`)
	exec(`INSERT INTO booking_calendar_sync (resource_id, fetched_at, window_from, window_to, error)
	      VALUES ('self-photo', 1, 0, 2, '')`)

	if err := migrate(db); err != nil {
		t.Fatalf("migrate 0019: %v", err)
	}

	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("scalar %q: %v", query, err)
		}
		return n
	}
	if got := scalar(`SELECT COUNT(*) FROM schema_migrations WHERE name = 'migrations/0019_catalog_pricing.sql'`); got != 1 {
		t.Fatalf("0019 recorded %d times", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_groups`); got != 8 {
		t.Errorf("catalog groups = %d, want 8", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_packages`); got != 20 {
		t.Errorf("catalog packages = %d, want 20 (19 canonical + fallback)", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_services WHERE package_id IS NULL`); got != 0 {
		t.Errorf("%d booking_services still have NULL package_id", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_services WHERE package_id <> id`); got != 0 {
		t.Errorf("%d booking_services package_id differs from id", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_services WHERE price_display = 'quote'`); got != 5 {
		t.Errorf("quote offers = %d, want 5", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_services WHERE booking_mode = 'chat' AND price_display = 'quote'`); got != 5 {
		t.Errorf("chat quote offers = %d, want 5", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_services WHERE booking_mode = 'web' AND price_display = 'shown'`); got != 15 {
		t.Errorf("web shown offers = %d, want 15", got)
	}

	// Fallback package for the unexpected row maps its service_line to a group.
	var fallbackGroup, fallbackName string
	if err := db.QueryRow(`SELECT group_id, name FROM catalog_packages WHERE id = 'foto-lama'`).
		Scan(&fallbackGroup, &fallbackName); err != nil {
		t.Fatalf("fallback package: %v", err)
	}
	if fallbackGroup != "outdoor-luar" || fallbackName != "foto-lama" {
		t.Errorf("fallback package = %q/%q, want outdoor-luar/foto-lama", fallbackGroup, fallbackName)
	}

	// Existing bookings get snapshots from their service.
	type snap struct {
		price, per, total int
	}
	readSnap := func(id string) snap {
		var s snap
		if err := db.QueryRow(`SELECT price_idr, price_per_person, total_idr FROM bookings WHERE id = ?`, id).
			Scan(&s.price, &s.per, &s.total); err != nil {
			t.Fatalf("snapshot %s: %v", id, err)
		}
		return s
	}
	if got := readSnap("bk-per"); got.price != 30000 || got.per != 1 || got.total != 90000 {
		t.Errorf("per-person snapshot = %+v, want 30000/1/90000", got)
	}
	if got := readSnap("bk-flat"); got.price != 45000 || got.per != 0 || got.total != 45000 {
		t.Errorf("flat snapshot = %+v, want 45000/0/45000", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM bookings WHERE price_idr IS NULL OR price_per_person IS NULL OR total_idr IS NULL`); got != 0 {
		t.Errorf("%d bookings still have NULL snapshot", got)
	}

	// One baseline audit row per service, none of which count as verified.
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes WHERE kind = 'baseline'`); got != 20 {
		t.Errorf("baseline rows = %d, want 20", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes WHERE operator = 'system' AND reason LIKE '%belum dikonfirmasi%'`); got != 20 {
		t.Errorf("system baseline rows = %d, want 20", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes WHERE kind IN ('price', 'confirm')`); got != 0 {
		t.Errorf("migration created %d verification rows, want 0", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes WHERE NOT json_valid(before_json) OR NOT json_valid(after_json)`); got != 0 {
		t.Errorf("%d catalog_changes have invalid JSON", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes WHERE after_json LIKE '%"price_idr":30000%'`); got == 0 {
		t.Error("baseline after_json does not carry the initial price")
	}

	// Unrelated master/calendar data survived.
	if got := scalar(`SELECT COUNT(*) FROM booking_service_backdrops WHERE service_id = 'self-mini' AND backdrop_id = 'white'`); got != 1 {
		t.Errorf("backdrop assignment rows = %d, want 1", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM booking_calendar_sync WHERE resource_id = 'self-photo'`); got != 1 {
		t.Errorf("calendar sync rows = %d, want 1", got)
	}

	// Triggers are live after backfill.
	_, err := db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, price_display, created_at)
		VALUES ('bad', 'self-photo', 'Bad', 'self-photo', 10000, 0, 10, 0, 1, 1, 'web', 'shown', 1)`)
	if !IsConstraint(err) || !strings.Contains(err.Error(), "booking_services_shape") {
		t.Errorf("missing package trigger err = %v", err)
	}
	_, err = db.Exec(`UPDATE booking_services SET price_display = 'quote' WHERE id = 'self-mini'`)
	if !IsConstraint(err) || !strings.Contains(err.Error(), "booking_services_shape") {
		t.Errorf("quote-on-web update err = %v", err)
	}
	_, err = db.Exec(`INSERT INTO bookings
		(id, resource_id, service_id, starts_at, ends_at, headcount, name, phone, created_at)
		VALUES ('bk-bad', 'self-photo', 'self-mini', 1, 2, 1, 'A', '+62813', 1)`)
	if !IsConstraint(err) || !strings.Contains(err.Error(), "bookings_price_snapshot") {
		t.Errorf("booking snapshot trigger err = %v", err)
	}
	// A valid update still passes the update trigger.
	if _, err := db.Exec(`UPDATE booking_services SET price_idr = 47000 WHERE id = 'self-mini'`); err != nil {
		t.Errorf("valid update after migration: %v", err)
	}

	// Re-running migrate is a no-op (schema_migrations guard).
	before := scalar(`SELECT COUNT(*) FROM schema_migrations`)
	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := scalar(`SELECT COUNT(*) FROM catalog_changes`); got != 20 {
		t.Errorf("catalog_changes after repeat migrate = %d, want 20", got)
	}
	if got := scalar(`SELECT COUNT(*) FROM schema_migrations`); got != before {
		t.Errorf("schema_migrations after repeat = %d, want %d", got, before)
	}
}

func TestFreshDatabaseLeavesCatalogForSeed(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"catalog_groups", "catalog_packages", "catalog_changes"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s has %d rows on a fresh migration, want 0 (seed populates it)", table, n)
		}
	}
	// The triggers exist immediately, before any seed inserts.
	_, err = db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, price_per_person,
		 duration_minutes, buffer_minutes, headcount_min, headcount_max,
		 booking_mode, price_display, created_at)
		VALUES ('x', 'x', 'X', 'self-photo', 10000, 0, 10, 0, 1, 1, 'web', 'shown', 1)`)
	if !IsConstraint(err) {
		t.Errorf("fresh DB booking_services insert err = %v, want constraint", err)
	}
}
