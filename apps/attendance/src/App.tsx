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
      <header className="topbar">
        <div className="topbar-inner">
          <a
            className="brand"
            href="/"
            onClick={(e) => {
              e.preventDefault();
              navigate("/");
            }}
          >
            <img src="/pwa-192.png" width={28} height={28} alt="" />
            <span>
              Absensi <small>byKAMI</small>
            </span>
          </a>
          <div className="user-chip">
            <span className="user-email">{me.full_name || me.email}</span>
            <button type="button" className="btn ghost small-btn" onClick={() => void logout()}>
              Keluar
            </button>
          </div>
        </div>
        <nav className="nav" aria-label="Navigasi utama">
          {links.map((l) => (
            <a
              key={l.path}
              href={l.path}
              className={`nav-link ${activePath === l.path ? "active" : ""}`}
              onClick={(e) => {
                e.preventDefault();
                navigate(l.path);
              }}
            >
              {l.label}
            </a>
          ))}
        </nav>
      </header>
      <main className="container">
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
