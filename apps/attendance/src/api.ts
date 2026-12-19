// Types mirroring the Go API's JSON (snake_case), the fetch wrapper, and the
// pure helpers the UI shares.

export interface User {
  id: string;
  email: string;
  full_name: string;
  employee_code: string;
  role: "STAFF" | "ADMIN";
  status: "PENDING" | "ACTIVE" | "DISABLED";
  outlet_ids: string[];
  /** Shifts the admin assigned; an active assigned shift grants the outlet. */
  shift_ids: string[];
  has_attendance?: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface AuthConfig {
  google_oauth: boolean;
  dev_login: boolean;
}

export interface Outlet {
  id: string;
  code: string;
  name: string;
  address: string;
  latitude: number;
  longitude: number;
  radius_meters: number;
  max_accuracy_meters: number;
  timezone: string;
  shift_start_time: string;
  grace_minutes: number;
  checkin_open_before_minutes: number;
  checkin_close_after_minutes: number;
  require_checkout: boolean;
  is_active: boolean;
  /** Populated on admin outlet responses. */
  shifts?: Shift[];
}

/** One recurring shift of an outlet. Days use ISO weekdays 1=Mon … 7=Sun. */
export interface Shift {
  id: string;
  outlet_id: string;
  name: string;
  start_time: string;
  end_time: string;
  grace_minutes: number;
  days: number[];
  is_active: boolean;
}

/**
 * One selectable check-in coverage on the staff home: a single assigned
 * shift that runs today, or the "Semua shift" full-day combo over all of
 * them (earliest start to latest end).
 */
export interface ShiftOption {
  shift_ids: string[];
  name: string;
  start_time: string;
  end_time: string;
  grace_minutes: number;
  is_combo: boolean;
  attendance_date: string;
  shift_start_utc: string;
  window_open_utc: string;
  window_close_utc: string;
  grace_deadline_utc: string;
  in_window: boolean;
  is_late: boolean;
  late_minutes: number;
}

export interface LogItem {
  id: string;
  user_id: string;
  staff_name: string;
  email: string;
  employee_code: string;
  outlet_id: string;
  outlet_name: string;
  outlet_code: string;
  shift_label: string;
  attendance_date: string;
  check_type: "CHECK_IN" | "CHECK_OUT";
  server_timestamp_utc: string;
  local_time_display: string;
  is_late: boolean;
  late_minutes: number;
  distance_meters: number;
  gps_accuracy_meters: number;
  latitude: number;
  longitude: number;
  suspicious_flags: string[];
  has_flags: boolean;
  photo_status: "AVAILABLE" | "DELETED";
  photo_expires_at: string;
  camera_facing?: string;
}

export interface Receipt {
  id: string;
  outlet_id: string;
  outlet_name: string;
  shift_label: string;
  attendance_date: string;
  check_type: "CHECK_IN" | "CHECK_OUT";
  server_timestamp_utc: string;
  local_time_display: string;
  distance_meters: number;
  gps_accuracy_meters: number;
  is_late: boolean;
  late_minutes: number;
  photo_status: "AVAILABLE" | "DELETED";
  photo_expires_at: string;
  suspicious_flags?: string[];
}

export type TodayOutlet = Omit<Outlet, "shifts"> & {
  shifts: ShiftOption[];
  check_in: LogItem | null;
  check_out: LogItem | null;
};

export interface StaffToday {
  server_time: string;
  user: User;
  outlets: TodayOutlet[];
}

export interface MissingStaff {
  user_id: string;
  full_name: string;
  employee_code: string;
  email: string;
}

export interface DashboardOutlet {
  outlet_id: string;
  code: string;
  name: string;
  attendance_date: string;
  total_assigned: number;
  present_on_time: number;
  late: number;
  not_checked_in: number;
  past_grace: boolean;
  missing: MissingStaff[];
  grace_deadline_utc: string;
  local_time_display: string;
}

export interface Dashboard {
  generated_at: string;
  outlets: DashboardOutlet[];
}

export interface CleanupResult {
  id: string;
  trigger_type: string;
  dry_run: boolean;
  scanned_count: number;
  deleted_count: number;
  failed_count: number;
  duration_ms: number;
  error_sample?: string;
}

export interface CleanupRun {
  id: string;
  started_at: string;
  finished_at?: string;
  trigger_type: string;
  dry_run: boolean;
  scanned_count: number;
  deleted_count: number;
  failed_count: number;
  duration_ms: number;
  error_sample?: string;
}

export interface OutboxRow {
  id: string;
  attendance_log_id: string;
  channel: string;
  status: "PENDING" | "SENT" | "FAILED";
  attempt_count: number;
  next_retry_at: string;
  last_error?: string;
  sent_at?: string;
}

export interface ListResponse<T> {
  items: T[];
  total?: number;
  limit?: number;
  offset?: number;
}

export class ApiError extends Error {
  status: number;
  code: string;
  details?: Record<string, unknown>;
  constructor(status: number, code: string, message: string, details?: Record<string, unknown>) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

interface RequestOptions {
  method?: string;
  json?: unknown;
  body?: BodyInit;
  headers?: Record<string, string>;
}

async function toApiError(res: Response): Promise<ApiError> {
  let code = `HTTP_${res.status}`;
  let message = res.statusText || "Permintaan gagal.";
  let details: Record<string, unknown> | undefined;
  try {
    const body = (await res.json()) as { error?: { code?: string; message?: string; details?: Record<string, unknown> } };
    if (body.error) {
      code = body.error.code ?? code;
      message = body.error.message ?? message;
      details = body.error.details;
    }
  } catch {
    /* not JSON */
  }
  return new ApiError(res.status, code, message, details);
}

export async function api<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = (opts.method ?? "GET").toUpperCase();
  const headers: Record<string, string> = { ...(opts.headers ?? {}) };
  let body = opts.body;
  if (opts.json !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.json);
  }
  if (method !== "GET" && method !== "HEAD") headers["X-Requested-With"] = "fetch";
  const res = await fetch(path, { method, headers, body, credentials: "same-origin" });
  if (res.status === 204) return undefined as T;
  if (!res.ok) throw await toApiError(res);
  const ct = res.headers.get("content-type") ?? "";
  if (ct.includes("application/json")) return (await res.json()) as T;
  return (await res.text()) as unknown as T;
}

