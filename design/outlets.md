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

## Console access and booking rooms

Migration 0029 adds two independent relationships. Neither is populated during
migration. A global manager makes both selections in the console.

* In **Outlet → Ruang booking**, select active rooms. Saving moves checked
  rooms to this outlet and clears this outlet’s unchecked mappings.
  A room has one nullable `booking_resources.outlet_id`. Global users retain
  access to unmapped rooms. Outlet managers see only active calendar rooms
  mapped to their outlets. Moving a room changes access to its existing bookings.
* In **Staf → Akses outlet (konsol)**, select outlets for an active STAFF
  person. Each change to `outlet_grants` records the actor and outlet in
  `attendance_audit_logs` as `console_grant.add` or `console_grant.remove`.
  The primary key permits one role per person, app and outlet. The console
  recognizes only `console/manager`. Future apps must validate their own roles.

**Manajer outlet** uses Google and can open Booking, Outlet and Staf. Each
request checks live grants. Global credentials and active Absensi ADMIN access
take precedence. Removing the final grant ends scoped access on the next
request. Deactivating a person suspends their grants. Deleting them cascades
to their grants. A disabled console credential still blocks sign-in.

Staff visibility follows shift and legacy assignments. Shared staff retain
their other outlets’ assignments, and only a manager covering all assignments
can change status or revoke access. Admins, grant holders and global console
accounts are read-only for outlet managers. Outlet deletion is blocked while
grants, room mappings or booth records reference it.
