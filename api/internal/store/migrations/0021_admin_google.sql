-- Google sign-in for the console, and live linking to Absensi admins.
--
-- Additive only. admin_sessions holds a FK into admin_credentials, so the
-- table is not rebuilt; 0011's NOT NULL lookup/hash/salt remain and a
-- Google-only row carries a random, never-shown secret that
-- password_enabled = 0 refuses regardless.
ALTER TABLE admin_credentials ADD COLUMN email TEXT
  CHECK (email IS NULL OR (email = lower(trim(email)) AND email LIKE '_%@_%._%'));
ALTER TABLE admin_credentials ADD COLUMN google_sub TEXT;
ALTER TABLE admin_credentials ADD COLUMN google_linked_at INTEGER;
ALTER TABLE admin_credentials ADD COLUMN password_enabled INTEGER NOT NULL DEFAULT 1
  CHECK (password_enabled IN (0, 1));
-- 'console': created by a person on the console or CLI (today's rows).
-- 'absensi': provisioned on Google login because the person is an active
--            Absensi ADMIN; valid only while that remains true.
ALTER TABLE admin_credentials ADD COLUMN source TEXT NOT NULL DEFAULT 'console'
  CHECK (source IN ('console', 'absensi'));
-- The Absensi account this credential is linked to. SET NULL on delete so an
-- Absensi DeleteUser is never blocked by the console; an absensi-sourced row
-- left with NULL is simply invalid from then on (see SessionForToken).
ALTER TABLE admin_credentials ADD COLUMN attendance_user_id TEXT
  REFERENCES attendance_users (id) ON DELETE SET NULL;

-- Live rows only: a disabled row keeps its email/sub for audit and must not
-- block re-inviting the same person as a new console credential.
CREATE UNIQUE INDEX idx_admin_credentials_email
  ON admin_credentials (email) WHERE email IS NOT NULL AND disabled_at IS NULL;
CREATE UNIQUE INDEX idx_admin_credentials_google_sub
  ON admin_credentials (google_sub) WHERE google_sub IS NOT NULL AND disabled_at IS NULL;
-- All rows, disabled included: one Absensi account maps to at most one
-- credential ever, so disabling it cannot be bypassed by re-provisioning.
CREATE UNIQUE INDEX idx_admin_credentials_attendance_user
  ON admin_credentials (attendance_user_id) WHERE attendance_user_id IS NOT NULL;

-- How a session was started. must_change gates password sessions only;
-- Google sessions are refused when Google login is switched off.
ALTER TABLE admin_sessions ADD COLUMN method TEXT NOT NULL DEFAULT 'password'
  CHECK (method IN ('password', 'google'));