export async function fetchPhoto(id: string, admin: boolean): Promise<Blob> {
  const path = admin ? `/api/v1/admin/attendance/${id}/photo` : `/api/v1/attendance/${id}/photo`;
  const res = await fetch(path, { credentials: "same-origin" });
  if (!res.ok) throw await toApiError(res);
  return res.blob();
}

export async function fetchReceiptPhoto(id: string): Promise<Blob> {
  // The signed-in staff member's own receipt uses the same owner/admin route.
  return fetchPhoto(id, false);
}

// ---- shared helpers ----

/** Haversine distance in metres — the same formula the server enforces. */
export function distanceMeters(lat1: number, lon1: number, lat2: number, lon2: number): number {
  const R = 6371000;
  const toRad = (deg: number) => (deg * Math.PI) / 180;
  const dLat = toRad(lat2 - lat1);
  const dLon = toRad(lon2 - lon1);
  const a = Math.sin(dLat / 2) ** 2 + Math.cos(toRad(lat1)) * Math.cos(toRad(lat2)) * Math.sin(dLon / 2) ** 2;
  return 2 * R * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
}

export function formatLocal(iso: string, timeZone: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat("id-ID", {
      timeZone,
      day: "numeric",
      month: "short",
      year: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(d);
  } catch {
    return d.toLocaleString("id-ID");
  }
}

export function formatClock(iso: string, timeZone: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat("id-ID", { timeZone, hour: "2-digit", minute: "2-digit", hour12: false }).format(d);
  } catch {
    return d.toLocaleTimeString("id-ID");
  }
}

export function formatDateOnly(iso: string, timeZone: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat("id-ID", { timeZone, day: "numeric", month: "short", year: "numeric" }).format(d);
  } catch {
    return d.toLocaleDateString("id-ID");
  }
}

export function todayISODate(timeZone: string): string {
  // en-CA gives YYYY-MM-DD.
  try {
    return new Intl.DateTimeFormat("en-CA", { timeZone, year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date());
  } catch {
    return new Date().toISOString().slice(0, 10);
  }
}

export function statusLabel(checkType: string, isLate: boolean, lateMinutes: number): string {
  if (checkType === "CHECK_OUT") return "CHECK-OUT";
  return isLate ? `TERLAMBAT +${lateMinutes} mnt` : "TEPAT WAKTU";
}

export function errMessage(e: unknown): string {
  if (e instanceof ApiError) return `${e.message} (${e.code})`;
  if (e instanceof Error) return e.message;
  return "Terjadi kesalahan.";
}
