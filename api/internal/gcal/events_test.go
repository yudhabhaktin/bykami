package gcal

import (
	"context"
	"testing"
	"time"
)

func TestListEventsPaginatesAndKeepsOnlyOpaqueEvents(t *testing.T) {
	g := newGoogle(t)
	g.eventListPages = []string{
		`{"nextPageToken":"p2","items":[
			{"id":"evt_booking","status":"confirmed","start":{"dateTime":"2026-12-20T14:00:00+07:00"},"end":{"dateTime":"2026-12-20T14:30:00+07:00"}},
			{"id":"evt_cancelled","status":"cancelled","start":{"dateTime":"2026-12-20T14:00:00+07:00"},"end":{"dateTime":"2026-12-20T14:30:00+07:00"}},
			{"id":"evt_free","status":"confirmed","transparency":"transparent","start":{"dateTime":"2026-12-20T15:00:00+07:00"},"end":{"dateTime":"2026-12-20T16:00:00+07:00"}},
			{"id":"evt_holiday","status":"confirmed","start":{"date":"2026-12-21"},"end":{"date":"2026-12-22"}}
		]}`,
		`{"items":[
			{"id":"evt_manual","status":"confirmed","start":{"dateTime":"2026-12-20T16:00:00+07:00"},"end":{"dateTime":"2026-12-20T17:00:00+07:00"}},
			{"id":"evt_bad","status":"confirmed","start":{"dateTime":"not-a-time"},"end":{"dateTime":"2026-12-20T17:00:00+07:00"}}
		]}`,
	}
	c := g.client(t)
	from := time.Date(2026, 12, 20, 0, 0, 0, 0, time.FixedZone("WIB", 7*3600))
	to := from.AddDate(0, 0, 2)

	got, err := c.ListEvents(context.Background(), "studio@gmail.com", from, to)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("events = %+v, want booking, holiday and manual only", got)
	}
	if got[0].ID != "evt_booking" || !got[0].StartsAt.Equal(from.Add(14*time.Hour)) {
		t.Errorf("first = %+v, want evt_booking at 14:00 WIB", got[0])
	}
	// All-day dates mean midnight-to-midnight WIB, not UTC.
	wib := time.FixedZone("WIB", 7*3600)
	wantHoliday := time.Date(2026, 12, 21, 0, 0, 0, 0, wib).UTC()
	if got[1].ID != "evt_holiday" || !got[1].StartsAt.Equal(wantHoliday) || !got[1].EndsAt.Equal(wantHoliday.Add(24*time.Hour)) {
		t.Errorf("holiday = %+v, want WIB midnight on 21 Dec", got[1])
	}
	if got[2].ID != "evt_manual" {
		t.Errorf("manual event = %+v", got[2])
	}

	q := g.eventListQuery
	if g.eventListCalls != 2 {
		t.Errorf("calls = %d, want 2 pages", g.eventListCalls)
	}
	if q.Get("singleEvents") != "true" || q.Get("orderBy") != "startTime" || q.Get("showDeleted") != "false" {
		t.Errorf("list query = %v, want expanded single events, not deleted", q)
	}
	if q.Get("timeMin") == "" || q.Get("timeMax") == "" {
		t.Errorf("list query lacks window: %v", q)
	}
}

func TestListEventsReportsAFailure(t *testing.T) {
	// Token endpoint refuses, so the client never gets to the calendar list.
	g := newGoogle(t)
	g.tokenRefuses = true
	c := g.client(t)
	_, err := c.ListEvents(context.Background(), "studio@gmail.com", time.Now(), time.Now().Add(time.Hour))
	if err == nil {
		t.Fatal("ListEvents succeeded with a refused token")
	}
	// A malformed body must surface as an error rather than an empty list.
	g2 := newGoogle(t)
	g2.eventListPages = []string{`not json`}
	if _, err := g2.client(t).ListEvents(context.Background(), "studio@gmail.com", time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("ListEvents accepted a non-JSON body")
	}
}
