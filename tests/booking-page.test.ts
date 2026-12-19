import { describe, expect, it } from "vitest";
import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";

/**
 * Booking is the studio's transactional page, so its contract is different from
 * the marketing homepages: it must keep the flow, the no-JS handoff and the
 * honest availability states. These assertions run against the built page —
 * the same HTML a browser receives — so a component edit cannot quietly drop a
 * shared shell or an accessible label.
 */
const root = resolve(import.meta.dirname, "..");
const pagePath = resolve(root, "sites/studio/dist/booking/index.html");
const exists = existsSync(pagePath);
const booking = exists ? readFileSync(pagePath, "utf8") : "";
const flat = booking.replace(/\s+/g, " ");

describe("Studio booking page", () => {
  it.skipIf(!exists)("rides the shared Studio header, footer and design shell", () => {
    expect(booking).toContain('class="site-header"');
    expect(booking).toContain('class="site-footer"');
    expect(booking).toContain('class="wrap marketing-home booking-home"');
    expect(booking).toMatch(/<h1\b[^>]*>Booking studio<\/h1>/);
    expect(booking).toContain("Booking tanpa DP");
    expect(booking).not.toContain('class="nav"');
  });

  it.skipIf(!exists)("keeps the single-page four-step flow and its no-JS fallback", () => {
    for (const step of ["service", "time", "details", "done"]) {
      expect(booking).toContain(`data-step="${step}"`);
    }
    expect(booking).toContain('data-flow');
    expect(booking).toContain('class="fallback"');
    expect(flat).toContain("Untuk memilih jam sendiri, aktifkan JavaScript.");
    expect(flat).toContain("chat admin lewat WhatsApp");
    expect(booking).toContain('href="/#harga"');
    expect(booking).toContain("data-crumbs");
    expect(booking).toContain('aria-label="Langkah booking"');
    expect(booking).toContain("Pilih paket");
    expect(booking).toContain("Pilih tanggal dan jam");
    expect(booking).toContain("Data diri");
    expect(booking).toContain("Booking berhasil!");
    expect(booking).toContain("Konfirmasi booking");
    expect(booking).toContain("data-backdrop-options");
  });

  it.skipIf(!exists)("labels every form control and keeps the booking terms", () => {
    for (const label of ["Nama", "No WhatsApp", "Email", "Jumlah orang", "Background", "Syarat dan ketentuan"]) {
      expect(booking).toContain(label);
    }
    for (const id of ["nama", "wa", "email", "orang", "background", "setuju"]) {
      expect(booking).toContain(`id="${id}"`);
      expect(booking).toContain(`for="${id}"`);
    }
    expect(booking).toContain('aria-describedby="wa-hint"');
    expect(booking).toContain('aria-describedby="background-hint"');
    expect(booking).toContain("Saya setuju dengan syarat dan ketentuan di atas.");
    expect(flat).toContain("paling lambat 6 jam sebelum sesi");
    expect(booking).toContain("data-error");
    expect(booking).toContain('aria-live="polite"');
  });

  it.skipIf(!exists)("renders booked times as labelled grey disabled chips with a legend and full-day state", () => {
    expect(booking).toContain("data-times-legend");
    expect(flat).toContain("Jam berwarna abu-abu sudah terpesan. Semua waktu dalam WIB.");
    expect(booking).toContain("data-times-full");
    expect(flat).toContain("Semua jam yang ditampilkan sudah terpesan. Pilih tanggal lain untuk melihat jadwal tersedia.");
    expect(booking).toContain("data-times-empty");
    expect(booking).toContain("data-times-status");
    expect(booking).toContain("booked: {}");
    expect(booking).toContain('data.booked || []');
    expect(booking).toContain('b.className = "time is-booked tabular"');
    expect(booking).toContain("b.disabled = true");
    expect(booking).toContain('stateLabel.textContent = "Terpesan"');
    expect(booking).toContain("WIB, sudah terpesan");
  });

  it.skipIf(!exists)("does not claim a Google Calendar sync and labels the optional customer link", () => {
    expect(flat).toContain("Tambahkan ke Google Calendar");
    expect(booking).not.toMatch(/terhubung(?: ke)? Google Calendar|tersambung Google Calendar|sinkron(?:isasi)? Google Calendar/i);
    expect(booking).not.toMatch(/ langsung tersimpan di Google Calendar/i);
    expect(booking).toContain("/v1/booking/availability?service=");
    expect(booking).toContain('"/v1/booking/services"');
  });

  it.skipIf(!exists)("gives Photobox LIGHTING a real result thumbnail on its booking card", () => {
    expect(booking).toContain('"photobox-lighting": "photobox-lighting"');
    expect(booking).toContain('"photobox-lighting": "Contoh hasil di bilik Photobox LIGHTING"');
    expect(existsSync(resolve(root, "sites/studio/public/img/paket/photobox-lighting.jpg"))).toBe(true);
  });

  it.skipIf(!exists)("formats card prices as Rp. and removes the per-card /orang suffix with a shared note", () => {
    expect(booking).toContain("Harga photobox berlaku per orang.");
    expect(booking).toContain('function rupiah(n) { return "Rp. " + idr.format(n); }');
    expect(booking).not.toContain(" / orang</span>");
    expect(booking).toContain("spec(s, photobox)");
    expect(booking).toContain('if (photobox) return s.duration_minutes + " menit " + s.headcount_min + "-" + max + " orang";');
  });

  it.skipIf(!exists)("replaces the horizontal day strip with an accessible month calendar", () => {
    expect(booking).toContain('data-prev-month');
    expect(booking).toContain('data-next-month');
    expect(booking).toContain('data-month-label');
    expect(booking).toContain('data-cal-body');
    expect(booking).toContain('class="cal-table"');
    expect(booking).toContain('data-cal-status');
    expect(booking).not.toContain('class="days scroll-x"');
    expect(booking).toContain('aria-label="Kalender tanggal"');
    expect(booking).toContain('aria-label="Bulan sebelumnya"');
    expect(booking).toContain('aria-label="Bulan berikutnya"');
    expect(booking).toContain('data-date=');
    expect(booking).toContain('aria-pressed');
    expect(booking).toContain('aria-current="date"');
    expect(flat).toContain("Tersedia");
    expect(flat).toContain("Penuh");
    expect(flat).toContain("Tidak tersedia");
    expect(booking).toContain("Belum ada jadwal tersedia di bulan ini.");
    expect(booking).toContain("MONTH_NAMES");
    expect(booking).toContain("wibToday");
    expect(booking).not.toContain("class=\"day\"");
  });
});

