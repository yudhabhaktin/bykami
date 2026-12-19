import { useEffect, useRef, useState, type ReactNode } from "react";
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

/** House-style inline icon (Lucide geometry, 1.8 stroke) for the photo overlay. */
function MetaIcon({ children }: { children: ReactNode }) {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      {children}
    </svg>
  );
}

/**
 * Photo viewer with the server-recorded metadata overlaid in the modal UI.
 * Staff see their own photo through /attendance/{id}/photo; admins may use the
 * admin route. The image is fetched as a blob so auth headers/cookies apply and
 * the URL is revoked when the modal closes. Escape closes, Tab stays inside,
 * and focus returns to the trigger on close.
 */
export function PhotoModal({ item, admin, onClose }: Props) {
  const [url, setUrl] = useState<string | null>(null);
  const [expired, setExpired] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const dialogRef = useRef<HTMLDivElement | null>(null);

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

  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const node = dialogRef.current;
    node?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
        return;
      }
      if (e.key !== "Tab" || !node) return;
      const focusables = Array.from(
        node.querySelectorAll<HTMLElement>(
          'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
        ),
      ).filter((el) => !el.hasAttribute("disabled") && el.getClientRects().length > 0);
      if (focusables.length === 0) return;
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      if (!first || !last) return;
      if (e.shiftKey && (document.activeElement === first || document.activeElement === node)) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      previous?.focus?.();
    };
  }, [onClose]);

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="photo-modal-title" onClick={onClose}>
      <div className="modal" ref={dialogRef} tabIndex={-1} onClick={(e) => e.stopPropagation()}>
        <div className="row between">
          <h2 id="photo-modal-title">Foto Absensi</h2>
          <button type="button" className="btn ghost small-btn" onClick={onClose} aria-label="Tutup foto">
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
                <span>
                  <MetaIcon>
                    <circle cx="12" cy="12" r="10" />
                    <polyline points="12 6 12 12 16 14" />
                  </MetaIcon>
                  {item.local_time_display}
                </span>
                <span>
                  <MetaIcon>
                    <path d="M3 9l1.5-5h15L21 9" />
                    <path d="M4 9v10a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9" />
                    <path d="M9 21v-6h6v6" />
                  </MetaIcon>
                  {item.outlet_name}
                </span>
                <span>
                  <MetaIcon>
                    <path d="M20 10c0 6-8 12-8 12s-8-6-8-12a8 8 0 0 1 16 0Z" />
                    <circle cx="12" cy="10" r="3" />
                  </MetaIcon>
                  {item.latitude.toFixed(6)}, {item.longitude.toFixed(6)}
                </span>
                <span>
                  <MetaIcon>
                    <path d="M21.3 15.3a2.4 2.4 0 0 1 0 3.4l-2.6 2.6a2.4 2.4 0 0 1-3.4 0L2.7 8.7a2.41 2.41 0 0 1 0-3.4l2.6-2.6a2.41 2.41 0 0 1 3.4 0Z" />
                    <path d="m14.5 12.5 2-2" />
                    <path d="m11.5 9.5 2-2" />
                    <path d="m8.5 6.5 2-2" />
                    <path d="m17.5 15.5 2-2" />
                  </MetaIcon>
                  {item.distance_meters.toFixed(1)} m · ±{item.gps_accuracy_meters.toFixed(1)} m
                </span>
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
              {item.check_type === "CHECK_OUT"
                ? "Check-out"
                : item.is_late
                  ? `Terlambat +${item.late_minutes} mnt`
                  : "Tepat waktu"}
            </strong>
          </div>
          <div>
            <span className="muted small">Status foto</span>
            <strong>
              {item.photo_status === "AVAILABLE"
                ? `Tersedia hingga ${formatLocal(item.photo_expires_at, "Asia/Jakarta")}`
                : "Sudah dihapus"}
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
