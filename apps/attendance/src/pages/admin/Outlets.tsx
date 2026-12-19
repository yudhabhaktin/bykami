import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import { api, errMessage, type ListResponse, type Outlet, type Shift } from "../../api";

// MapLibre is ~1 MB and only used on this admin page, so keep it out of the
// bundle staff phones download on start; it loads when this form mounts.
const LocationMap = lazy(() =>
  import("../../components/LocationMap").then((m) => ({ default: m.LocationMap })),
);

const WEEKDAYS: { day: number; label: string }[] = [
  { day: 1, label: "Sen" },
  { day: 2, label: "Sel" },
  { day: 3, label: "Rab" },
  { day: 4, label: "Kam" },
  { day: 5, label: "Jum" },
  { day: 6, label: "Sab" },
  { day: 7, label: "Min" },
];

function daysLabel(days: number[]): string {
  const set = new Set(days);
  if (set.size === 7) return "Setiap hari";
  return WEEKDAYS.filter((w) => set.has(w.day))
    .map((w) => w.label)
    .join(", ");
}

interface FormState {
  code: string;
  name: string;
  address: string;
  latitude: string;
  longitude: string;
  radiusMeters: string;
  maxAccuracyMeters: string;
  timezone: string;
  openBefore: string;
  requireCheckout: boolean;
  isActive: boolean;
  // First shift, only used when creating an outlet. More shifts are managed
  // through the "Shift" manager on the outlet row.
  shiftName: string;
  shiftStart: string;
  shiftEnd: string;
  shiftGrace: string;
  shiftDays: number[];
}

const DEFAULT_FORM: FormState = {
  code: "",
  name: "",
  address: "",
  latitude: "",
  longitude: "",
  radiusMeters: "75",
  maxAccuracyMeters: "100",
  timezone: "Asia/Jakarta",
  openBefore: "180",
  requireCheckout: false,
  isActive: true,
  shiftName: "Shift 1",
  shiftStart: "11:00",
  shiftEnd: "17:00",
  shiftGrace: "0",
  shiftDays: [1, 2, 3, 4, 5, 6, 7],
};

function fromOutlet(o: Outlet): FormState {
  return {
    ...DEFAULT_FORM,
    code: o.code,
    name: o.name,
    address: o.address,
    latitude: String(o.latitude),
    longitude: String(o.longitude),
    radiusMeters: String(o.radius_meters),
    maxAccuracyMeters: String(o.max_accuracy_meters),
    timezone: o.timezone,
    openBefore: String(o.checkin_open_before_minutes),
    requireCheckout: o.require_checkout,
    isActive: o.is_active,
  };
}

interface ShiftFormState {
  id: string | null;
  name: string;
  startTime: string;
  endTime: string;
  graceMinutes: string;
  days: number[];
  isActive: boolean;
}

function newShiftDraft(shifts: Shift[]): ShiftFormState {
  const last = shifts.length ? shifts.reduce((a, b) => (a.end_time >= b.end_time ? a : b)) : null;
  return {
    id: null,
    name: `Shift ${shifts.length + 1}`,
    startTime: last ? last.end_time : "11:00",
    endTime: last ? addMinutes(last.end_time, 300) : "17:00",
    graceMinutes: "0",
    days: [1, 2, 3, 4, 5, 6, 7],
    isActive: true,
  };
}

function addMinutes(hhmm: string, minutes: number): string {
  const [h, m] = hhmm.split(":").map(Number);
  const total = Math.min(23 * 60 + 59, (h || 0) * 60 + (m || 0) + minutes);
  return `${String(Math.floor(total / 60)).padStart(2, "0")}:${String(total % 60).padStart(2, "0")}`;
}

function shiftToForm(sh: Shift): ShiftFormState {
  return {
    id: sh.id,
    name: sh.name,
    startTime: sh.start_time,
    endTime: sh.end_time,
    graceMinutes: String(sh.grace_minutes),
    days: [...sh.days],
    isActive: sh.is_active,
  };
}

function numberField(value: string, label: string): number {
  const n = Number(value);
  if (value.trim() === "" || Number.isNaN(n)) throw new Error(`${label} harus berupa angka.`);
  return n;
}

