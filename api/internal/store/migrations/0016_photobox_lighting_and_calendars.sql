-- A fifth photobox room, LIGHTING, plus the two columns the per-room Google
-- Calendar flow needs.
--
-- A resource used to remember only the calendar it writes to. That was enough
-- while the calendar was a hand-shared primary, but the console now creates a
-- dedicated calendar per room and must know which Google account manages it —
-- otherwise signing in with the studio account would offer the booth's rooms,
-- and clicking "Buat & Hubungkan semua" would create calendars in the wrong
-- account. `google_account` is that owner address; existing primary mappings
-- carry it in `google_calendar_id`, so copy it over before new calendar ids
-- replace those values.
--
-- `bookings.gcal_calendar_id` records which calendar a mirrored event actually
-- lives in. Without it, re-pointing a room to a new calendar would leave the
-- old event id pointing at the old calendar: the worker would think the future
-- booking was mirrored, and a later cancellation would try to delete the event
-- from the wrong calendar. The worker now moves upcoming confirmed bookings to
-- the room's new calendar and removes the old app-created event; old primary
-- manual blocks are left alone and the owner re-adds them in the new calendar.
--
-- Guarded on the existing seed so databases created from scratch (migrations
-- first, then `bykami booking seed`) get LIGHTING and its LIGHTING package from
-- the seed rather than ending up with a stray resource and no services.

ALTER TABLE booking_resources ADD COLUMN google_account TEXT NOT NULL DEFAULT '';
ALTER TABLE bookings ADD COLUMN gcal_calendar_id TEXT NOT NULL DEFAULT '';

-- Existing rows mapped to a personal primary calendar: the calendar id is the
-- account's address. Keep account ownership even after the calendar id becomes
-- a dedicated `…@group.calendar.google.com` id.
UPDATE booking_resources
   SET google_account = google_calendar_id
 WHERE google_account = ''
   AND google_calendar_id <> ''
   AND google_calendar_id NOT LIKE '%@group.calendar.google.com';

-- LIGHTING belongs to the studio account, alongside Y2K and Self photo. Its
-- calendar id starts empty on purpose: the console creates and verifies the
-- dedicated calendar when the owner runs the Google connect flow.
INSERT INTO booking_resources (id, name, google_calendar_id, google_account, active, created_at)
SELECT 'photobox-lighting', 'Photobox LIGHTING', '',
       COALESCE((SELECT google_account FROM booking_resources WHERE id = 'photobox-y2k'), ''),
       1, unixepoch()
 WHERE EXISTS (SELECT 1 FROM booking_resources WHERE id = 'photobox-y2k')
   AND NOT EXISTS (SELECT 1 FROM booking_resources WHERE id = 'photobox-lighting');

-- LIGHTING is the same 10-minute, 1–5 person, 2-strip 2R package as Y2K at
-- Rp. 30.000 per person. The row is only inserted alongside the guarded
-- resource above; a fresh seed creates both.
INSERT INTO booking_services
  (id, resource_id, name, service_line, description, price_idr, price_per_person,
   duration_minutes, buffer_minutes, headcount_min, headcount_max, order_index,
   booking_mode, active, created_at)
SELECT 'photobox-lighting', 'photobox-lighting', 'LIGHTING', 'photobox',
       '2 strip print 2R tiap orang', 30000, 1, 10, 20, 1, 5,
       COALESCE((SELECT MAX(order_index) + 1 FROM booking_services WHERE service_line = 'photobox'), 0),
       'web', 1, unixepoch()
 WHERE EXISTS (SELECT 1 FROM booking_resources WHERE id = 'photobox-lighting')
   AND NOT EXISTS (SELECT 1 FROM booking_services WHERE id = 'photobox-lighting');

-- Every already-mirrored booking remembers the calendar its event was written
-- to, so re-pointing a room can move the event instead of orphaning its id.
UPDATE bookings
   SET gcal_calendar_id = COALESCE(
         (SELECT r.google_calendar_id FROM booking_resources r WHERE r.id = bookings.resource_id),
         '')
 WHERE gcal_event_id IS NOT NULL
   AND gcal_event_id <> ''
   AND gcal_calendar_id = '';
