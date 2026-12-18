import { useEffect, useState } from "react";
import { ApiError, fetchPhoto, formatLocal, type LogItem } from "../api";

interface Props {
  item: LogItem;
  admin: boolean;
  onClose: () => void;
}

function deletedText(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return new Intl.DateTimeFormat("id-ID", { dateStyle: "long", timeStyle: "short" }).format(d);
}

/**
 * Photo viewer with the server-recorded metadata overlaid in the modal UI.
 * Staff see their own photo through /attendance/{id}/photo; admins may use the
 * admin route. The image is fetched as a blob so auth headers/cookies apply and
 * the URL is revoked when the modal closes.
 */
export function PhotoModal({ item, admin, onClose }: Props) {
  const [url, setUrl] = useState<string | null>(null);
  const [expired, setExpired] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let alive = true;
    let objectUrl: string | null = null;
    setLoading(true);
    setError(null);
    setExpired(false);
    setUrl(null);
    fetchPhoto(item.id, admin)
      .then((blob) => {
        if (!alive) return;
        objectUrl = URL.createObjectURL(blob);
        setUrl(objectUrl);
      })
      .catch((e: unknown) => {
        if (!alive) return;
        if (e instanceof ApiError && (e.code === "PHOTO_EXPIRED" || e.status === 410)) {
          setExpired(true);
        } else {
          setError(e instanceof Error ? e.message : "Gagal memuat foto.");
        }
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [item.id, admin]);

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="row between">
          <h2>Foto Absensi</h2>
          <button type="button" className="btn ghost" onClick={onClose} aria-label="Tutup">
            Tutup
          </button>
        </div>
        <div className="photo-stage">
          {loading && <p className="muted">Memuat foto…</p>}
          {expired && (
            <p className="error">
              Foto sudah dihapus otomatis pada {deletedText(item.photo_expires_at)} (retensi 7 hari).
            </p>
          )}
          {error && <p className="error">{error}</p>}
          {url && (
            <>
              <img className="photo-full" src={url} alt={`Foto ${item.staff_name}`} />
              <div className="photo-overlay">
                <span>🕒 {item.local_time_display}</span>
                <span>🏪 {item.outlet_name}</span>
                <span>📍 {item.latitude.toFixed(6)}, {item.longitude.toFixed(6)}</span>
                <span>📏 {item.distance_meters.toFixed(1)} m · ±{item.gps_accuracy_meters.toFixed(1)} m</span>
              </div>
            </>
          )}
        </div>
        <div className="meta-grid">
          <div>
            <span className="muted small">Staf</span>
            <strong>
              {item.staff_name || item.email} {item.employee_code ? `(${item.employee_code})` : ""}
            </strong>
          </div>
          <div>
            <span className="muted small">Waktu (server, lokal outlet)</span>
            <strong>{item.local_time_display}</strong>
          </div>
          <div>
            <span className="muted small">Status</span>
            <strong>
              {item.check_type === "CHECK_OUT" ? "Check-out" : item.is_late ? `Terlambat +${item.late_minutes} mnt` : "Tepat waktu"}
            </strong>
          </div>
          <div>
            <span className="muted small">Status foto</span>
            <strong>
              {item.photo_status === "AVAILABLE" ? `Tersedia hingga ${formatLocal(item.photo_expires_at, "Asia/Jakarta")}` : "Sudah dihapus"}
            </strong>
          </div>
          {item.suspicious_flags.length > 0 && (
            <div className="span-2">
              <span className="muted small">Tanda heuristik (informasi)</span>
              <div className="row gap wrap">
                {item.suspicious_flags.map((f) => (
                  <span className="badge warn" key={f}>
                    {f}
                  </span>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
