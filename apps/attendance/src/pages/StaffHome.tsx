import { useCallback, useEffect, useState } from "react";
import { api, errMessage, formatClock, formatLocal, type Receipt, type StaffToday, type User } from "../api";
import { CaptureFlow } from "../components/CaptureFlow";

function statusLine(isLate: boolean, lateMinutes: number, checkType: string): string {
  if (checkType === "CHECK_OUT") return "Absen keluar";
  return isLate ? `Terlambat +${lateMinutes} menit` : "Tepat waktu";
}

function ReceiptCard({ receipt, onClose }: { receipt: Receipt; onClose: () => void }) {
  return (
    <section className="card receipt">
      <p className="eyebrow">Absensi tercatat</p>
      <h2>{receipt.check_type === "CHECK_OUT" ? "Absen keluar berhasil" : "Absen masuk berhasil"}</h2>
      <div className="receipt-time">{receipt.local_time_display}</div>
      <p className={receipt.is_late ? "badge warn" : "badge ok"}>
        {statusLine(receipt.is_late, receipt.late_minutes, receipt.check_type)}
      </p>
      <dl className="kv">
        <div>
          <dt>Outlet</dt>
          <dd>{receipt.outlet_name}</dd>
        </div>
        <div>
          <dt>Jarak / akurasi</dt>
          <dd>
            {receipt.distance_meters.toFixed(1)} m · ±{receipt.gps_accuracy_meters.toFixed(1)} m
          </dd>
        </div>
        <div>
          <dt>Waktu server (UTC)</dt>
          <dd>{receipt.server_timestamp_utc}</dd>
        </div>
        <div>
          <dt>Foto kedaluwarsa</dt>
          <dd>
            {formatLocal(receipt.photo_expires_at, "Asia/Jakarta")} (7 hari, otomatis dihapus)
          </dd>
        </div>
      </dl>
      {receipt.suspicious_flags && receipt.suspicious_flags.length > 0 && (
        <div className="row gap wrap">
          {receipt.suspicious_flags.map((f) => (
            <span className="badge warn" key={f}>
              {f}
            </span>
          ))}
        </div>
      )}
      <button type="button" className="btn" onClick={onClose}>
        Selesai
      </button>
    </section>
  );
}

export function StaffHome({ user, onNavigate }: { user: User; onNavigate: (path: string) => void }) {
  const [today, setToday] = useState<StaffToday | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<string>("");
  const [receipt, setReceipt] = useState<Receipt | null>(null);
  const [checkoutOpen, setCheckoutOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      const data = await api<StaffToday>("/api/v1/staff/today");
      setToday(data);
      setError(null);
      setSelected((cur) => (cur && data.outlets.some((o) => o.id === cur) ? cur : (data.outlets[0]?.id ?? "")));
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  if (error) {
    return (
      <section className="card">
        <p className="error">{error}</p>
        <button type="button" className="btn" onClick={() => void load()}>
          Coba lagi
        </button>
      </section>
    );
  }
  if (!today) return <p className="muted">Memuat…</p>;

  if (today.outlets.length === 0) {
    return (
      <section className="card">
        <h2>Belum ada outlet</h2>
        <p className="hint">Akun Anda belum ditugaskan ke outlet mana pun. Hubungi admin.</p>
      </section>
    );
  }

  const outlet = today.outlets.find((o) => o.id === selected) ?? today.outlets[0];
  if (!outlet) return null;
  const shift = outlet.shift;

  return (
    <div className="stack">
      <section className="hero-card">
        <div className="row between">
          <div>
            <p className="eyebrow">Halo, {user.full_name || user.email}</p>
            <h1>{outlet.name}</h1>
            <p className="muted small">
              {outlet.code} {outlet.address ? `· ${outlet.address}` : ""}
            </p>
          </div>
          <span className={`badge ${shift.in_window ? "ok" : "muted"}`}>{shift.in_window ? "Jendela shift buka" : "Di luar jendela"}</span>
        </div>
        <div className="hero-grid">
          <div>
            <span className="muted small">Shift mulai</span>
            <strong>{outlet.shift_start_time}</strong>
          </div>
          <div>
            <span className="muted small">Jendela absen</span>
            <strong>
              {formatClock(shift.window_open_utc, outlet.timezone)} – {formatClock(shift.window_close_utc, outlet.timezone)}
            </strong>
          </div>
          <div>
            <span className="muted small">Batas toleransi</span>
            <strong>+{outlet.grace_minutes} mnt</strong>
          </div>
          <div>
            <span className="muted small">Waktu server</span>
            <strong>{formatClock(today.server_time, outlet.timezone)}</strong>
          </div>
        </div>
      </section>

      {today.outlets.length > 1 && (
        <div className="row gap wrap">
          {today.outlets.map((o) => (
            <button
              key={o.id}
              type="button"
              className={`chip ${o.id === outlet.id ? "active" : ""}`}
              onClick={() => {
                setSelected(o.id);
                setCheckoutOpen(false);
              }}
            >
              {o.name}
            </button>
          ))}
        </div>
      )}

      {receipt && <ReceiptCard receipt={receipt} onClose={() => setReceipt(null)} />}

      {!receipt && outlet.check_in === null && (
        <>
          {!shift.in_window && (
            <p className="notice warn">
              Sekarang di luar jendela shift: buka {formatClock(shift.window_open_utc, outlet.timezone)} –{" "}
              {formatClock(shift.window_close_utc, outlet.timezone)} ({outlet.timezone}). Absensi akan ditolak server.
            </p>
          )}
          <CaptureFlow
            key={`in-${outlet.id}`}
            outlet={outlet}
            mode="check_in"
            onDone={(r) => {
              setReceipt(r);
              void load();
            }}
          />
        </>
      )}

      {!receipt && outlet.check_in !== null && (
        <section className="card">
          <div className="row between">
            <span className="badge ok">Sudah absen masuk</span>
            <span className="muted small">{outlet.check_in.local_time_display}</span>
          </div>
          <p className="hint">
            {statusLine(outlet.check_in.is_late, outlet.check_in.late_minutes, "CHECK_IN")} ·{" "}
            {outlet.check_in.distance_meters.toFixed(1)} m dari outlet · ±{outlet.check_in.gps_accuracy_meters.toFixed(1)} m
          </p>
          <p className="hint small">
            Foto tersedia sampai {formatLocal(outlet.check_in.photo_expires_at, outlet.timezone)}.
          </p>
          <div className="row gap wrap">
            <button type="button" className="btn ghost" onClick={() => onNavigate("/history")}>
              Lihat riwayat
            </button>
            {outlet.require_checkout && outlet.check_out === null && !checkoutOpen && (
              <button type="button" className="btn" onClick={() => setCheckoutOpen(true)}>
                Absen Keluar
              </button>
            )}
          </div>
          {outlet.check_out !== null && (
            <p className="hint">
              Absen keluar: {outlet.check_out.local_time_display} ({outlet.check_out.distance_meters.toFixed(1)} m)
            </p>
          )}
        </section>
      )}

      {!receipt && outlet.check_in !== null && outlet.require_checkout && outlet.check_out === null && checkoutOpen && (
        <CaptureFlow
          key={`out-${outlet.id}`}
          outlet={outlet}
          mode="check_out"
          onDone={(r) => {
            setCheckoutOpen(false);
            setReceipt(r);
            void load();
          }}
        />
      )}
    </div>
  );
}
