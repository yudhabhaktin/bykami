import { useCallback, useEffect, useState } from "react";
import { api, errMessage, type ListResponse, type Outlet, type User } from "../../api";

function RegisterForm({ outlets, onCreated }: { outlets: Outlet[]; onCreated: () => void }) {
  const [email, setEmail] = useState("");
  const [fullName, setFullName] = useState("");
  const [employeeCode, setEmployeeCode] = useState("");
  const [role, setRole] = useState<"STAFF" | "ADMIN">("STAFF");
  const [outletIds, setOutletIds] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const toggle = (id: string) =>
    setOutletIds((ids) => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id]));

  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      await api<User>("/api/v1/admin/users", {
        method: "POST",
        json: {
          email: email.trim(),
          full_name: fullName.trim(),
          employee_code: employeeCode.trim(),
          role,
          outlet_ids: outletIds,
        },
      });
      setEmail("");
      setFullName("");
      setEmployeeCode("");
      setRole("STAFF");
      setOutletIds([]);
      onCreated();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="card">
      <h2>Daftarkan Staf</h2>
      <p className="hint">
        Masukkan alamat Google staf. Mereka langsung aktif dan bisa masuk dengan akun Google tersebut; admin tetap
        memilih peran dan outlet.
      </p>
      {error && <p className="error">{error}</p>}
      <div className="form-grid">
        <label>
          Email Google
          <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="nama@gmail.com" />
        </label>
        <label>
          Nama lengkap
          <input value={fullName} onChange={(e) => setFullName(e.target.value)} placeholder="Nama Staf" />
        </label>
        <label>
          Kode staf (opsional)
          <input value={employeeCode} onChange={(e) => setEmployeeCode(e.target.value.toUpperCase())} placeholder="STF-001" />
        </label>
        <label>
          Peran
          <select value={role} onChange={(e) => setRole(e.target.value as "STAFF" | "ADMIN")}>
            <option value="STAFF">Staf</option>
            <option value="ADMIN">Admin</option>
          </select>
        </label>
        <div className="span-2">
          <span className="muted small">Outlet yang ditugaskan</span>
          <div className="checks">
            {outlets.map((o) => (
              <label className="check" key={o.id}>
                <input type="checkbox" checked={outletIds.includes(o.id)} onChange={() => toggle(o.id)} />
                {o.name}
              </label>
            ))}
          </div>
        </div>
      </div>
      <button type="button" className="btn primary" onClick={() => void submit()} disabled={busy || !email.trim()}>
        {busy ? "Mendaftarkan…" : "Daftarkan Staf"}
      </button>
    </section>
  );
}

