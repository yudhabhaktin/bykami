package attendance

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The console reads through the exported LogFilter and the same service
// methods the PWA uses. Date/outlet/user filters, order and limit/offset
// validation must stay identical.
func TestExportedLogFilterOrderAndLimit(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, staffSess, outlet, staff := e.setup(false)
	photo := testJPEG(t, 400, 400)

	e.setClock(time.Date(2026, 12, 18, 4, 32, 0, 0, time.UTC))
	first := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))
	e.setClock(time.Date(2026, 12, 19, 4, 10, 0, 0, time.UTC))
	staffSess = e.mustLogin(GoogleIdentity{Sub: "sub-staff", Email: "staff@example.com", Name: "Staf Satu", EmailVerified: true})
	second := decodeReceipt(t, e.checkIn(staffSess, outlet, testOutletLat, testOutletLng, 20, photo, nil))

	items, total, err := e.svc.Logs(ctx, LogFilter{
		DateFrom: "2026-12-18", DateTo: "2026-12-18",
		OutletID: outlet.ID, UserID: staff.ID,
	}, 0, -1)
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != first.ID {
		t.Fatalf("filtered Logs = %d %v %v", total, items, err)
	}

	items, total, err = e.svc.Logs(ctx, LogFilter{}, 999, -1)
	if err != nil || total != 2 || len(items) != 2 || items[0].ID != second.ID || items[1].ID != first.ID {
		t.Fatalf("unfiltered Logs = %d %v %v", total, items, err)
	}

	got, err := e.svc.LogByID(ctx, first.ID)
	if err != nil || got.ID != first.ID || got.OutletID != outlet.ID || got.UserID != staff.ID {
		t.Fatalf("LogByID = %+v %v", got, err)
	}
	if _, err := e.svc.LogByID(ctx, "missing"); err == nil {
		t.Fatal("missing LogByID succeeded")
	}

	data, mime, err := e.svc.GetPhotoForAdmin(ctx, first.ID)
	if err != nil || len(data) == 0 || mime != "image/jpeg" {
		t.Fatalf("GetPhotoForAdmin = %d %q %v", len(data), mime, err)
	}
	if _, _, err := e.svc.GetPhotoForAdmin(ctx, "missing"); err == nil {
		t.Fatal("missing GetPhotoForAdmin succeeded")
	}

	var csv strings.Builder
	if err := e.svc.ExportCSV(ctx, LogFilter{DateFrom: "2026-12-18", DateTo: "2026-12-18"}, &csv); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(csv.String(), "\ufeff") || !strings.Contains(csv.String(), "2026-12-18") || strings.Contains(csv.String(), "2026-12-19") {
		t.Fatal("ExportCSV missing BOM or date filter")
	}
}
