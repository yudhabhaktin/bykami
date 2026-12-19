import { useCallback, useEffect, useState, type ReactElement } from "react";
import { ApiError, api, type User } from "./api";
import { LoginPage } from "./pages/Login";
import { StaffHome } from "./pages/StaffHome";
import { HistoryPage } from "./pages/History";
import { AdminDashboard } from "./pages/admin/Dashboard";
import { AdminAttendance } from "./pages/admin/Attendance";
import { AdminOutlets } from "./pages/admin/Outlets";
import { AdminUsers } from "./pages/admin/Users";
import { AdminSystem } from "./pages/admin/System";
import { SettingsPage } from "./pages/Settings";

const STAFF_LINKS = [
  { path: "/", label: "Absen" },
  { path: "/history", label: "Riwayat" },
  { path: "/settings", label: "Pengaturan" },
];

const ADMIN_LINKS = [
  { path: "/admin", label: "Dashboard" },
  { path: "/admin/attendance", label: "Kehadiran" },
  { path: "/admin/outlets", label: "Outlet" },
  { path: "/admin/users", label: "Staf" },
  { path: "/admin/system", label: "Sistem" },
  { path: "/settings", label: "Pengaturan" },
];

export default function App() {
  const [me, setMe] = useState<User | null | "loading">("loading");
  const [path, setPath] = useState(window.location.pathname);
  const [logoutError, setLogoutError] = useState<string | null>(null);

  useEffect(() => {
    const onPop = () => setPath(window.location.pathname);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const refreshMe = useCallback(() => {
    api<User>("/api/v1/auth/me")
      .then((u) => setMe(u))
      .catch(() => setMe(null));
  }, []);

  useEffect(() => {
    refreshMe();
  }, [refreshMe]);

  const navigate = useCallback((to: string) => {
    window.history.pushState(null, "", to);
    setPath(window.location.pathname);
    window.scrollTo(0, 0);
  }, []);

  const logout = async () => {
    setLogoutError(null);
    try {
      await api<void>("/api/v1/auth/logout", { method: "POST" });
    } catch (e) {
      // Only an already-dead session counts as logged out. On any other
      // failure the HttpOnly cookie is still live on this shared device.
      if (!(e instanceof ApiError) || e.status !== 401) {
        setLogoutError("Keluar gagal — sesi mungkin masih aktif. Periksa koneksi lalu coba lagi.");
        return;
      }
    }
    setMe(null);
    navigate("/");
  };

  if (me === "loading") return <div className="app-loading">Memuat…</div>;

  const statusParam = new URLSearchParams(window.location.search).get("status");
  if (me === null) return <LoginPage status={statusParam} next={loginNext()} />;

  const isAdmin = me.role === "ADMIN";
  // Admins get the admin tabs only and land on the dashboard: the staff home
  // needs an outlet assignment and reads as "nothing here" to an admin.
  const links = isAdmin ? ADMIN_LINKS : STAFF_LINKS;
  const activePath = isAdmin && (path === "/" || path === "/history") ? "/admin" : path;

  let page: ReactElement;
  if (path === "/") {
    page = isAdmin ? <AdminDashboard /> : <StaffHome user={me} onNavigate={navigate} />;
  } else if (path === "/history") {
    page = isAdmin ? <AdminDashboard /> : <HistoryPage />;
  } else if (path === "/admin" || path === "/admin/") {
    page = isAdmin ? <AdminDashboard /> : <Forbidden />;
  } else if (path === "/admin/attendance") {
    page = isAdmin ? <AdminAttendance /> : <Forbidden />;
  } else if (path === "/admin/outlets") {
    page = isAdmin ? <AdminOutlets /> : <Forbidden />;
  } else if (path === "/admin/users") {
    page = isAdmin ? <AdminUsers /> : <Forbidden />;
  } else if (path === "/admin/system") {
    page = isAdmin ? <AdminSystem /> : <Forbidden />;
  } else if (path === "/settings") {
    page = <SettingsPage user={me} />;
  } else {
    page = (
      <section className="card">
        <h2>Halaman tidak ditemukan</h2>
        <button type="button" className="btn" onClick={() => navigate("/")}>
          Ke beranda
        </button>
      </section>
    );
  }

  return (
    <div className="app">
      <a className="skip-link" href="#main">
        Lewati ke konten
      </a>
      <header className="bar">
        <div className="bar-inner">
          <a
            className="brand"
            href="/"
            onClick={(e) => {
              e.preventDefault();
              navigate("/");
            }}
          >
            <img className="brand-mark" src="/icon.svg" width={28} height={28} alt="" />
            <span className="brand-name">by KAMI</span>
            <span className="brand-tag">absensi</span>
          </a>
          <nav className="main-nav" aria-label="Navigasi utama">
            {links.map((l) => (
              <a
                key={l.path}
                href={l.path}
                aria-current={activePath === l.path ? "page" : undefined}
                onClick={(e) => {
                  e.preventDefault();
                  navigate(l.path);
                }}
              >
                {l.label}
              </a>
            ))}
          </nav>
          <details className="account">
            <summary aria-label="Akun saya" title="Akun saya">
              <svg
                className="icon"
                width="24"
                height="24"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <circle cx="12" cy="12" r="10" />
                <circle cx="12" cy="10" r="4" />
                <path d="M18 20a6 6 0 0 0-12 0" />
              </svg>
            </summary>
            <div className="account-panel">
              <div className="account-info">
                <span className="account-kicker">Masuk sebagai</span>
                <strong className="account-name">{me.full_name || me.email}</strong>
                <span className="account-role">
                  {me.role === "ADMIN" ? "Admin" : "Staf"}
                  {me.employee_code ? ` · ${me.employee_code}` : ""}
                </span>
              </div>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void logout();
                }}
              >
                <button type="submit" className="btn ghost account-exit">
                  <svg
                    className="icon"
                    width="20"
                    height="20"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.8"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                    focusable="false"
                  >
                    <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
                    <path d="m16 17 5-5-5-5" />
                    <path d="M21 12H9" />
                  </svg>
                  Keluar
                </button>
              </form>
            </div>
          </details>
        </div>
      </header>
      <main id="main" className={`app-main ${path.startsWith("/admin") ? "app-main--wide" : ""}`}>
        {logoutError && (
          <div className="notice bad" role="alert">
            {logoutError}
          </div>
        )}
        {page}
        <InstallHint />
      </main>
    </div>
  );
}

