import { useEffect, useState, type FormEvent } from "react";
import { api, errMessage, type AuthConfig, type User } from "../api";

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
  const [config, setConfig] = useState<AuthConfig | null>(null);
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [devError, setDevError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    api<AuthConfig>("/api/v1/auth/config")
      .then((c) => {
        if (alive) setConfig(c);
      })
      .catch(() => {
        if (alive) setConfig({ google_oauth: false, dev_login: false });
      });
    return () => {
      alive = false;
    };
  }, []);

  const startHref = next ? `/api/v1/auth/google/start?next=${encodeURIComponent(next)}` : "/api/v1/auth/google/start";

  const devSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const address = email.trim();
    if (!address) return;
    setBusy(true);
    setDevError(null);
    try {
      await api<User>("/api/v1/auth/dev-login", { method: "POST", json: { email: address } });
      window.location.assign(next || "/");
    } catch (err) {
      setDevError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <div className="auth-page">
      <header className="bar bar--focused">
        <div className="bar-inner">
          <a className="brand" href="/">
            <img className="brand-mark" src="/icon.svg" width={28} height={28} alt="" />
            <span className="brand-name">by KAMI</span>
            <span className="brand-tag">absensi</span>
          </a>
        </div>
      </header>
      <main className="auth-main">
        <section className="card auth-card">
          <h1>Absen di outlet, tepat waktu.</h1>
          <p className="auth-lede">
            Masuk dengan akun Google Anda. Absensi memerlukan lokasi GPS dan foto langsung dari kamera di outlet.
          </p>
          {message && <p className={`notice ${message.tone}`}>{message.text}</p>}

          {config === null && <p className="hint small">Memuat metode masuk…</p>}

          {config?.google_oauth && (
            <a className="btn primary block google" href={startHref}>
              <svg className="google-mark" viewBox="0 0 48 48" aria-hidden="true" focusable="false">
                <path
                  fill="#EA4335"
                  d="M24 9.5c3.54 0 6.71 1.22 9.21 3.6l6.85-6.85C35.9 2.38 30.47 0 24 0 14.62 0 6.51 5.38 2.56 13.22l7.98 6.19C12.43 13.72 17.74 9.5 24 9.5Z"
                />
                <path
                  fill="#4285F4"
                  d="M46.98 24.55c0-1.57-.15-3.09-.38-4.55H24v9.02h12.94c-.58 2.96-2.26 5.48-4.78 7.18l7.73 6c4.51-4.18 7.09-10.36 7.09-17.65Z"
                />
                <path
                  fill="#FBBC05"
                  d="M10.53 28.59c-.48-1.45-.76-2.99-.76-4.59s.27-3.14.76-4.59l-7.98-6.19C.92 16.46 0 20.12 0 24c0 3.88.92 7.54 2.56 10.78l7.97-6.19Z"
                />
                <path
                  fill="#34A853"
                  d="M24 48c6.48 0 11.93-2.13 15.89-5.81l-7.73-6c-2.15 1.45-4.92 2.3-8.16 2.3-6.26 0-11.57-4.22-13.47-9.91l-7.98 6.19C6.51 42.62 14.62 48 24 48Z"
                />
              </svg>
              <span>Masuk dengan Google</span>
            </a>
          )}

          {config && !config.google_oauth && !config.dev_login && (
            <p className="notice bad">Masuk dengan Google belum dikonfigurasi di server ini.</p>
          )}

          {config?.dev_login && (
            <form className="dev-login" onSubmit={(e) => void devSubmit(e)}>
              <p className="notice warn">
                Mode lokal (uji coba): masuk tanpa Google memakai email yang sudah terdaftar di database lokal ini.
              </p>
              <label>
                Email
                <input
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="nama@contoh.id"
                  autoComplete="username"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </label>
              <button type="submit" className="btn primary block" disabled={busy || !email.trim()}>
                {busy ? "Masuk…" : "Masuk (mode lokal)"}
              </button>
              {devError && <p className="error">{devError}</p>}
            </form>
          )}

          <p className="auth-foot">
            Akun baru akan berstatus <strong>menunggu persetujuan admin</strong>. Staf dan admin sama-sama masuk lewat
            akun Google.
          </p>
        </section>
        <p className="auth-foot auth-credit">Staff &amp; Admin · Google Sign-In</p>
      </main>
    </div>
  );
}
