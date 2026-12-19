import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, distanceMeters, errMessage, type Outlet, type Receipt } from "../api";

type Mode = "check_in" | "check_out";
type Facing = "user" | "environment";

/** A GPS fix and a photo are evidence for the submission, not for the whole visit. */
const MAX_EVIDENCE_AGE_MS = 120_000;

type GpsState =
  | { status: "idle" }
  | { status: "locating" }
  | { status: "ok"; lat: number; lng: number; accuracy: number; obtainedAt: number }
  | { status: "error"; message: string };

interface PhotoState {
  blob: Blob;
  url: string;
  sizeBytes: number;
  capturedAt: number;
}

interface Props {
  outlet: Outlet;
  mode: Mode;
  /** For check-in: one shift id, or several for the "Semua shift" combo. */
  shiftIds?: string[];
  /** Shown above the form, e.g. the shift coverage being recorded. */
  shiftLabel?: string;
  onDone: (receipt: Receipt) => void;
}

function geolocationErrorText(err: GeolocationPositionError): string {
  if (err.code === err.PERMISSION_DENIED) {
    return "Izin lokasi ditolak. Di Android Chrome: ketuk ikon gembok di bilah alamat → Izin → Lokasi → Izinkan. Di iPhone Safari: Pengaturan → Privasi & Keamanan → Layanan Lokasi → aktifkan untuk browser ini, lalu muat ulang.";
  }
  if (err.code === err.POSITION_UNAVAILABLE) {
    return "Lokasi tidak tersedia. Pastikan GPS aktif, keluar ke area terbuka, lalu ketuk Perbarui GPS.";
  }
  if (err.code === err.TIMEOUT) {
    return "Pencarian lokasi habis waktu (15 detik). Coba lagi di dekat jendela atau area terbuka.";
  }
  return "Lokasi gagal didapatkan. Coba lagi.";
}

function cameraErrorText(e: unknown): string {
  const name = e instanceof DOMException ? e.name : "";
  if (name === "NotAllowedError" || name === "SecurityError") {
    return "Izin kamera ditolak. Izinkan kamera untuk situs ini di pengaturan browser, lalu muat ulang halaman.";
  }
  if (name === "NotFoundError" || name === "DevicesNotFoundError") {
    return "Kamera tidak ditemukan di perangkat ini.";
  }
  if (name === "NotReadableError") {
    return "Kamera sedang dipakai aplikasi lain. Tutup aplikasi lain lalu coba lagi.";
  }
  return "Kamera tidak dapat diaktifkan. Gunakan peramban terbaru (Chrome / Safari) dan pastikan situs diakses lewat HTTPS.";
}

function toBlob(canvas: HTMLCanvasElement, quality: number): Promise<Blob | null> {
  return new Promise((resolve) => canvas.toBlob(resolve, "image/jpeg", quality));
}

async function encodeJpeg(canvas: HTMLCanvasElement): Promise<Blob | null> {
  // Iteratively lower JPEG quality until the blob is <= 120 KB (spec); the
  // hard client cap is 300 KB and the server cap is 500 KB.
  const qualities = [0.78, 0.65, 0.52, 0.42, 0.34, 0.28];
  let best: Blob | null = null;
  for (const q of qualities) {
    const blob = await toBlob(canvas, q);
    if (!blob) continue;
    best = blob;
    if (blob.size <= 120 * 1024) return blob;
  }
  if (best && best.size > 300 * 1024) return null;
  return best;
}

