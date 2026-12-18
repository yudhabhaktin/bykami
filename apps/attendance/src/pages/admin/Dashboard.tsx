import { useCallback, useEffect, useState } from "react";
import { api, errMessage, type Dashboard } from "../../api";

export function AdminDashboard() {
  const [data, setData] = useState<Dashboard | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      setData(await api<Dashboard>("/api/v1/admin/dashboard/today"));
      setError(null);
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 60000);
    return () => window.clearInterval(timer);
  }, [load]);

  if (error) return <p className="error">{error}</p>;
  if (!data) return <p className="muted">Memuat dashboard…</p>;

  return (
    <div className="stack">
      <div className="row between">
        <h1>Dashboard Hari Ini</h1>
        <button type="button" className="btn ghost small-btn" onClick={() => void load()}>
          Segarkan
        </button>
      </div>
      {data.outlets.length === 0 && (
        <section className="card">
          <p className="hint">Belum ada outlet aktif. Tambahkan di menu Outlet.</p>
        </section>
      )}
      {data.outlets.map((o) => (
        <section className="card" key={o.outlet_id}>
          <div className="row between">
            <div>
              <h2>{o.name}</h2>
              <div className="muted small">
                {o.code} · {o.attendance_date} · waktu lokal {o.local_time_display}
              </div>
            </div>
            <span className={`badge ${o.past_grace ? "warn" : "muted"}`}>
              {o.past_grace ? "Lewat toleransi" : "Masih dalam toleransi"}
            </span>
          </div>
          <div className="stat-grid">
            <div className="stat ok">
              <span className="muted small">Tepat waktu</span>
              <strong>{o.present_on_time}</strong>
            </div>
            <div className="stat warn">
              <span className="muted small">Terlambat</span>
              <strong>{o.late}</strong>
            </div>
            <div className="stat">
              <span className="muted small">Belum absen</span>
              <strong>{o.not_checked_in}</strong>
            </div>
            <div className="stat">
              <span className="muted small">Total staf</span>
              <strong>{o.total_assigned}</strong>
            </div>
          </div>
          {o.missing.length > 0 && (
            <div className="missing">
              <p className="eyebrow">Belum absen setelah toleransi</p>
              <ul>
                {o.missing.map((m) => (
                  <li key={m.user_id}>
                    <strong>{m.full_name || m.email}</strong>{" "}
                    <span className="muted small">{m.employee_code ? `(${m.employee_code}) ` : ""}{m.email}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </section>
      ))}
    </div>
  );
}
