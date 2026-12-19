package booking

import (
	"context"
	"errors"
	"testing"
)

// Fotografer is chat-only in the real catalogue. A resource with no online
// package must never be polled, mapped, or counted as a missing calendar: there
// are no slots for a calendar to block.
func TestChatOnlyResourcesAreNotCalendarResources(t *testing.T) {
	d, db := newDesk(t)
	ctx := context.Background()

	if _, err := db.Exec(`INSERT INTO booking_resources (id, name, created_at)
		VALUES ('fotografer', 'Fotografer', unixepoch())`); err != nil {
		t.Fatalf("seed chat resource: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO catalog_packages
		(id, group_id, name, description, order_index, created_at, updated_at)
		VALUES ('foto-chat', 'outdoor-luar', 'Fotografer Studio',
		        'Sesi foto dengan fotografer di studio', 0, unixepoch(), unixepoch())`); err != nil {
		t.Fatalf("seed chat package: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO booking_services
		(id, resource_id, name, service_line, price_idr, duration_minutes,
		 headcount_min, headcount_max, booking_mode, package_id, price_display, created_at)
		VALUES ('foto-chat', 'fotografer', 'Fotografer Studio', 'outdoor-photographer',
		        0, 60, 1, 30, 'chat', 'foto-chat', 'quote', unixepoch())`); err != nil {
		t.Fatalf("seed chat service: %v", err)
	}

	eligible, err := d.CalendarResources(ctx)
	if err != nil {
		t.Fatalf("calendar resources: %v", err)
	}
	for _, r := range eligible {
		if r.ID == "fotografer" {
			t.Fatal("chat-only Fotografer was listed as a calendar resource")
		}
	}
	var sawWeb bool
	for _, r := range eligible {
		if r.ID == "photobox" {
			sawWeb = true
		}
	}
	if !sawWeb {
		t.Fatal("a web-bookable resource disappeared from the calendar list")
	}

	ok, err := d.IsCalendarResource(ctx, "fotografer")
	if err != nil || ok {
		t.Fatalf("IsCalendarResource(fotografer) = %v, %v; want false, nil", ok, err)
	}

	err = d.SetCalendar(ctx, "fotografer", "foto@group.calendar.google.com")
	if !errors.Is(err, ErrNotCalendarResource) {
		t.Fatalf("SetCalendar(fotografer) = %v, want ErrNotCalendarResource", err)
	}
	var stored string
	db.QueryRow(`SELECT google_calendar_id FROM booking_resources WHERE id = 'fotografer'`).Scan(&stored)
	if stored != "" {
		t.Errorf("chat-only resource calendar was written: %q", stored)
	}
}
