import { useCallback, useEffect, useMemo, useState } from "react";
import { api, errMessage, type ListResponse, type LogItem, type Outlet, type User } from "../../api";
import { PhotoModal } from "../../components/PhotoModal";

interface Filters {
  dateFrom: string;
  dateTo: string;
  outletId: string;
  userId: string;
  status: string;
  hasFlags: string;
}

const EMPTY_FILTERS: Filters = { dateFrom: "", dateTo: "", outletId: "", userId: "", status: "", hasFlags: "" };
const PAGE_SIZE = 50;

function filterParams(f: Filters): URLSearchParams {
  const p = new URLSearchParams();
  if (f.dateFrom) p.set("date_from", f.dateFrom);
  if (f.dateTo) p.set("date_to", f.dateTo);
  if (f.outletId) p.set("outlet_id", f.outletId);
  if (f.userId) p.set("user_id", f.userId);
  if (f.status) p.set("status", f.status);
  if (f.hasFlags) p.set("has_flags", f.hasFlags);
  return p;
}

export function AdminAttendance() {
  const [filters, setFilters] = useState<Filters>(EMPTY_FILTERS);
  const [offset, setOffset] = useState(0);
  const [items, setItems] = useState<LogItem[]>([]);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [outlets, setOutlets] = useState<Outlet[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [photoItem, setPhotoItem] = useState<LogItem | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    void (async () => {
      try {
        const [o, u] = await Promise.all([
          api<{ items: Outlet[] }>("/api/v1/admin/outlets"),
          api<{ items: User[] }>("/api/v1/admin/users"),
        ]);
        setOutlets(o.items ?? []);
        setUsers(u.items ?? []);
      } catch {
        /* filters still work without option lists */
      }
    })();
  }, []);

  // Notification deep link: /admin/attendance?open=<id> opens the photo modal.
  useEffect(() => {
    const open = new URLSearchParams(window.location.search).get("open");
    if (!open) return;
    void api<LogItem>(`/api/v1/admin/attendance/${encodeURIComponent(open)}`)
      .then(setPhotoItem)
      .catch(() => undefined);
  }, []);

  const queryString = useMemo(() => {
    const p = filterParams(filters);
    p.set("limit", String(PAGE_SIZE));
    p.set("offset", String(offset));
    return p.toString();
  }, [filters, offset]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await api<ListResponse<LogItem>>(`/api/v1/admin/attendance?${queryString}`);
      setItems(data.items ?? []);
      setTotal(data.total ?? 0);
      setError(null);
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setLoading(false);
    }
  }, [queryString]);

  useEffect(() => {
    void load();
  }, [load]);

  const exportHref = `/api/v1/admin/attendance/export?${filterParams(filters).toString()}`;

  const setFilter = (patch: Partial<Filters>) => {
    setFilters((f) => ({ ...f, ...patch }));
    setOffset(0);
  };

  return (
    <div className="stack">
      <div className="row between">
        <h1>Log Kehadiran</h1>
        <a className="btn ghost small-btn" href={exportHref} download>
          Ekspor CSV
        </a>
      </div>

      <section className="card filters">
        <label>
          Dari
          <input type="date" value={filters.dateFrom} onChange={(e) => setFilter({ dateFrom: e.target.value })} />
        </label>
        <label>
          Sampai
          <input type="date" value={filters.dateTo} onChange={(e) => setFilter({ dateTo: e.target.value })} />
        </label>
        <label>
          Outlet
          <select value={filters.outletId} onChange={(e) => setFilter({ outletId: e.target.value })}>
            <option value="">Semua</option>
            {outlets.map((o) => (
              <option key={o.id} value={o.id}>
                {o.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          Staf
          <select value={filters.userId} onChange={(e) => setFilter({ userId: e.target.value })}>
            <option value="">Semua</option>
            {users.map((u) => (
              <option key={u.id} value={u.id}>
                {u.full_name || u.email}
              </option>
            ))}
          </select>
        </label>
        <label>
          Status
          <select value={filters.status} onChange={(e) => setFilter({ status: e.target.value })}>
            <option value="">Semua</option>
            <option value="ON_TIME">Tepat waktu</option>
            <option value="LATE">Terlambat</option>
          </select>
        </label>
        <label>
          Tanda
          <select value={filters.hasFlags} onChange={(e) => setFilter({ hasFlags: e.target.value })}>
            <option value="">Semua</option>
            <option value="1">Ada tanda</option>
            <option value="0">Tanpa tanda</option>
          </select>
        </label>
      </section>

      {error && <p className="error">{error}</p>}

      <section className="card flush">
        <div className="table-wrap">
          <div className="table records-table">
            <div className="tr th">
              <span>Tanggal</span>
              <span>Staf</span>
              <span>Outlet</span>
              <span>Shift</span>
              <span>Waktu (lokal)</span>
              <span>Status</span>
              <span>Telat</span>
              <span>Jarak / akurasi</span>
              <span>Tanda</span>
              <span>Foto</span>
            </div>
            {items.map((it) => (
              <div className="tr" key={it.id}>
                <span data-label="Tanggal">{it.attendance_date}</span>
                <span data-label="Staf" className="cell-primary">
                  {it.staff_name || it.email}
                  <small className="muted"> {it.employee_code}</small>
                </span>
                <span data-label="Outlet">{it.outlet_name}</span>
                <span data-label="Shift">{it.shift_label || "—"}</span>
                <span data-label="Waktu (lokal)">{it.local_time_display}</span>
                <span data-label="Status">
                  <span className={`badge ${it.check_type === "CHECK_OUT" ? "muted" : it.is_late ? "warn" : "ok"}`}>
                    {it.check_type === "CHECK_OUT" ? "CHECK-OUT" : it.is_late ? "TERLAMBAT" : "TEPAT"}
                  </span>
                </span>
                <span data-label="Telat">{it.late_minutes || "—"}</span>
                <span data-label="Jarak / akurasi">
                  {it.distance_meters.toFixed(1)} m / ±{it.gps_accuracy_meters.toFixed(1)} m
                </span>
                <span data-label="Tanda">
                  {it.has_flags
                    ? it.suspicious_flags.map((f) => (
                        <span className="badge warn" key={f} title={f}>
                          {f.split("_")[0]}
                        </span>
                      ))
                    : "—"}
                </span>
                <span className="cell-actions">
                  {it.photo_status === "AVAILABLE" ? (
                    <button type="button" className="btn ghost small-btn" onClick={() => setPhotoItem(it)}>
                      Lihat
                    </button>
                  ) : (
                    <span className="muted small">Kedaluwarsa</span>
                  )}
                </span>
              </div>
            ))}
            {!loading && items.length === 0 && <p className="hint pad">Tidak ada data untuk filter ini.</p>}
          </div>
        </div>
        <div className="row between pad">
          <span className="muted small">
            {total} catatan · menampilkan {items.length ? offset + 1 : 0}–{offset + items.length}
          </span>
          <div className="row gap">
            <button
              type="button"
              className="btn ghost small-btn"
              disabled={offset === 0}
              onClick={() => setOffset((v) => Math.max(0, v - PAGE_SIZE))}
            >
              Sebelumnya
            </button>
            <button
              type="button"
              className="btn ghost small-btn"
              disabled={offset + PAGE_SIZE >= total}
              onClick={() => setOffset((v) => v + PAGE_SIZE)}
            >
              Berikutnya
            </button>
          </div>
        </div>
      </section>

      {photoItem && <PhotoModal item={photoItem} admin onClose={() => setPhotoItem(null)} />}
    </div>
  );
}