export function AdminOutlets() {
  const [outlets, setOutlets] = useState<Outlet[]>([]);
  const [form, setForm] = useState<FormState>(DEFAULT_FORM);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [rowBusy, setRowBusy] = useState<string | null>(null);

  // Shift manager: the outlet whose shifts are open, plus the inline shift
  // editor (null when just listing that outlet's shifts).
  const [shiftOutletId, setShiftOutletId] = useState<string | null>(null);
  const [shiftForm, setShiftForm] = useState<ShiftFormState | null>(null);
  const [shiftBusy, setShiftBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const data = await api<ListResponse<Outlet>>("/api/v1/admin/outlets");
      setOutlets(data.items ?? []);
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const set = <K extends keyof FormState>(key: K, value: FormState[K]) => setForm((f) => ({ ...f, [key]: value }));

  const setShift = <K extends keyof ShiftFormState>(key: K, value: ShiftFormState[K]) =>
    setShiftForm((f) => (f ? { ...f, [key]: value } : f));

  const toggleDay = (target: "form" | "shift", day: number) => {
    if (target === "form") {
      setForm((f) => {
        const has = f.shiftDays.includes(day);
        const next = has ? f.shiftDays.filter((d) => d !== day) : [...f.shiftDays, day].sort((a, b) => a - b);
        return { ...f, shiftDays: next };
      });
    } else {
      setShiftForm((f) => {
        if (!f) return f;
        const has = f.days.includes(day);
        const next = has ? f.days.filter((d) => d !== day) : [...f.days, day].sort((a, b) => a - b);
        return { ...f, days: next };
      });
    }
  };

  // One-tap activation from the list: a direct PATCH of is_active, so turning
  // an outlet on or off never depends on editing the whole form and hitting
  // save with the checkbox in the right state.
  const toggleActive = async (o: Outlet) => {
    setRowBusy(o.id);
    setError(null);
    setSaved(null);
    try {
      const next = await api<Outlet>(`/api/v1/admin/outlets/${o.id}`, {
        method: "PATCH",
        json: { is_active: !o.is_active },
      });
      setSaved(`Outlet ${next.code} ${next.is_active ? "diaktifkan." : "dinonaktifkan."}`);
      await load();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setRowBusy(null);
    }
  };

  const save = async () => {
    setBusy(true);
    setError(null);
    setSaved(null);
    try {
      const payload: Record<string, unknown> = {
        code: form.code.trim().toUpperCase(),
        name: form.name.trim(),
        address: form.address.trim(),
        latitude: numberField(form.latitude, "Latitude"),
        longitude: numberField(form.longitude, "Longitude"),
        radius_meters: numberField(form.radiusMeters, "Radius"),
        max_accuracy_meters: numberField(form.maxAccuracyMeters, "Akurasi maksimum"),
        timezone: form.timezone.trim(),
        checkin_open_before_minutes: numberField(form.openBefore, "Buka sebelum"),
        require_checkout: form.requireCheckout,
        // New outlets are always active; activation afterwards is the row
        // toggle (the edit form checkbox stays as a secondary control).
        is_active: editingId ? form.isActive : true,
      };
      if (!editingId) {
        payload.shifts = [
          {
            name: form.shiftName.trim(),
            start_time: form.shiftStart,
            end_time: form.shiftEnd,
            grace_minutes: numberField(form.shiftGrace, "Toleransi shift"),
            days: form.shiftDays,
            is_active: true,
          },
        ];
      }
      if (editingId) {
        await api<Outlet>(`/api/v1/admin/outlets/${editingId}`, { method: "PATCH", json: payload });
        setSaved(`Outlet ${payload.code} diperbarui.`);
      } else {
        await api<Outlet>("/api/v1/admin/outlets", { method: "POST", json: payload });
        setSaved(`Outlet ${payload.code} ditambahkan dengan shift pertamanya.`);
      }
      setEditingId(null);
      setForm(DEFAULT_FORM);
      await load();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const shiftOutlet = outlets.find((o) => o.id === shiftOutletId) ?? null;

  const saveShift = async () => {
    if (!shiftOutletId || !shiftForm) return;
    setShiftBusy(true);
    setError(null);
    setSaved(null);
    try {
      if (shiftForm.days.length === 0) throw new Error("Pilih minimal satu hari untuk shift.");
      const payload = {
        name: shiftForm.name.trim(),
        start_time: shiftForm.startTime,
        end_time: shiftForm.endTime,
        grace_minutes: numberField(shiftForm.graceMinutes, "Toleransi"),
        days: shiftForm.days,
        is_active: shiftForm.isActive,
      };
      if (shiftForm.id) {
        await api<Shift>(`/api/v1/admin/shifts/${shiftForm.id}`, { method: "PATCH", json: payload });
        setSaved(`Shift ${payload.name} diperbarui.`);
      } else {
        await api<Shift>(`/api/v1/admin/outlets/${shiftOutletId}/shifts`, { method: "POST", json: payload });
        setSaved(`Shift ${payload.name} ditambahkan.`);
      }
      setShiftForm(null);
      await load();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setShiftBusy(false);
    }
  };

  const toggleShiftActive = async (sh: Shift) => {
    setError(null);
    setSaved(null);
    try {
      const next = await api<Shift>(`/api/v1/admin/shifts/${sh.id}`, {
        method: "PATCH",
        json: { is_active: !sh.is_active },
      });
      setSaved(`Shift ${next.name} ${next.is_active ? "diaktifkan." : "dinonaktifkan."}`);
      await load();
    } catch (e) {
      setError(errMessage(e));
    }
  };

  const deleteShift = async (sh: Shift) => {
    if (
      !window.confirm(
        `Hapus shift ${sh.name}? Shift yang sudah punya riwayat absensi tidak bisa dihapus — nonaktifkan saja.`,
      )
    ) {
      return;
    }
    setError(null);
    setSaved(null);
    try {
      await api<{ deleted: boolean }>(`/api/v1/admin/shifts/${sh.id}`, { method: "DELETE" });
      setSaved(`Shift ${sh.name} dihapus.`);
      if (shiftForm?.id === sh.id) setShiftForm(null);
      await load();
    } catch (e) {
      setError(errMessage(e));
    }
  };

  return (
    <div className="stack">
      <h1>Outlet &amp; Pengaturan Shift</h1>
      {error && <p className="error">{error}</p>}
      {saved && <p className="notice ok">{saved}</p>}

      <section className="card">
        <div className="row between">
          <h2>{editingId ? "Ubah outlet" : "Tambah outlet"}</h2>
          {editingId && (
            <button
              type="button"
              className="btn ghost small-btn"
              onClick={() => {
                setEditingId(null);
                setForm(DEFAULT_FORM);
              }}
            >
              Batal ubah
            </button>
          )}
        </div>
        <div className="form-grid">
          <label>
            Kode
            <input value={form.code} onChange={(e) => set("code", e.target.value)} placeholder="PB-MLG-01" />
          </label>
          <label>
            Nama
            <input value={form.name} onChange={(e) => set("name", e.target.value)} placeholder="Photobox Malioboro" />
          </label>
          <label className="span-2">
            Alamat
            <input value={form.address} onChange={(e) => set("address", e.target.value)} placeholder="Malioboro, Yogyakarta" />
          </label>
          <label>
            Latitude
            <input inputMode="decimal" value={form.latitude} onChange={(e) => set("latitude", e.target.value)} />
          </label>
          <label>
            Longitude
            <input inputMode="decimal" value={form.longitude} onChange={(e) => set("longitude", e.target.value)} />
          </label>
          <div className="span-2">
            <Suspense fallback={<p className="hint small">Memuat peta…</p>}>
              <LocationMap
                latitude={form.latitude}
                longitude={form.longitude}
                onPick={(lat, lng) => {
                  set("latitude", lat.toFixed(7));
                  set("longitude", lng.toFixed(7));
                  setError(null);
                }}
              />
            </Suspense>
          </div>
          <label>
            Radius (m)
            <input inputMode="numeric" value={form.radiusMeters} onChange={(e) => set("radiusMeters", e.target.value)} />
          </label>
          <label>
            Akurasi GPS maks (m)
            <input
              inputMode="numeric"
              value={form.maxAccuracyMeters}
              onChange={(e) => set("maxAccuracyMeters", e.target.value)}
            />
          </label>
          <label>
            Buka sebelum (menit)
            <input inputMode="numeric" value={form.openBefore} onChange={(e) => set("openBefore", e.target.value)} />
          </label>
          <label>
            Zona waktu
            <input value={form.timezone} onChange={(e) => set("timezone", e.target.value)} placeholder="Asia/Jakarta" />
          </label>
          <div className="checks">
            <label className="check">
              <input
                type="checkbox"
                checked={form.requireCheckout}
                onChange={(e) => set("requireCheckout", e.target.checked)}
              />
              Wajib absen keluar
            </label>
            {editingId ? (
              <label className="check">
                <input type="checkbox" checked={form.isActive} onChange={(e) => set("isActive", e.target.checked)} />
                Outlet aktif
              </label>
            ) : (
              <span className="muted small">Outlet baru langsung aktif setelah disimpan.</span>
            )}
          </div>
        </div>

        {editingId ? (
          <p className="hint small">
            Shift dikelola lewat tombol <strong>Shift</strong> di daftar outlet (bisa tambah, ubah, nonaktifkan, atau
            hapus per shift). “Buka sebelum” berlaku untuk semua shift di outlet ini; absen masuk ditutup saat shift
            berakhir.
          </p>
        ) : (
          <div className="shift-first">
            <h3>Shift pertama</h3>
            <p className="hint small">
              Setiap outlet punya daftar shift sendiri. Shift pertama langsung dibuat bersama outlet; Anda bisa
              menambah shift lain sesudahnya lewat tombol <strong>Shift</strong>.
            </p>
            <div className="form-grid">
              <label>
                Nama shift
                <input value={form.shiftName} onChange={(e) => set("shiftName", e.target.value)} placeholder="Shift 1" />
              </label>
              <label>
                Mulai
                <input type="time" value={form.shiftStart} onChange={(e) => set("shiftStart", e.target.value)} />
              </label>
              <label>
                Selesai
                <input type="time" value={form.shiftEnd} onChange={(e) => set("shiftEnd", e.target.value)} />
              </label>
              <label>
                Toleransi (menit)
                <input inputMode="numeric" value={form.shiftGrace} onChange={(e) => set("shiftGrace", e.target.value)} />
              </label>
              <div className="span-2 checks day-checks">
                <span className="muted small">Hari berlaku</span>
                {WEEKDAYS.map((w) => (
                  <label className="check compact" key={w.day}>
                    <input
                      type="checkbox"
                      checked={form.shiftDays.includes(w.day)}
                      onChange={() => toggleDay("form", w.day)}
                    />
                    {w.label}
                  </label>
                ))}
              </div>
            </div>
          </div>
        )}

        <button type="button" className="btn primary" onClick={() => void save()} disabled={busy}>
          {busy ? "Menyimpan…" : editingId ? "Simpan Perubahan" : "Tambah Outlet"}
        </button>
      </section>

      {shiftOutlet && (
        <section className="card shift-manager">
          <div className="row between">
            <div>
              <p className="eyebrow">Kelola shift</p>
              <h2>
                {shiftOutlet.name} <small className="muted">({shiftOutlet.code})</small>
              </h2>
            </div>
            <button
              type="button"
              className="btn ghost small-btn"
              onClick={() => {
                setShiftOutletId(null);
                setShiftForm(null);
              }}
            >
              Tutup
            </button>
          </div>
          <p className="hint small">
            Zona waktu {shiftOutlet.timezone} · buka {shiftOutlet.checkin_open_before_minutes} menit sebelum mulai ·
            absen masuk ditutup saat shift selesai · toleransi dihitung dari jam mulai tiap shift. Shift yang sudah
            punya riwayat absensi tidak dapat dihapus (nonaktifkan saja); minimal satu shift aktif harus tersisa.
          </p>

          <div className="table-wrap">
            <div className="table shifts-table">
              <div className="tr th">
                <span>Nama</span>
                <span>Hari</span>
                <span>Jam</span>
                <span>Toleransi</span>
                <span>Status</span>
                <span />
              </div>
              {(shiftOutlet.shifts ?? []).map((sh) => (
                <div className="tr" key={sh.id}>
                  <span>{sh.name}</span>
                  <span>{daysLabel(sh.days)}</span>
                  <span>
                    {sh.start_time}–{sh.end_time}
                  </span>
                  <span>+{sh.grace_minutes} mnt</span>
                  <span>
                    <span className={`badge ${sh.is_active ? "ok" : "muted"}`}>{sh.is_active ? "Aktif" : "Nonaktif"}</span>
                  </span>
                  <span className="row gap row-actions">
                    <button
                      type="button"
                      className={`btn small-btn ${sh.is_active ? "ghost" : "primary"}`}
                      onClick={() => void toggleShiftActive(sh)}
                    >
                      {sh.is_active ? "Nonaktifkan" : "Aktifkan"}
                    </button>
                    <button type="button" className="btn ghost small-btn" onClick={() => setShiftForm(shiftToForm(sh))}>
                      Ubah
                    </button>
                    <button type="button" className="btn ghost small-btn danger" onClick={() => void deleteShift(sh)}>
                      Hapus
                    </button>
                  </span>
                </div>
              ))}
            </div>
          </div>
          {(shiftOutlet.shifts ?? []).length === 0 && <p className="hint">Belum ada shift di outlet ini.</p>}

          {!shiftForm && (
            <button
              type="button"
              className="btn"
              onClick={() => setShiftForm(newShiftDraft(shiftOutlet.shifts ?? []))}
            >
              + Tambah shift
            </button>
          )}

          {shiftForm && (
            <div className="shift-editor">
              <h3>{shiftForm.id ? `Ubah ${shiftForm.name || "shift"}` : "Tambah shift"}</h3>
              <div className="form-grid">
                <label>
                  Nama shift
                  <input value={shiftForm.name} onChange={(e) => setShift("name", e.target.value)} placeholder="Shift 2" />
                </label>
                <label>
                  Mulai
                  <input type="time" value={shiftForm.startTime} onChange={(e) => setShift("startTime", e.target.value)} />
                </label>
                <label>
                  Selesai
                  <input type="time" value={shiftForm.endTime} onChange={(e) => setShift("endTime", e.target.value)} />
                </label>
                <label>
                  Toleransi (menit)
                  <input
                    inputMode="numeric"
                    value={shiftForm.graceMinutes}
                    onChange={(e) => setShift("graceMinutes", e.target.value)}
                  />
                </label>
                <div className="span-2 checks day-checks">
                  <span className="muted small">Hari berlaku</span>
                  {WEEKDAYS.map((w) => (
                    <label className="check compact" key={w.day}>
                      <input type="checkbox" checked={shiftForm.days.includes(w.day)} onChange={() => toggleDay("shift", w.day)} />
                      {w.label}
                    </label>
                  ))}
                </div>
                {shiftForm.id && (
                  <div className="checks span-2">
                    <label className="check">
                      <input
                        type="checkbox"
                        checked={shiftForm.isActive}
                        onChange={(e) => setShift("isActive", e.target.checked)}
                      />
                      Shift aktif
                    </label>
                  </div>
                )}
              </div>
              <div className="row gap wrap">
                <button type="button" className="btn primary" onClick={() => void saveShift()} disabled={shiftBusy}>
                  {shiftBusy ? "Menyimpan…" : "Simpan shift"}
                </button>
                <button type="button" className="btn ghost" onClick={() => setShiftForm(null)} disabled={shiftBusy}>
                  Batal
                </button>
              </div>
            </div>
          )}
        </section>
      )}

      <section className="card flush">
        <div className="table-wrap">
          <div className="table outlets-table">
            <div className="tr th">
              <span>Kode</span>
              <span>Nama</span>
              <span>Koordinat</span>
              <span>Radius / akurasi</span>
              <span>Shift</span>
              <span>Status</span>
              <span />
            </div>
            {outlets.map((o) => (
              <div className="tr" key={o.id}>
                <span>{o.code}</span>
                <span>
                  {o.name}
                  <small className="muted"> {o.timezone}</small>
                </span>
                <span>
                  {o.latitude.toFixed(5)}, {o.longitude.toFixed(5)}
                </span>
                <span>
                  {o.radius_meters} m / ±{o.max_accuracy_meters} m
                </span>
                <span>
                  {(o.shifts ?? []).length === 0
                    ? "Belum ada shift"
                    : (o.shifts ?? []).map((s) => `${s.name} ${s.start_time}–${s.end_time}`).join(" · ")}
                </span>
                <span>
                  <span className={`badge ${o.is_active ? "ok" : "muted"}`}>{o.is_active ? "Aktif" : "Nonaktif"}</span>
                </span>
                <span className="row gap row-actions">
                  <button
                    type="button"
                    className={`btn small-btn ${o.is_active ? "ghost" : "primary"}`}
                    onClick={() => void toggleActive(o)}
                    disabled={rowBusy === o.id}
                  >
                    {rowBusy === o.id ? "…" : o.is_active ? "Nonaktifkan" : "Aktifkan"}
                  </button>
                  <button
                    type="button"
                    className="btn ghost small-btn"
                    onClick={() => {
                      setShiftOutletId(o.id);
                      setShiftForm(null);
                      window.scrollTo({ top: 0, behavior: "smooth" });
                    }}
                  >
                    Shift
                  </button>
                  <button
                    type="button"
                    className="btn ghost small-btn"
                    onClick={() => {
                      setEditingId(o.id);
                      setForm(fromOutlet(o));
                      setShiftOutletId(null);
                      setShiftForm(null);
                      window.scrollTo({ top: 0, behavior: "smooth" });
                    }}
                  >
                    Ubah
                  </button>
                </span>
              </div>
            ))}
          </div>
        </div>
        {outlets.length === 0 && <p className="hint pad">Belum ada outlet.</p>}
      </section>
    </div>
  );
}
