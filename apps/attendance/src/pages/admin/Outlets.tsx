import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import { api, errMessage, type ListResponse, type Outlet } from "../../api";

// MapLibre is ~1 MB and only used on this admin page, so keep it out of the
// bundle staff phones download on start; it loads when this form mounts.
const LocationMap = lazy(() =>
  import("../../components/LocationMap").then((m) => ({ default: m.LocationMap })),
);

interface FormState {
  code: string;
  name: string;
  address: string;
  latitude: string;
  longitude: string;
  radiusMeters: string;
  maxAccuracyMeters: string;
  timezone: string;
  shiftStartTime: string;
  graceMinutes: string;
  openBefore: string;
  closeAfter: string;
  requireCheckout: boolean;
  isActive: boolean;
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
  shiftStartTime: "11:00",
  graceMinutes: "0",
  openBefore: "180",
  closeAfter: "360",
  requireCheckout: false,
  isActive: true,
};

function fromOutlet(o: Outlet): FormState {
  return {
    code: o.code,
    name: o.name,
    address: o.address,
    latitude: String(o.latitude),
    longitude: String(o.longitude),
    radiusMeters: String(o.radius_meters),
    maxAccuracyMeters: String(o.max_accuracy_meters),
    timezone: o.timezone,
    shiftStartTime: o.shift_start_time,
    graceMinutes: String(o.grace_minutes),
    openBefore: String(o.checkin_open_before_minutes),
    closeAfter: String(o.checkin_close_after_minutes),
    requireCheckout: o.require_checkout,
    isActive: o.is_active,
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
      const payload = {
        code: form.code.trim().toUpperCase(),
        name: form.name.trim(),
        address: form.address.trim(),
        latitude: numberField(form.latitude, "Latitude"),
        longitude: numberField(form.longitude, "Longitude"),
        radius_meters: numberField(form.radiusMeters, "Radius"),
        max_accuracy_meters: numberField(form.maxAccuracyMeters, "Akurasi maksimum"),
        timezone: form.timezone.trim(),
        shift_start_time: form.shiftStartTime.trim(),
        grace_minutes: numberField(form.graceMinutes, "Toleransi"),
        checkin_open_before_minutes: numberField(form.openBefore, "Buka sebelum"),
        checkin_close_after_minutes: numberField(form.closeAfter, "Tutup setelah"),
        require_checkout: form.requireCheckout,
        // New outlets are always active; activation afterwards is the row
        // toggle (the edit form checkbox stays as a secondary control).
        is_active: editingId ? form.isActive : true,
      };
      if (editingId) {
        await api<Outlet>(`/api/v1/admin/outlets/${editingId}`, { method: "PATCH", json: payload });
        setSaved(`Outlet ${payload.code} diperbarui.`);
      } else {
        await api<Outlet>("/api/v1/admin/outlets", { method: "POST", json: payload });
        setSaved(`Outlet ${payload.code} ditambahkan.`);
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
            Shift mulai (HH:MM)
            <input type="time" value={form.shiftStartTime} onChange={(e) => set("shiftStartTime", e.target.value)} />
          </label>
          <label>
            Toleransi (menit)
            <input inputMode="numeric" value={form.graceMinutes} onChange={(e) => set("graceMinutes", e.target.value)} />
          </label>
          <label>
            Buka sebelum (menit)
            <input inputMode="numeric" value={form.openBefore} onChange={(e) => set("openBefore", e.target.value)} />
          </label>
          <label>
            Tutup setelah (menit)
            <input inputMode="numeric" value={form.closeAfter} onChange={(e) => set("closeAfter", e.target.value)} />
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
        <button type="button" className="btn primary" onClick={() => void save()} disabled={busy}>
          {busy ? "Menyimpan…" : editingId ? "Simpan Perubahan" : "Tambah Outlet"}
        </button>
      </section>

      <section className="card flush">
        <div className="table-wrap">
          <div className="table outlets-table">
            <div className="tr th">
              <span>Kode</span>
              <span>Nama</span>
              <span>Koordinat</span>
              <span>Radius / akurasi</span>
              <span>Shift / toleransi</span>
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
                  {o.shift_start_time} (+{o.grace_minutes} mnt)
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
                      setEditingId(o.id);
                      setForm(fromOutlet(o));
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
