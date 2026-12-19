-- Pricing master data: brand-level catalogue, offers, audit history and
-- booking price snapshots.
--
-- `booking_services` is the sellable offer (this package, in this room, at this
-- price). `catalog_packages` is what a customer reads (name, description,
-- prints, group/order) and `catalog_groups` is the heading/note hierarchy shared
-- by the landing page, booking page and admin. The canonical package ids are
-- the existing 19 booking service ids so bookings, backdrops, rooms and
-- calendars keep pointing at the same rows.
--
-- booking_services can never be rebuilt: bookings holds a foreign key into it.
-- So the only schema change here is additive columns, and the rules that may
-- change later live in triggers (which can be dropped and recreated) rather
-- than new table CHECKs (which would be permanent and are tested by SQLite
-- against existing rows at ALTER time). The backfill runs before the triggers
-- are created, so a production database with existing offers and bookings
-- migrates in one pass.

CREATE TABLE catalog_groups (
  id          TEXT    PRIMARY KEY,
  parent_id   TEXT    REFERENCES catalog_groups (id),
  name        TEXT    NOT NULL,
  note        TEXT    NOT NULL DEFAULT '',
  order_index INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,

  CONSTRAINT catalog_groups_id_is_a_slug
    CHECK (id <> '' AND id NOT GLOB '*[^a-z0-9-]*'),
  CONSTRAINT catalog_groups_name_fits
    CHECK (length(name) BETWEEN 1 AND 40),
  CONSTRAINT catalog_groups_note_fits
    CHECK (length(note) <= 160),
  CONSTRAINT catalog_groups_not_own_parent
    CHECK (parent_id IS NULL OR parent_id <> id)
) STRICT;

CREATE TABLE catalog_packages (
  id              TEXT    PRIMARY KEY,
  group_id        TEXT    NOT NULL REFERENCES catalog_groups (id),
  name            TEXT    NOT NULL,
  description     TEXT    NOT NULL DEFAULT '',
  prints_included INTEGER,
  order_index     INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,

  CONSTRAINT catalog_packages_id_is_a_slug
    CHECK (id <> '' AND id NOT GLOB '*[^a-z0-9-]*'),
  CONSTRAINT catalog_packages_name_fits
    CHECK (length(name) BETWEEN 1 AND 40),
  CONSTRAINT catalog_packages_description_fits
    CHECK (length(description) <= 200),
  CONSTRAINT catalog_packages_prints_sane
    CHECK (prints_included IS NULL OR prints_included BETWEEN 0 AND 50)
) STRICT;

CREATE INDEX idx_catalog_packages_group
  ON catalog_packages (group_id, order_index);

-- Append-only audit log. MAX(id) is the catalog revision shown in admin and
-- carried by the API so landing builds can tell which revision they rendered.
-- Nothing points at this table; the foreign keys go the other way.
CREATE TABLE catalog_changes (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          INTEGER NOT NULL,
  operator    TEXT    NOT NULL,
  package_id  TEXT    REFERENCES catalog_packages (id),
  service_id  TEXT    REFERENCES booking_services (id),
  kind        TEXT    NOT NULL,
  before_json TEXT    NOT NULL DEFAULT '{}',
  after_json  TEXT    NOT NULL DEFAULT '{}',
  reason      TEXT    NOT NULL DEFAULT '',

  CONSTRAINT catalog_changes_kind_known
    CHECK (kind IN ('baseline', 'price', 'confirm', 'details', 'order', 'active')),
  CONSTRAINT catalog_changes_json_valid
    CHECK (json_valid(before_json) AND json_valid(after_json)),
  CONSTRAINT catalog_changes_reason_fits
    CHECK (length(reason) <= 200),
  CONSTRAINT catalog_changes_price_rows_name_a_service
    CHECK (kind NOT IN ('baseline', 'price', 'confirm') OR service_id IS NOT NULL)
) STRICT;

CREATE INDEX idx_catalog_changes_service
  ON catalog_changes (service_id, id DESC);

-- booking_services becomes the offer. Additive only.
ALTER TABLE booking_services ADD COLUMN package_id TEXT REFERENCES catalog_packages (id);
ALTER TABLE booking_services ADD COLUMN price_display TEXT NOT NULL DEFAULT 'shown';

CREATE INDEX idx_booking_services_package
  ON booking_services (package_id);

-- The price agreed when the booking was taken. Never read back through the
-- current offer price, so a later price edit cannot reprice history.
ALTER TABLE bookings ADD COLUMN price_idr INTEGER;
ALTER TABLE bookings ADD COLUMN price_per_person INTEGER;
ALTER TABLE bookings ADD COLUMN total_idr INTEGER;

