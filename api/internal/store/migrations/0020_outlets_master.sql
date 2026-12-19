-- Attendance, booking (per-outlet prices) and booths share one outlet master.
ALTER TABLE attendance_outlets RENAME TO outlets;

-- Rollback aid: the previous binary reads attendance_outlets (check-in, lists).
-- A view keeps those reads working after a binary rollback; outlet *writes*
-- from the old binary would fail, which is acceptable for a short rollback.
-- Dropped by a later migration once this release is settled.
CREATE VIEW attendance_outlets AS SELECT * FROM outlets;
