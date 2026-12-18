function statusMessage(status: string | null): { tone: "warn" | "bad" | "info"; text: string } | null {
  switch (status) {
    case "pending":
      return {
        tone: "warn",
        text: "Pendaftaran Anda sudah tercatat dan menunggu persetujuan admin. Minta admin menyetujui akun Google Anda, lalu masuk lagi.",
      };
    case "disabled":
      return { tone: "bad", text: "Akun Anda dinonaktifkan. Hubungi admin outlet." };
    case "denied":
      return { tone: "bad", text: "Masuk dengan Google dibatalkan." };
    case "unconfigured":
      return { tone: "bad", text: "Masuk dengan Google belum dikonfigurasi di server ini." };
    case "error":
      return { tone: "bad", text: "Masuk dengan Google gagal. Coba lagi." };
    default:
      return null;
  }
}

export function LoginPage({ status, next }: { status: string | null; next: string }) {
  const message = statusMessage(status);
  const startHref = next ? `/api/v1/auth/google/start?next=${encodeURIComponent(next)}` : "/api/v1/auth/google/start";
  return (
    <main className="login-wrap">
      <div className="login-card">
        <img src="/pwa-192.png" alt="" width={64} height={64} className="login-logo" />
        <p className="eyebrow">byKAMI · Absensi Outlet</p>
        <h1>Absen di outlet, tepat waktu.</h1>
        <p className="hint">
          Masuk dengan akun Google Anda. Absensi memerlukan lokasi GPS dan foto langsung dari kamera di outlet.
        </p>
        {message && <p className={`notice ${message.tone}`}>{message.text}</p>}
        <a className="btn primary block google" href={startHref}>
          Masuk dengan Google
        </a>
        <p className="hint small">
          Akun baru akan berstatus <strong>menunggu persetujuan admin</strong>. Staf dan admin sama-sama masuk lewat
          akun Google.
        </p>
      </div>
      <footer className="login-foot">
        <span>Staff &amp; Admin · Google Sign-In</span>
      </footer>
    </main>
  );
}