export function CaptureFlow({ outlet, mode, shiftIds, shiftLabel, onDone }: Props) {
  const [gps, setGps] = useState<GpsState>({ status: "idle" });
  const [camera, setCamera] = useState<"off" | "starting" | "live" | "captured" | "error">("off");
  const [cameraError, setCameraError] = useState<string | null>(null);
  const [facing, setFacing] = useState<Facing>("user");
  const [photo, setPhoto] = useState<PhotoState | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const videoRef = useRef<HTMLVideoElement | null>(null);
  const streamRef = useRef<MediaStream | null>(null);
  const epochRef = useRef(0);
  const photoRef = useRef<PhotoState | null>(null);
  photoRef.current = photo;

  // Keeps evidence freshness visible without waiting for a user interaction.
  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const stopStream = useCallback(() => {
    // Bumping the epoch makes any in-flight getUserMedia result stop its
    // tracks and return instead of reviving a camera the user left behind.
    epochRef.current += 1;
    streamRef.current?.getTracks().forEach((t) => t.stop());
    streamRef.current = null;
    if (videoRef.current) videoRef.current.srcObject = null;
  }, []);

  const releaseCamera = useCallback(() => {
    stopStream();
    setCamera((c) => (c === "live" || c === "starting" ? "off" : c));
  }, [stopStream]);

  // Release the camera on unmount, page hide and tab switch. The indicator
  // light must go off the moment the screen leaves; state returns to "off" so
  // coming back shows the activate button instead of dead capture controls.
  useEffect(() => {
    const onPageHide = () => releaseCamera();
    const onVisibility = () => {
      if (document.visibilityState === "hidden") releaseCamera();
    };
    window.addEventListener("pagehide", onPageHide);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.removeEventListener("pagehide", onPageHide);
      document.removeEventListener("visibilitychange", onVisibility);
      stopStream();
      if (photoRef.current) URL.revokeObjectURL(photoRef.current.url);
    };
  }, [releaseCamera, stopStream]);

  const locate = () => {
    if (!("geolocation" in navigator)) {
      setGps({ status: "error", message: "Peramban ini tidak mendukung Geolocation." });
      return;
    }
    setGps({ status: "locating" });
    navigator.geolocation.getCurrentPosition(
      (p) => {
        const at = Date.now();
        setNowMs(at);
        setGps({
          status: "ok",
          lat: p.coords.latitude,
          lng: p.coords.longitude,
          accuracy: p.coords.accuracy,
          obtainedAt: at,
        });
      },
      (err) => {
        setGps({ status: "error", message: geolocationErrorText(err) });
      },
      { enableHighAccuracy: true, timeout: 15000, maximumAge: 0 },
    );
  };

  const startCamera = async (nextFacing: Facing) => {
    stopStream();
    const epoch = epochRef.current;
    setCameraError(null);
    setCamera("starting");
    try {
      if (!navigator.mediaDevices?.getUserMedia) {
        throw new DOMException("getUserMedia unavailable", "NotSupportedError");
      }
      const stream = await navigator.mediaDevices.getUserMedia({
        video: { facingMode: { ideal: nextFacing }, width: { ideal: 1280 }, height: { ideal: 720 } },
        audio: false,
      });
      if (epoch !== epochRef.current) {
        // The screen was hidden, the component unmounted, or another start
        // superseded this one while permission was pending.
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
      streamRef.current = stream;
      if (videoRef.current) {
        videoRef.current.srcObject = stream;
        try {
          await videoRef.current.play();
        } catch {
          /* autoplay may need the user gesture that started this call */
        }
      }
      if (epoch !== epochRef.current) {
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
      setCamera("live");
    } catch (e) {
      if (epoch === epochRef.current) {
        stopStream();
        setCamera("error");
        setCameraError(cameraErrorText(e));
      }
    }
  };

  const switchFacing = (next: Facing) => {
    setFacing(next);
    if (camera === "live") void startCamera(next);
  };

  const capture = async () => {
    const video = videoRef.current;
    if (!video || video.videoWidth === 0 || video.videoHeight === 0) {
      setCameraError("Kamera belum siap. Tunggu sebentar lalu coba lagi.");
      return;
    }
    const maxEdge = 1024;
    const scale = Math.min(1, maxEdge / Math.max(video.videoWidth, video.videoHeight));
    const w = Math.max(1, Math.round(video.videoWidth * scale));
    const h = Math.max(1, Math.round(video.videoHeight * scale));
    const canvas = document.createElement("canvas");
    canvas.width = w;
    canvas.height = h;
    const ctx = canvas.getContext("2d");
    if (!ctx) {
      setCameraError("Canvas tidak tersedia di peramban ini.");
      return;
    }
    ctx.drawImage(video, 0, 0, w, h);
    const blob = await encodeJpeg(canvas);
    stopStream();
    if (!blob) {
      setCamera("error");
      setCameraError("Foto terlalu besar setelah kompresi. Coba ambil ulang dengan pencahayaan lebih baik.");
      return;
    }
    const capturedAt = Date.now();
    const url = URL.createObjectURL(blob);
    setNowMs(capturedAt);
    setPhoto({ blob, url, sizeBytes: blob.size, capturedAt });
    setCamera("captured");
  };

  const retake = () => {
    if (photo) URL.revokeObjectURL(photo.url);
    setPhoto(null);
    setCamera("off");
    void startCamera(facing);
  };

  const gpsFix = gps.status === "ok" ? gps : null;
  const gpsFresh = gpsFix !== null && nowMs - gpsFix.obtainedAt <= MAX_EVIDENCE_AGE_MS;
  const distance = gpsFix ? distanceMeters(gpsFix.lat, gpsFix.lng, outlet.latitude, outlet.longitude) : null;
  const withinRadius = gpsFix !== null && distance !== null && distance <= outlet.radius_meters;
  const accuracyOk = gpsFix !== null && gpsFix.accuracy <= outlet.max_accuracy_meters;
  const gpsReady = gpsFix !== null && gpsFresh && withinRadius && accuracyOk;
  const photoFresh = photo !== null && nowMs - photo.capturedAt <= MAX_EVIDENCE_AGE_MS;

  let disabledReason: string | null = null;
  if (gpsFix === null) disabledReason = "Ambil lokasi GPS terlebih dahulu.";
  else if (!gpsFresh) disabledReason = "Lokasi sudah kedaluwarsa (lebih dari 2 menit) — ketuk Perbarui GPS.";
  else if (distance !== null && !withinRadius) disabledReason = `Di luar radius: ${distance.toFixed(0)} m dari outlet (maks ${outlet.radius_meters} m).`;
  else if (!accuracyOk) disabledReason = `Akurasi GPS lemah: ±${gpsFix.accuracy.toFixed(0)} m (maks ${outlet.max_accuracy_meters} m). Coba Perbarui GPS di area terbuka.`;
  else if (photo === null) disabledReason = "Ambil foto langsung terlebih dahulu.";
  else if (!photoFresh) disabledReason = "Foto sudah lebih dari 2 menit — ambil ulang foto sebelum mengirim.";

  const canSubmit = gpsReady && photoFresh && !submitting;

  const submit = async () => {
    if (!gpsFix || !photo) return;
    if (Date.now() - gpsFix.obtainedAt > MAX_EVIDENCE_AGE_MS || Date.now() - photo.capturedAt > MAX_EVIDENCE_AGE_MS) {
      setSubmitError("Lokasi atau foto sudah kedaluwarsa. Perbarui GPS dan ambil ulang foto.");
      return;
    }
    setSubmitting(true);
    setSubmitError(null);
    try {
      const fd = new FormData();
      fd.append("outlet_id", outlet.id);
      fd.append("latitude", String(gpsFix.lat));
      fd.append("longitude", String(gpsFix.lng));
      fd.append("accuracy_meters", String(gpsFix.accuracy));
      fd.append("camera_facing", facing);
      // The actual shutter time, not the submit time, so a delayed submission
      // still shows up honestly to the server's drift heuristic.
      fd.append("client_captured_at", new Date(photo.capturedAt).toISOString());
      if (mode === "check_in" && shiftIds && shiftIds.length > 0) {
        // Coverage is fixed per check-in; check-out inherits this snapshot.
        fd.append("shift_ids", shiftIds.join(","));
      }
      fd.append("photo", photo.blob, "photo.jpg");
      const path = mode === "check_in" ? "/api/v1/attendance/check-in" : "/api/v1/attendance/check-out";
      const res = await fetch(path, {
        method: "POST",
        body: fd,
        credentials: "same-origin",
        headers: { "X-Requested-With": "fetch" },
      });
      if (!res.ok) {
        let code = `HTTP_${res.status}`;
        let message = "Absensi ditolak.";
        try {
          const body = (await res.json()) as { error?: { code?: string; message?: string } };
          if (body.error?.code) code = body.error.code;
          if (body.error?.message) message = body.error.message;
        } catch {
          /* not JSON */
        }
        throw new ApiError(res.status, code, message);
      }
      const receipt = (await res.json()) as Receipt;
      onDone(receipt);
    } catch (e) {
      setSubmitError(errMessage(e));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="stack">
      {shiftLabel && (
        <p className="notice">
          {mode === "check_in" ? "Absen untuk" : "Keluar dari"}: <strong>{shiftLabel}</strong> · {outlet.name}
        </p>
      )}
      <section className="card">
        <div className="step-head">
          <span className="step-no">1</span>
          <h2>Verifikasi Lokasi</h2>
        </div>
        <p className="hint">Absen hanya bisa dilakukan di dalam radius {outlet.radius_meters} m dari {outlet.name}.</p>
        {gps.status === "ok" ? (
          <div className="readout">
            <div className="readout-row">
              <span>Koordinat</span>
              <strong>
                {gps.lat.toFixed(6)}, {gps.lng.toFixed(6)}
              </strong>
            </div>
            <div className="readout-row">
              <span>Akurasi GPS</span>
              <strong>±{gps.accuracy.toFixed(1)} m</strong>
            </div>
            <div className="readout-row">
              <span>Jarak ke outlet</span>
              <strong>{distance?.toFixed(1)} m</strong>
            </div>
            <div className="row gap wrap">
              {!gpsFresh ? (
                <span className="badge warn">Lokasi kedaluwarsa</span>
              ) : (
                <span className={`badge ${withinRadius ? "ok" : "bad"}`}>
                  {withinRadius ? "Dalam radius" : "Di luar radius"}
                </span>
              )}
              {gpsFresh && !accuracyOk && <span className="badge warn">Sinyal lemah</span>}
            </div>
          </div>
        ) : gps.status === "locating" ? (
          <p className="hint">Mencari sinyal GPS… (timeout 15 detik)</p>
        ) : gps.status === "error" ? (
          <p className="error">{gps.message}</p>
        ) : (
          <p className="hint">Lokasi belum diambil.</p>
        )}
        <button type="button" className="btn" onClick={locate} disabled={gps.status === "locating"}>
          {gps.status === "ok" ? "Perbarui GPS" : gps.status === "locating" ? "Mencari lokasi…" : "Ambil Lokasi"}
        </button>
      </section>

      <section className="card">
        <div className="step-head">
          <span className="step-no">2</span>
          <h2>Foto Langsung (PAP)</h2>
        </div>
        <p className="hint">Foto harus diambil langsung dari kamera. Tampilkan photobox / area outlet di belakangmu.</p>
        {photo ? (
          <div className="photo-preview">
            <img src={photo.url} alt="Pratinjau foto absensi" />
            <div className="row between">
              <span className="muted small">
                {Math.round(photo.sizeBytes / 1024)} KB · JPEG
                {!photoFresh && <span className="badge warn">Foto kedaluwarsa — ambil ulang</span>}
              </span>
              <button type="button" className="btn ghost" onClick={retake}>
                Ambil Ulang
              </button>
            </div>
          </div>
        ) : (
          <div className="camera-box">
            <video ref={videoRef} className="camera-video" playsInline muted autoPlay />
            {camera !== "live" && (
              <div className="camera-overlay">
                <p>{camera === "starting" ? "Menyalakan kamera…" : "Kamera belum aktif"}</p>
              </div>
            )}
            {camera === "live" && <div className="frame-guide" aria-hidden="true" />}
          </div>
        )}
        {cameraError && <p className="error">{cameraError}</p>}
        <div className="row gap wrap">
          {!photo && camera !== "live" && (
            <button
              type="button"
              className="btn"
              onClick={() => void startCamera(facing)}
              disabled={camera === "starting"}
            >
              {camera === "starting" ? "Menyalakan kamera…" : "Aktifkan Kamera"}
            </button>
          )}
          {!photo && camera === "live" && (
            <>
              <button type="button" className="btn primary" onClick={() => void capture()}>
                Ambil Foto
              </button>
              <button
                type="button"
                className="btn ghost"
                onClick={() => switchFacing(facing === "user" ? "environment" : "user")}
              >
                {facing === "user" ? "Pakai kamera belakang" : "Pakai kamera depan"}
              </button>
            </>
          )}
          {photo && (
            <span className="muted small">Kamera: {facing === "user" ? "depan (selfie)" : "belakang (lingkungan)"}</span>
          )}
        </div>
        <p className="hint small">
          Kompresi di perangkat: sisi terpanjang ≤ 1024 px, target ≤ 120 KB, batas keras 300 KB. Galeri/file tidak pernah
          diterima. Lokasi dan foto berlaku 2 menit sejak diambil.
        </p>
      </section>

      <section className="card">
        <div className="step-head">
          <span className="step-no">3</span>
          <h2>Kirim Absensi</h2>
        </div>
        {submitError && <p className="error">{submitError} Absensi belum tercatat.</p>}
        <button type="button" className="btn primary block" onClick={() => void submit()} disabled={!canSubmit}>
          {submitting ? "Mengirim…" : mode === "check_in" ? "Kirim Absen Masuk" : "Kirim Absen Keluar"}
        </button>
        {disabledReason && !submitting && <p className="hint small">{disabledReason}</p>}
        <p className="hint small">Waktu absensi dicatat oleh server. Jaringan putus berarti absensi tidak tercatat.</p>
      </section>
    </div>
  );
}
