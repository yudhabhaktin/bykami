-- Two Google account calendars, shared by their rooms.
--
-- The owner uses exactly two calendars: boothbykami@gmail.com for the three
-- photobox booths (Vintage, Maroon, LIGHTING) and kamistudiobykami@gmail.com
-- for the studio (Y2K and Self photo). A room belongs to a Google account and
-- reads/writes that account's primary calendar; rooms on the same account share
-- one calendar. The per-room dedicated calendars introduced alongside LIGHTING
-- are not part of the operating model.
--
-- Existing rooms mapped to a dedicated calendar are re-pointed at the account
-- primary. bookings.gcal_calendar_id is deliberately left on the old value so
-- the worker's Unmirrored queue notices the mismatch and moves future mirrored
-- events to the shared calendar (and deletes the old app-created event). Old
-- dedicated calendars are left in Google for the owner to delete; nothing here
-- touches their events.
UPDATE booking_resources
   SET google_calendar_id = 'boothbykami@gmail.com',
       google_account = 'boothbykami@gmail.com'
 WHERE id IN ('photobox-lighting', 'photobox-maroon', 'photobox-vintage');

UPDATE booking_resources
   SET google_calendar_id = 'kamistudiobykami@gmail.com',
       google_account = 'kamistudiobykami@gmail.com'
 WHERE id IN ('photobox-y2k', 'self-photo');
