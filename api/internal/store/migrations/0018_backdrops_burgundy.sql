-- Replace Duck Egg with Burgundy for the self-photo backdrop picker while
-- keeping the old backdrop row so bookings already taken against Duck Egg stay
-- readable.
--
-- Guarded on the existing seed, like 0016: a database created from scratch runs
-- migrations first and gets Burgundy from the seed catalogue instead of a stray
-- backdrop with no packages.
INSERT INTO booking_backdrops (id, name, active, created_at)
SELECT 'burgundy', 'Burgundy', 1, unixepoch()
 WHERE EXISTS (SELECT 1 FROM booking_services WHERE id = 'self-mini')
   AND NOT EXISTS (SELECT 1 FROM booking_backdrops WHERE id = 'burgundy')
   AND NOT EXISTS (SELECT 1 FROM booking_backdrops WHERE lower(name) = 'burgundy');

-- Move the Self photo packages from Duck Egg to Burgundy at the same position
-- in the picker, then retire Duck Egg from the catalogue. The old backdrop row
-- is kept inactive (never deleted) so old bookings still join to "Duck Egg".
INSERT OR REPLACE INTO booking_service_backdrops (service_id, backdrop_id, order_index)
SELECT service_id, 'burgundy', order_index
  FROM booking_service_backdrops
 WHERE backdrop_id = 'duck-egg'
   AND service_id IN ('self-mini', 'self-midi', 'self-maxi', 'self-big-maxi')
   AND EXISTS (SELECT 1 FROM booking_backdrops WHERE id = 'burgundy');

DELETE FROM booking_service_backdrops
 WHERE backdrop_id = 'duck-egg'
   AND service_id IN ('self-mini', 'self-midi', 'self-maxi', 'self-big-maxi')
   AND EXISTS (SELECT 1 FROM booking_backdrops WHERE id = 'burgundy');

UPDATE booking_backdrops
   SET active = 0
 WHERE id = 'duck-egg'
   AND NOT EXISTS (SELECT 1 FROM booking_service_backdrops WHERE backdrop_id = 'duck-egg');