function UserCard({ user, outlets, onSaved }: { user: User; outlets: Outlet[]; onSaved: () => void }) {
  const [role, setRole] = useState(user.role);
  const [status, setStatus] = useState(user.status);
  const [fullName, setFullName] = useState(user.full_name);
  const [employeeCode, setEmployeeCode] = useState(user.employee_code);
  const [outletIds, setOutletIds] = useState<string[]>(user.outlet_ids);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);

  const toggle = (id: string) =>
    setOutletIds((ids) => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id]));

  const save = async (nextStatus?: User["status"]) => {
    setBusy(true);
    setError(null);
    setSaved(false);
    const targetStatus = nextStatus ?? status;
    try {
      await api<User>(`/api/v1/admin/users/${user.id}`, {
        method: "PATCH",
        json: {
          full_name: fullName.trim(),
          employee_code: employeeCode.trim(),
          role,
          status: targetStatus,
          outlet_ids: outletIds,
        },
      });
      setStatus(targetStatus);
      setSaved(true);
      onSaved();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const revoke = async () => {
    if (
      !window.confirm(
        `Cabut akses ${user.email}? Semua sesi diakhiri, outlet dilepas, dan status menjadi Nonaktif. Riwayat absensi tetap tersimpan.`,
      )
    ) {
      return;
    }
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      await api<User>(`/api/v1/admin/users/${user.id}/revoke`, { method: "POST" });
      setSaved(true);
      onSaved();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const deletePermanently = async () => {
    if (!window.confirm(`Hapus permanen akun ${user.email}? Tindakan ini tidak dapat dibatalkan.`)) return;
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      await api<{ deleted: boolean }>(`/api/v1/admin/users/${user.id}`, { method: "DELETE" });
      onSaved();
    } catch (e) {
      setError(errMessage(e));
      setBusy(false);
    }
  };

  return (
    <article className="card user-card">
      <div className="row between">
        <div>
          <strong>{user.email}</strong>
          <div className="muted small">
            {user.role} · {user.status}
            {user.employee_code ? ` · ${user.employee_code}` : ""}
          </div>
        </div>
        <span className={`badge ${user.status === "PENDING" ? "warn" : user.status === "ACTIVE" ? "ok" : "muted"}`}>
          {user.status === "PENDING" ? "Menunggu" : user.status === "ACTIVE" ? "Aktif" : "Nonaktif"}
        </span>
      </div>
      {user.status === "PENDING" && (
        <p className="notice warn">Akun Google baru mendaftar dan menunggu persetujuan. Periksa email lalu setujui.</p>
      )}
      {error && <p className="error">{error}</p>}
      {saved && <p className="notice ok">Disimpan.</p>}
      <div className="form-grid">
        <label>
          Nama lengkap
          <input value={fullName} onChange={(e) => setFullName(e.target.value)} />
        </label>
        <label>
          Kode staf
          <input value={employeeCode} onChange={(e) => setEmployeeCode(e.target.value.toUpperCase())} placeholder="STF-001" />
        </label>
        <label>
          Peran
          <select value={role} onChange={(e) => setRole(e.target.value as User["role"])}>
            <option value="STAFF">Staf</option>
            <option value="ADMIN">Admin</option>
          </select>
        </label>
        <label>
          Status
          <select value={status} onChange={(e) => setStatus(e.target.value as User["status"])}>
            <option value="PENDING">Menunggu</option>
            <option value="ACTIVE">Aktif</option>
            <option value="DISABLED">Nonaktif</option>
          </select>
        </label>
        <div className="span-2">
          <span className="muted small">Outlet yang ditugaskan</span>
          <div className="checks">
            {outlets.map((o) => (
              <label className="check" key={o.id}>
                <input type="checkbox" checked={outletIds.includes(o.id)} onChange={() => toggle(o.id)} />
                {o.name}
              </label>
            ))}
          </div>
        </div>
      </div>
      <div className="row gap wrap">
        <button type="button" className="btn" onClick={() => void save()} disabled={busy}>
          {busy ? "Menyimpan…" : "Simpan"}
        </button>
        {user.status === "PENDING" && (
          <button type="button" className="btn primary" onClick={() => void save("ACTIVE")} disabled={busy}>
            Setujui &amp; Aktifkan
          </button>
        )}
      </div>
      <div className="row gap wrap user-danger">
        {user.status !== "DISABLED" && (
          <button type="button" className="btn ghost small-btn danger" onClick={() => void revoke()} disabled={busy}>
            Hapus akses
          </button>
        )}
        <button
          type="button"
          className="btn ghost small-btn danger"
          onClick={() => void deletePermanently()}
          disabled={busy || user.has_attendance}
          title={user.has_attendance ? "Masih punya riwayat absensi — tidak bisa dihapus permanen." : undefined}
        >
          Hapus permanen
        </button>
      </div>
      {user.has_attendance && (
        <p className="hint small">
          Punya riwayat absensi — penghapusan permanen tidak tersedia; gunakan &ldquo;Hapus akses&rdquo;.
        </p>
      )}
    </article>
  );
}

export function AdminUsers() {
  const [users, setUsers] = useState<User[]>([]);
  const [outlets, setOutlets] = useState<Outlet[]>([]);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const [u, o] = await Promise.all([
        api<ListResponse<User>>("/api/v1/admin/users"),
        api<ListResponse<Outlet>>("/api/v1/admin/outlets"),
      ]);
      setUsers(u.items ?? []);
      setOutlets(o.items ?? []);
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <div className="stack">
      <h1>Staf &amp; Pengguna</h1>
      {error && <p className="error">{error}</p>}
      <RegisterForm outlets={outlets} onCreated={() => void load()} />
      {users.map((u) => (
        <UserCard key={`${u.id}-${u.updated_at ?? ""}-${u.status}`} user={u} outlets={outlets} onSaved={() => void load()} />
      ))}
      {users.length === 0 && (
        <section className="card">
          <p className="hint">Belum ada pengguna. Staf yang masuk pertama kali akan muncul di sini sebagai menunggu.</p>
        </section>
      )}
    </div>
  );
}
