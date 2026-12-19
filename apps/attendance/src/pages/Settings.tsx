import { useCallback, useEffect, useState } from "react";
import type { User } from "../api";

type PermState = "granted" | "denied" | "prompt" | "unknown";
type Tone = "ok" | "warn" | "bad";

interface Message {
  tone: Tone;
  text: string;
}

const PERM_LABEL: Record<PermState, string> = {
  granted: "Diizinkan",
  denied: "Ditolak",
  prompt: "Belum diminta",
  unknown: "Belum diketahui",
};

const PERM_BADGE: Record<PermState, string> = {
  granted: "ok",
  denied: "bad",
  prompt: "warn",
  unknown: "muted",
};

/** Ask the Permissions API when the browser exposes it; Safari often does not. */
async function queryPermission(name: "geolocation" | "camera"): Promise<PermState> {
  try {
    const perms = navigator.permissions;
    if (!perms?.query) return "unknown";
    const status = await perms.query({ name: name as PermissionName });
    return status.state === "granted" || status.state === "denied" || status.state === "prompt" ? status.state : "unknown";
  } catch {
    return "unknown";
  }
}

function geoErrorText(err: GeolocationPositionError): string {
  if (err.code === err.PERMISSION_DENIED) {
    return "Izin lokasi ditolak. Aktifkan lewat pengaturan perangkat/peramban (lihat petunjuk di bawah), lalu kembali ke halaman ini.";
  }
  if (err.code === err.POSITION_UNAVAILABLE) {
    return "Lokasi tidak tersedia. Pastikan GPS aktif, keluar ke area terbuka, lalu coba lagi.";
  }
  if (err.code === err.TIMEOUT) {
    return "Pencarian lokasi habis waktu (15 detik). Coba lagi di dekat jendela atau area terbuka.";
  }
  return "Lokasi gagal didapatkan. Coba lagi.";
}

function cameraErrorText(e: unknown): string {
  const name = e instanceof DOMException ? e.name : "";
  if (name === "NotAllowedError" || name === "SecurityError") {
    return "Izin kamera ditolak. Aktifkan lewat pengaturan perangkat/peramban (lihat petunjuk di bawah), lalu coba lagi.";
  }
  if (name === "NotFoundError" || name === "DevicesNotFoundError") {
    return "Kamera tidak ditemukan di perangkat ini.";
  }
  if (name === "NotReadableError") {
    return "Kamera sedang dipakai aplikasi lain. Tutup aplikasi lain lalu coba lagi.";
  }
  return "Kamera tidak dapat diaktifkan. Gunakan peramban terbaru (Chrome / Safari) dan pastikan situs diakses lewat HTTPS.";
}

function PermissionHelp() {
  return (
    <details className="perm-help">
      <summary>Cara mengaktifkan jika izin ditolak</summary>
      <ul>
        <li>
          <strong>iPhone / iPad (Safari):</strong> Pengaturan → Privasi &amp; Keamanan → Layanan Lokasi / Kamera → izinkan
          untuk Safari (atau aplikasi Absensi bila dipasang di Layar Utama). Kamera Safari juga ada di Pengaturan → Safari →
          Kamera → Izinkan.
        </li>
        <li>
          <strong>Android (Chrome):</strong> ketuk ikon kunci di kiri bilah alamat → Izin → Lokasi / Kamera → Izinkan. Untuk
          aplikasi terpasang: tahan ikon Absensi → Info aplikasi → Izin.
        </li>
        <li>
          <strong>Komputer:</strong> klik ikon kunci di bilah alamat → Setelan situs → Lokasi / Kamera → Izinkan, lalu muat
          ulang halaman.
        </li>
      </ul>
      <p className="hint small">
        Setelah izin pernah ditolak, tombol &ldquo;Minta izin&rdquo; tidak memunculkan dialog lagi sampai izin diaktifkan
        ulang lewat langkah di atas.
      </p>
    </details>
  );
}

/**
 * "Pengaturan" — a permission dashboard for both staff and admins. Browsers
 * never let a page grant itself permissions: this page reports the status,
 * triggers the browser prompt on request, and explains how to re-enable a
 * denied permission. It never asks for or keeps the camera stream.
 */