-- Seed the brand catalogue only into a database that already has booking
-- services (an existing deployment's shape). A fresh database runs migrations
-- before `bykami booking seed`, so its catalogue and baseline rows come from
-- that seed instead; that keeps this migration a no-op on an empty database
-- and keeps admin edits safe across restarts.
WITH groups (id, parent_id, name, note, order_index) AS (
  VALUES
    ('self-photo', NULL, 'Self Photo', '', 0),
    ('photobox', NULL, 'Photobox', 'Harga photobox berlaku per orang.', 1),
    ('pas-foto', NULL, 'Pas Foto', '', 2),
    ('outdoor', NULL, 'Foto & Video', '', 3)
)
INSERT INTO catalog_groups (id, parent_id, name, note, order_index, created_at)
SELECT id, parent_id, name, note, order_index, unixepoch()
FROM groups
WHERE EXISTS (SELECT 1 FROM booking_services);

WITH groups (id, parent_id, name, note, order_index) AS (
  VALUES
    ('self-basic', 'self-photo', 'Basic', '', 0),
    ('self-motif', 'self-photo', 'Motif', '', 1),
    ('outdoor-studio', 'outdoor', 'Di studio', '', 0),
    ('outdoor-luar', 'outdoor', 'Luar studio', 'Untuk sesi outdoor, tanyakan harga sesuai kebutuhanmu lewat WhatsApp.', 1)
)
INSERT INTO catalog_groups (id, parent_id, name, note, order_index, created_at)
SELECT id, parent_id, name, note, order_index, unixepoch()
FROM groups
WHERE EXISTS (SELECT 1 FROM booking_services);

WITH packages (id, group_id, name, description, prints_included, order_index) AS (
  VALUES
    ('self-mini', 'self-basic', 'MINI', 'Untuk berdua', 1, 0),
    ('self-midi', 'self-basic', 'MIDI', 'Untuk grup kecil', 2, 1),
    ('self-maxi', 'self-basic', 'MAXI', 'Untuk grup', 2, 2),
    ('self-big-maxi', 'self-basic', 'BIG MAXI', 'Untuk rombongan', 3, 3),
    ('motif-midi', 'self-motif', 'MOTIF MIDI', 'Background bermotif, 2 print 4R.', 2, 0),
    ('motif-family', 'self-motif', 'MOTIF FAMILY', 'Background bermotif, 2 print 4R.', 2, 1),
    ('motif-squad', 'self-motif', 'MOTIF SQUAD', 'Background bermotif, 3 print 4R.', 3, 2),
    ('photobox-y2k', 'photobox', 'Y2K', '2 strip print 2R tiap orang', 2, 0),
    ('photobox-vintage', 'photobox', 'Vintage', '2 strip print 2R tiap orang', 2, 1),
    ('photobox-maroon', 'photobox', 'Maroon', '2 strip print 2R tiap orang', 2, 2),
    ('photobox-lighting', 'photobox', 'LIGHTING', '2 strip print 2R tiap orang', 2, 3),
    ('pas-formal', 'pas-foto', 'Pas Foto (close up)', 'Maksimal 10x take, 1 print 4R (bisa custom ukuran), 1 file edit.', 1, 0),
    ('pas-marry-me', 'pas-foto', 'Marry Me (pas foto)', 'Maksimal 20x take, 1 background, 2 print 4R, 6 file edit.', 2, 1),
    ('pas-kedinasan', 'pas-foto', 'Pas Foto Nikah Dinas', '2 background, 5 print 4R (bisa custom ukuran), maksimal 10 file.', 5, 2),
    ('fotografer-studio', 'outdoor-studio', 'Fotografer Studio', 'Sesi foto dengan fotografer di studio', NULL, 0),
    ('photographer-1h', 'outdoor-luar', 'Fotografer 1 Jam', 'Maksimal 1 jam, semua file diedit, gratis 2 print 4R.', 2, 0),
    ('photographer-90m', 'outdoor-luar', 'Fotografer 1,5 Jam', 'Maksimal 1,5 jam, semua file diedit, gratis 4 print 4R.', 4, 1),
    ('photographer-3h', 'outdoor-luar', 'Fotografer 3 Jam', 'Maksimal 3 jam, semua file diedit, gratis 1 print 10R berpigura.', 1, 2),
    ('videographer-3h', 'outdoor-luar', 'Videografer 3 Jam', 'Maksimal 3 jam, hasil edit 2–4 menit.', NULL, 3)
)
INSERT INTO catalog_packages (id, group_id, name, description, prints_included, order_index, created_at, updated_at)
SELECT id, group_id, name, description, prints_included, order_index, unixepoch(), unixepoch()
FROM packages
WHERE EXISTS (SELECT 1 FROM booking_services);

-- Any unexpected service row (one outside the 19 canonical ids) still gets a
-- package of the same id in the group matching its service_line, so the
-- package_id backfill can never leave a NULL behind and trigger creation is
-- safe. Names/descriptions are clipped to the catalogue's own limits.
INSERT INTO catalog_packages
  (id, group_id, name, description, prints_included, order_index, created_at, updated_at)
SELECT s.id,
       CASE s.service_line
         WHEN 'self-photo' THEN 'self-basic'
         WHEN 'photobox' THEN 'photobox'
         WHEN 'pas-foto' THEN 'pas-foto'
         ELSE 'outdoor-luar'
       END,
       substr(CASE WHEN trim(s.name) = '' THEN s.id ELSE trim(s.name) END, 1, 40),
       substr(COALESCE(s.description, ''), 1, 200),
       NULL,
       COALESCE(s.order_index, 0),
       unixepoch(),
       unixepoch()
FROM booking_services s
WHERE NOT EXISTS (SELECT 1 FROM catalog_packages p WHERE p.id = s.id);

UPDATE booking_services
   SET package_id = id
 WHERE package_id IS NULL
   AND EXISTS (SELECT 1 FROM catalog_packages p WHERE p.id = booking_services.id);

UPDATE booking_services
   SET price_display = CASE WHEN booking_mode = 'chat' THEN 'quote' ELSE 'shown' END;

-- Snapshot every existing booking from the service it was made against. A
-- booking with a missing service (impossible under the FK, guarded anyway)
-- keeps NULL rather than failing the migration.
UPDATE bookings
   SET price_idr = (SELECT s.price_idr FROM booking_services s WHERE s.id = bookings.service_id),
       price_per_person = (SELECT s.price_per_person FROM booking_services s WHERE s.id = bookings.service_id),
       total_idr = (SELECT CASE
                           WHEN s.price_per_person <> 0
                             THEN s.price_idr * COALESCE(bookings.headcount, 0)
                           ELSE s.price_idr
                         END
                      FROM booking_services s WHERE s.id = bookings.service_id)
 WHERE price_idr IS NULL;

-- Baseline history for every existing offer. `baseline` deliberately does not
-- count as owner confirmation (see the price/confirm rows admin writes later).
INSERT INTO catalog_changes
  (at, operator, package_id, service_id, kind, before_json, after_json, reason)
SELECT unixepoch(), 'system', s.package_id, s.id, 'baseline', '{}',
       json_object(
         'package_id', s.package_id,
         'service_id', s.id,
         'group_id', p.group_id,
         'name', p.name,
         'description', p.description,
         'prints_included', p.prints_included,
         'price_idr', s.price_idr,
         'price_per_person', s.price_per_person,
         'price_display', s.price_display,
         'duration_minutes', s.duration_minutes,
         'buffer_minutes', s.buffer_minutes,
         'headcount_min', s.headcount_min,
         'headcount_max', s.headcount_max,
         'booking_mode', s.booking_mode,
         'service_line', s.service_line,
         'order_index', p.order_index,
         'active', s.active
       ),
       'Harga awal seed (PDF/YouCanBook.me) — belum dikonfirmasi'
FROM booking_services s
JOIN catalog_packages p ON p.id = s.package_id
WHERE s.package_id IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM catalog_changes c
     WHERE c.service_id = s.id AND c.kind = 'baseline'
  );

