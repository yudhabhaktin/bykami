# Shared outlet master

The admin console edits the shared profile at `/outlets`. Both admin interfaces use
`attendance.Service` for outlet CRUD. Keep profile writes there until a second
application needs to write profiles. At that point, extract shared profile access
into `internal/outlets` and keep attendance settings in `attendance`.

## Column ownership

| Owner | Columns and tables | Contract |
| --- | --- | --- |
| Shared profile | `outlets.id`, `code`, `name`, `address`, `latitude`, `longitude`, `timezone`, `is_active`, `created_at`, `updated_at` | All apps may read these fields. Use `id` for foreign keys. Treat `code` as the stable cross-app key. Never repurpose either identifier. |
| Absensi | `radius_meters`, `max_accuracy_meters`, `checkin_open_before_minutes`, `checkin_close_after_minutes`, `require_checkout`, legacy `shift_start_time` and `grace_minutes` | Only Absensi may read or write these fields. Other apps must not read them or add app-specific columns to `outlets`. |
| Absensi scheduling | `attendance_shifts`, `attendance_shift_staff`, `attendance_outlet_assignments` | Shifts supersede the legacy timing fields. Staffing assignments describe attendance duties only. |
| Each future app | One `outlet_apps` row per `(outlet_id, app)` | The app owns its settings schema and enabled state. |

## Future writers

Choose a stable slug of 2–32 lowercase ASCII letters, digits or hyphens, starting
with a letter. The reserved names are `absensi`, `attendance` and `console`.
Create a row only when the owning app writes its configuration. Migration 0028
seeds no installations.

Upsert by `(outlet_id, app)`. Store a JSON object in `settings` with a `v` key
whose version and upgrades the app manages. Write `enabled`, Unix seconds in
`updated_at` and the acting identity's ID in `updated_by` on each change.
Keep device and installation records in app-owned tables with
`outlet_id REFERENCES outlets(id)`. Keep people and permissions separate from
settings. An installation grants no access.

The console reads only installation metadata. Even a disabled row prevents
outlet deletion. Deactivate the outlet to retain its history.
