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
              Masuk dengan Google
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