export function SettingsPage({ user }: { user: User }) {
  const [geo, setGeo] = useState<PermState>("unknown");
  const [cam, setCam] = useState<PermState>("unknown");
  const [geoBusy, setGeoBusy] = useState(false);
  const [camBusy, setCamBusy] = useState(false);
  const [geoMsg, setGeoMsg] = useState<Message | null>(null);
  const [camMsg, setCamMsg] = useState<Message | null>(null);

  const refresh = useCallback(async () => {
    const [g, c] = await Promise.all([queryPermission("geolocation"), queryPermission("camera")]);
    if (g !== "unknown") setGeo(g);
    if (c !== "unknown") setCam(c);
  }, []);

  useEffect(() => {
    void refresh();
    const onVisible = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    window.addEventListener("focus", onVisible);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.removeEventListener("focus", onVisible);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [refresh]);

  const askLocation = () => {
    if (!("geolocation" in navigator)) {
      setGeo("denied");
      setGeoMsg({ tone: "bad", text: "Peramban ini tidak mendukung Geolocation." });
      return;
    }
    setGeoBusy(true);
    setGeoMsg(null);
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        setGeo("granted");
        setGeoMsg({ tone: "ok", text: `Izin lokasi aktif (akurasi ±${Math.round(pos.coords.accuracy)} m).` });
        setGeoBusy(false);
      },
      (err) => {
        if (err.code === err.PERMISSION_DENIED) setGeo("denied");
        setGeoMsg({ tone: err.code === err.PERMISSION_DENIED ? "bad" : "warn", text: geoErrorText(err) });
        setGeoBusy(false);
      },
      { enableHighAccuracy: true, timeout: 15000, maximumAge: 0 },
    );
  };

  const askCamera = async () => {
    const md = navigator.mediaDevices;
    if (!md?.getUserMedia) {
      setCam("denied");
      setCamMsg({
        tone: "bad",
        text: "Peramban ini tidak mendukung kamera. Gunakan Chrome / Safari terbaru dan pastikan situs diakses lewat HTTPS.",
      });
      return;
    }
    setCamBusy(true);
    setCamMsg(null);
    try {
      // Opening and immediately stopping the stream is enough to make the
      // browser ask (or confirm the stored grant); nothing is recorded.
      const stream = await md.getUserMedia({ video: { facingMode: "user" }, audio: false });
      stream.getTracks().forEach((t) => t.stop());
      setCam("granted");
      setCamMsg({ tone: "ok", text: "Izin kamera aktif. Kamera sudah dilepas kembali." });
    } catch (e) {
      const name = e instanceof DOMException ? e.name : "";
      const denied = name === "NotAllowedError" || name === "SecurityError";
      if (denied) setCam("denied");
      setCamMsg({ tone: denied ? "bad" : "warn", text: cameraErrorText(e) });
    } finally {
      setCamBusy(false);
    }
  };

  const secure = typeof window !== "undefined" && window.isSecureContext;

  return (
    <div className="stack">
      <div>
        <h1>Pengaturan</h1>
        <p className="hint">
          Izin perangkat untuk absensi. Masuk sebagai <strong>{user.email}</strong> (
          {user.role === "ADMIN" ? "Admin" : "Staf"}).
        </p>
      </div>

      {!secure && (
        <p className="notice bad">
          Halaman ini tidak dibuka lewat HTTPS, sehingga peramban tidak akan mengizinkan lokasi maupun kamera. Buka lewat
          https://absensi.bykami.id.
        </p>
      )}

      <section className="card">
        <div className="row between">
          <h2>Izin lokasi (GPS)</h2>
          <span className={`badge ${PERM_BADGE[geo]}`}>{PERM_LABEL[geo]}</span>
        </div>
        <p className="hint">
          Dipakai saat menekan <strong>Ambil Lokasi</strong> pada formulir absen. Koordinat hanya dikirim saat Anda
          mengirim absen — halaman ini tidak menyimpan lokasi Anda.
        </p>
        {geo === "unknown" && (
          <p className="hint small">
            Peramban ini tidak memberi tahu status izin sebelum diminta; tekan tombol untuk memeriksa.
          </p>
        )}
        {geoMsg && <p className={`notice ${geoMsg.tone}`}>{geoMsg.text}</p>}
        <button type="button" className="btn primary" onClick={askLocation} disabled={geoBusy}>
          {geoBusy ? "Meminta izin…" : "Minta izin lokasi"}
        </button>
        <PermissionHelp />
      </section>

      <section className="card">
        <div className="row between">
          <h2>Izin kamera (foto PAP)</h2>
          <span className={`badge ${PERM_BADGE[cam]}`}>{PERM_LABEL[cam]}</span>
        </div>
        <p className="hint">
          Kamera dipakai untuk foto langsung saat absen. Foto hanya diambil dari kamera langsung (PAP) — tidak ada unggah
          dari galeri. Pengujian di halaman ini membuka kamera sebentar lalu langsung melepasnya tanpa merekam apa pun.
        </p>
        {cam === "unknown" && (
          <p className="hint small">
            Peramban ini tidak memberi tahu status izin sebelum diminta; tekan tombol untuk memeriksa.
          </p>
        )}
        {camMsg && <p className={`notice ${camMsg.tone}`}>{camMsg.text}</p>}
        <button type="button" className="btn primary" onClick={() => void askCamera()} disabled={camBusy}>
          {camBusy ? "Meminta izin…" : "Minta izin kamera"}
        </button>
        <PermissionHelp />
      </section>

      <p className="hint small">
        Peramban tidak mengizinkan situs mengubah izin secara otomatis; tombol di atas memicu dialog izin resmi atau
        memastikan izin yang tersimpan, dan petunjuk di dalam tiap kartu menjelaskan cara mengaktifkan ulang izin yang
        pernah ditolak.
      </p>
    </div>
  );
}
