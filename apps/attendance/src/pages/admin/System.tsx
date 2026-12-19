import { useCallback, useEffect, useState } from "react";
import { api, errMessage, type CleanupResult, type CleanupRun, type ListResponse, type OutboxRow } from "../../api";

export function AdminSystem() {
  const [runs, setRuns] = useState<CleanupRun[]>([]);
  const [outbox, setOutbox] = useState<OutboxRow[]>([]);
  const [result, setResult] = useState<CleanupResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const [r, o] = await Promise.all([
        api<ListResponse<CleanupRun>>("/api/v1/admin/cleanup/runs"),
        api<ListResponse<OutboxRow>>("/api/v1/admin/outbox"),
      ]);
      setRuns(r.items ?? []);
      setOutbox(o.items ?? []);
    } catch (e) {
      setError(errMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const runCleanup = async (dryRun: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const res = await api<CleanupResult>("/api/v1/admin/cleanup/run", { method: "POST", json: { dryRun } });
      setResult(res);
      await load();
    } catch (e) {
      setError(errMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="stack">
      <h1>Sistem &amp; Retensi Foto</h1>
      <p className="hint">
        Foto disimpan 7 hari sejak absensi lalu dihapus otomatis (pembersihan harian 19:15 UTC / 02:15 WIB). Baris
        absensi tidak pernah dihapus.
      </p>
      {error && <p className="error">{error}</p>}

      <section className="card">
        <div className="row gap wrap">
          <button type="button" className="btn" onClick={() => void runCleanup(true)} disabled={busy}>
            Uji (Dry Run)
          </button>
          <button type="button" className="btn primary" onClick={() => void runCleanup(false)} disabled={busy}>
            Jalankan Pembersihan Sekarang
          </button>
        </div>
        {result && (
          <div className="notice ok">
            {result.dry_run ? "Dry run" : "Pembersihan selesai"}: {result.scanned_count} diperiksa, {result.deleted_count}{" "}
            dihapus, {result.failed_count} gagal · {result.duration_ms} ms
            {result.error_sample ? ` · ${result.error_sample}` : ""}
          </div>
        )}
      </section>

      <section className="card flush">
        <h2 className="pad">Riwayat Pembersihan</h2>
        <div className="table-wrap">
          <div className="table system-table records-table">
            <div className="tr th">
              <span>Mulai (UTC)</span>
              <span>Jenis</span>
              <span>Mode</span>
              <span>Diperiksa</span>
              <span>Dihapus</span>
              <span>Gagal</span>
              <span>Durasi</span>
            </div>
            {runs.map((r) => (
              <div className="tr" key={r.id}>
                <span data-label="Mulai (UTC)" className="cell-primary">{r.started_at}</span>
                <span data-label="Jenis">{r.trigger_type}</span>
                <span data-label="Mode">{r.dry_run ? "Dry run" : "Hapus"}</span>
                <span data-label="Diperiksa">{r.scanned_count}</span>
                <span data-label="Dihapus">{r.deleted_count}</span>
                <span data-label="Gagal">{r.failed_count}</span>
                <span data-label="Durasi">{r.duration_ms} ms</span>
              </div>
            ))}
          </div>
        </div>
        {runs.length === 0 && <p className="hint pad">Belum ada pembersihan tercatat.</p>}
      </section>

      <section className="card flush">
        <h2 className="pad">Antrean Notifikasi</h2>
        <div className="table-wrap">
          <div className="table system-table system-table--outbox records-table">
            <div className="tr th">
              <span>Saluran</span>
              <span>Status</span>
              <span>Percobaan</span>
              <span>Coba lagi</span>
              <span>Error terakhir</span>
            </div>
            {outbox.map((o) => (
              <div className="tr" key={o.id}>
                <span data-label="Saluran" className="cell-primary">{o.channel}</span>
                <span data-label="Status">
                  <span className={`badge ${o.status === "SENT" ? "ok" : o.status === "FAILED" ? "bad" : "warn"}`}>
                    {o.status}
                  </span>
                </span>
                <span data-label="Percobaan">{o.attempt_count}</span>
                <span data-label="Coba lagi">{o.next_retry_at}</span>
                <span data-label="Error terakhir" className="small">{o.last_error || "—"}</span>
              </div>
            ))}
          </div>
        </div>
        {outbox.length === 0 && <p className="hint pad">Belum ada notifikasi.</p>}
      </section>
    </div>
  );
}
