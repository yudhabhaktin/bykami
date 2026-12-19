import { useCallback, useEffect, useState } from "react";
import {
  api,
  errMessage,
  formatClock,
  formatLocal,
  type Outlet,
  type Receipt,
  type ShiftOption,
  type StaffToday,
  type TodayOutlet,
  type User,
} from "../api";
import { CaptureFlow } from "../components/CaptureFlow";

function statusLine(isLate: boolean, lateMinutes: number, checkType: string): string {
  if (checkType === "CHECK_OUT") return "Absen keluar";
  return isLate ? `Terlambat +${lateMinutes} menit` : "Tepat waktu";
}

function optionKey(o: ShiftOption): string {
  return [...o.shift_ids].sort().join(",");
}

/** TodayOutlet with the shift options stripped for the capture form. */
type BaseOutlet = Omit<Outlet, "shifts">;

function baseOutlet(o: TodayOutlet): BaseOutlet {
  const { shifts: _shifts, ...rest } = o;
  return rest;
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
        {receipt.shift_label && (
          <div>
            <dt>Shift</dt>
            <dd>{receipt.shift_label}</dd>
          </div>
        )}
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

/** One selectable coverage (a shift or the "Semua shift" combo). */
function ShiftOptionCard({
  outlet,
  option,
  expanded,
  onPick,
  onCancel,
  onDone,
}: {
  outlet: BaseOutlet;
  option: ShiftOption;
  expanded: boolean;
  onPick: () => void;
  onCancel: () => void;
  onDone: (r: Receipt) => void;
}) {
  const tz = outlet.timezone;
  const open = formatClock(option.window_open_utc, tz);
  const close = formatClock(option.window_close_utc, tz);
  const late = option.in_window && option.is_late;
  return (
    <section className="card shift-option">
      <div className="row between">
        <div>
          <p className="eyebrow">{option.is_combo ? "Semua shift · satu pasangan masuk–keluar" : "Shift"}</p>
          <h2>{option.name}</h2>
        </div>
        <span className={`badge ${option.in_window ? "ok" : "muted"}`}>
          {option.in_window ? "Jendela buka" : "Di luar jendela"}
        </span>
      </div>
      <div className="hero-grid">
        <div>
          <span className="muted small">Jam shift</span>
          <strong>
            {option.start_time} – {option.end_time}
          </strong>
        </div>
        <div>
          <span className="muted small">Jendela absen masuk</span>
          <strong>
            {open} – {close}
          </strong>
        </div>
        <div>
          <span className="muted small">Toleransi</span>
          <strong>+{option.grace_minutes} mnt</strong>
        </div>
        <div>
          <span className="muted small">Jika absen sekarang</span>
          <strong>{late ? `Terlambat +${option.late_minutes} mnt` : option.in_window ? "Tepat waktu" : "—"}</strong>
        </div>
      </div>

      {!expanded && (
        <>
          {option.in_window ? (
            <button type="button" className="btn primary" onClick={onPick}>
              Absen Masuk — {option.name}
            </button>
          ) : (
            <p className="hint small">
              Absen masuk untuk {option.is_combo ? "semua shift ini" : "shift ini"} hanya bisa {open}–{close} ({tz}).
            </p>
          )}
        </>
      )}
      {expanded && (
        <>
          <CaptureFlow
            outlet={outlet}
            mode="check_in"
            shiftIds={option.shift_ids}
            shiftLabel={option.is_combo ? `${option.name} (${option.start_time}–${option.end_time})` : `${option.name} (${option.start_time}–${option.end_time})`}
            onDone={onDone}
          />
          <button type="button" className="btn ghost small-btn" onClick={onCancel}>
            Batal pilih shift ini
          </button>
        </>
      )}
    </section>
  );
}

export function StaffHome({ user, onNavigate }: { user: User; onNavigate: (path: string) => void }) {
  const [today, setToday] = useState<StaffToday | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<string>("");
  const [pickedKey, setPickedKey] = useState<string>("");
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
        <h2>Belum ada shift ditugaskan</h2>
        <p className="hint">Akun Anda belum ditugaskan ke shift mana pun. Minta admin menambahkan Anda ke shift di outlet.</p>
      </section>
    );
  }

  const outlet = today.outlets.find((o) => o.id === selected) ?? today.outlets[0];
  if (!outlet) return null;
  const options = outlet.shifts;
  const anyOpen = options.some((o) => o.in_window);
  const optionKeys = new Set(options.map(optionKey));
  const picked = pickedKey && optionKeys.has(pickedKey) ? pickedKey : "";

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
          <span className={`badge ${anyOpen ? "ok" : "muted"}`}>{anyOpen ? "Ada shift buka" : "Tidak ada shift buka"}</span>
        </div>
        <div className="hero-grid">
          <div>
            <span className="muted small">Shift Anda hari ini</span>
            <strong>
              {options.filter((o) => !o.is_combo).map((o) => o.name).join(" · ") || "—"}
            </strong>
          </div>
          <div>
            <span className="muted small">Tanggal (lokal)</span>
            <strong>{formatLocal(today.server_time, outlet.timezone)}</strong>
          </div>
          <div>
            <span className="muted small">Zona waktu</span>
            <strong>{outlet.timezone}</strong>
          </div>
          <div>
            <span className="muted small">Waktu server</span>
            <strong>{formatClock(today.server_time, outlet.timezone)}</strong>
          </div>
        </div>
      </section>

      {today.outlets.length > 1 && (
        <div className="segmented" role="group" aria-label="Pilih outlet">
          {today.outlets.map((o) => (
            <button
              key={o.id}
              type="button"
              className={`chip ${o.id === outlet.id ? "active" : ""}`}
              aria-pressed={o.id === outlet.id}
              onClick={() => {
                setSelected(o.id);
                setPickedKey("");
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
          {options.length === 0 ? (
            <section className="card">
              <h2>Tidak ada shift hari ini</h2>
              <p className="hint">
                Tidak ada shift Anda yang berjalan di outlet ini hari ini. Hubungi admin bila Anda seharusnya masuk hari
                ini.
              </p>
            </section>
          ) : (
            <>
              <p className="hint">
                Pilih shift yang Anda kerjakan. Bila Anda bekerja di semua shift yang ditugaskan hari ini, pilih{" "}
                <strong>Semua shift</strong> untuk mencatat satu absen masuk dan satu absen keluar untuk seluruh hari.
              </p>
              {options.map((opt) => {
                const key = optionKey(opt);
                return (
                  <ShiftOptionCard
                    key={key}
                    outlet={baseOutlet(outlet)}
                    option={opt}
                    expanded={picked === key}
                    onPick={() => setPickedKey(key)}
                    onCancel={() => setPickedKey("")}
                    onDone={(r) => {
                      setPickedKey("");
                      setReceipt(r);
                      void load();
                    }}
                  />
                );
              })}
            </>
          )}
        </>
      )}

      {!receipt && outlet.check_in !== null && (
        <section className="card">
          <div className="row between">
            <span className="badge ok">Sudah absen masuk</span>
            <span className="muted small">{outlet.check_in.local_time_display}</span>
          </div>
          {outlet.check_in.shift_label && (
            <p className="hint">
              Shift tercatat: <strong>{outlet.check_in.shift_label}</strong>
            </p>
          )}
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
          outlet={baseOutlet(outlet)}
          mode="check_out"
          shiftLabel={outlet.check_in.shift_label || undefined}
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