-- Triggers last, after the backfill has made every existing row valid. These
-- are the rules that may change later; a CHECK on booking_services could never
-- be altered without rebuilding a table bookings depends on.
CREATE TRIGGER booking_services_shape_insert
BEFORE INSERT ON booking_services
WHEN NEW.package_id IS NULL
  OR NEW.price_display NOT IN ('shown', 'quote')
  OR NEW.price_idr < 0
  OR (NEW.price_display = 'shown' AND NEW.price_idr = 0)
  OR (NEW.price_display = 'quote' AND NEW.booking_mode <> 'chat')
BEGIN
  SELECT RAISE(ABORT, 'constraint failed: booking_services_shape');
END;

CREATE TRIGGER booking_services_shape_update
BEFORE UPDATE ON booking_services
WHEN NEW.package_id IS NULL
  OR NEW.price_display NOT IN ('shown', 'quote')
  OR NEW.price_idr < 0
  OR (NEW.price_display = 'shown' AND NEW.price_idr = 0)
  OR (NEW.price_display = 'quote' AND NEW.booking_mode <> 'chat')
BEGIN
  SELECT RAISE(ABORT, 'constraint failed: booking_services_shape');
END;

CREATE TRIGGER bookings_price_snapshot
BEFORE INSERT ON bookings
WHEN NEW.price_idr IS NULL
  OR NEW.price_per_person IS NULL
  OR NEW.total_idr IS NULL
BEGIN
  SELECT RAISE(ABORT, 'constraint failed: bookings_price_snapshot');
END;
