import { useCallback, useEffect, useState } from "react";
import { api, errMessage, type ListResponse, type LogItem } from "../api";
import { PhotoModal } from "../components/PhotoModal";

export function HistoryPage() {
  const [items, setItems] = useState<LogItem[] | null>(null);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [photoItem, setPhotoItem] = useState<LogItem | null>(null);

  const load = useCallback(async () => {
    try {
      const data = await api<ListResponse<LogItem>>("/api/v1/staff/history?limit=50");
      setItems(data.items ?? []);
      setTotal(data.total ?? 0);
      setError(null);
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  if (error) return <p className="error">{error}</p>;
  if (!items) return <p className="muted">Memuat riwayat…</p>;

  return (
    <div className="stack">
      <div className="row between">
        <h1>Riwayat Absensi</h1>
        <span className="muted small">{total} catatan</span>
      </div>
      {items.length === 0 && (
        <section className="card">
          <p className="hint">Belum ada absensi tercatat.</p>
        </section>
      )}
      {items.map((it) => (
        <article className="card history-item" key={it.id}>
          <div className="row between">
            <div>
              <strong>{it.attendance_date}</strong>
              <div className="muted small">
                {it.outlet_name}
                {it.shift_label ? ` · ${it.shift_label}` : ""} · {it.check_type === "CHECK_OUT" ? "Keluar" : "Masuk"}
              </div>
            </div>
            <span className={`badge ${it.check_type === "CHECK_OUT" ? "muted" : it.is_late ? "warn" : "ok"}`}>
              {it.check_type === "CHECK_OUT" ? "CHECK-OUT" : it.is_late ? `TERLAMBAT +${it.late_minutes}` : "TEPAT WAKTU"}
            </span>
          </div>
          <div className="muted small">
            {it.local_time_display} · {it.distance_meters.toFixed(1)} m · ±{it.gps_accuracy_meters.toFixed(1)} m
          </div>
          <div className="row between">
            {it.photo_status === "AVAILABLE" ? (
              <button type="button" className="btn ghost small-btn" onClick={() => setPhotoItem(it)}>
                Lihat foto
              </button>
            ) : (
              <span className="muted small">Foto sudah dihapus otomatis</span>
            )}
            {it.has_flags && (
              <span className="badge warn" title={it.suspicious_flags.join(", ")}>
                {it.suspicious_flags.length} tanda
              </span>
            )}
          </div>
        </article>
      ))}
      {photoItem && <PhotoModal item={photoItem} admin={false} onClose={() => setPhotoItem(null)} />}
    </div>
  );
}