/** Same-origin path (minus the ?status flag) to come back to after Google sign-in. */
function loginNext(): string {
  const params = new URLSearchParams(window.location.search);
  params.delete("status");
  const qs = params.toString();
  const here = window.location.pathname + (qs ? `?${qs}` : "");
  return here === "/" ? "" : here;
}

/** Subtle iOS Safari "Add to Home Screen" hint; dismissible and never shown in standalone mode. */
function InstallHint() {
  const [dismissed, setDismissed] = useState(() => {
    try {
      return window.localStorage.getItem("bykami-a2hs-dismissed") === "1";
    } catch {
      return true;
    }
  });
  if (dismissed) return null;
  const ua = navigator.userAgent;
  const isIOS = /iPhone|iPad|iPod/.test(ua);
  const standalone =
    window.matchMedia("(display-mode: standalone)").matches ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true;
  if (standalone || !isIOS) return null;
  return (
    <div className="a2hs" role="note">
      <span>
        Pasang ke Home Screen: ketuk <strong>Bagikan</strong> → <strong>Tambah ke Layar Utama</strong>.
      </span>
      <button
        type="button"
        className="btn ghost small-btn"
        onClick={() => {
          try {
            window.localStorage.setItem("bykami-a2hs-dismissed", "1");
          } catch {
            /* private mode */
          }
          setDismissed(true);
        }}
      >
        Tutup
      </button>
    </div>
  );
}

function Forbidden() {
  return (
    <section className="card">
      <h2>Khusus admin</h2>
      <p className="hint">Halaman ini hanya untuk peran Admin.</p>
    </section>
  );
}
