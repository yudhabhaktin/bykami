import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";
import { byId, valueOf } from "@bykami/content";

const ROOT = join(import.meta.dirname, "..");
const read = (site: string) => readFileSync(join(ROOT, "sites", site, "dist", "index.html"), "utf8");

const root = read("root");
const studio = read("studio");
const booth = read("booth");
const dimsam = read("dimsamcong");

it("gives every homepage the shared site header/footer instead of the default chrome", () => {
  for (const [site, html] of [["root", root], ["studio", studio], ["booth", booth], ["dimsamcong", dimsam]]) {
    expect(html, site).toContain('class="site-header"');
    expect(html, site).toContain('class="site-footer"');
    expect(html, site).not.toMatch(/<header class="nav"/);
    expect(html, site).not.toMatch(/<footer class="footer"/);
    expect(html, site).toContain('class="sh-skip"');
    expect(html, site).toContain('id="main"');
    expect(html, site).toContain("sf-vector");
  }
});

it("removes every live Instagram/TikTok embed from the marketing homepages", () => {
  for (const [site, html] of [["root", root], ["studio", studio], ["booth", booth], ["dimsamcong", dimsam]]) {
    expect(html, site).not.toMatch(/embed\.js|instgrm|<iframe|<blockquote\b[^>]*instagram/i);
    expect(html, site).not.toContain('id="sosial"');
  }
});

it("root keeps the Studio hero, puts Usaha kami directly under it, then the team story", () => {
  const h1 = root.indexOf("<h1");
  const biz = root.indexOf("Usaha kami");
  const team = root.indexOf("Orang-orang di balik by KAMI");
  expect(h1).toBeGreaterThan(-1);
  expect(biz).toBeGreaterThan(h1);
  expect(team).toBeGreaterThan(biz);

  expect(root).toContain('href="https://studio.bykami.id/booking"');
  expect(root).toContain('href="https://booth.bykami.id/"');
  expect(root).toContain('href="https://dimsamcong.bykami.id/"');
  expect(root).toContain("Booking studio");
  expect(root).toContain("Sewa photobooth");
  expect(root).toContain("Dimsamcong Jajag");
  expect(root).toContain("Libur tim di Pulau Tabuhan, 2026.");
  expect(root).not.toMatch(/<figcaption/);
  expect(root).not.toContain("Keseharian tim");
  expect(root).not.toContain("Kabar studio");
  expect(root.match(/instagram\.com\/studiobykami\//g)?.length ?? 0).toBe(1);

  for (const src of ["/img/tim-01.jpg", "/img/tim-02.jpg"]) {
    expect(root).toContain(`src="${src}"`);
    expect(root).toContain(src.replace(".jpg", "-480.jpg"));
  }
  expect(root).toMatch(/class="hero-strip enter"/);
  const rootMain = root.match(/<main\b[^>]*>(.*?)<\/main>/s)![1]!;
  expect(rootMain).not.toMatch(/data-reveal/);
});

it("booth renders every offering once in Studio-style tabs as a WhatsApp inquiry, not a booking", () => {
  const vertical = byId("booth");
  expect(vertical.offerings).toHaveLength(11);
  expect(booth.match(/data-offering="/g)).toHaveLength(11);
  for (const o of vertical.offerings) {
    expect(booth.split(`data-offering="${o.id}"`)).toHaveLength(2);
  }
  const items = [...booth.matchAll(/<li\b[^>]*data-offering="([^"]+)"[^>]*>(.*?)<\/li>/gs)];
  expect(items).toHaveLength(11);
  for (const [, id, body] of items) {
    expect(body, id).toContain("https://wa.me/");
    expect(body, id).not.toContain('href="/booking"');
  }
  for (const id of ["unlimited-photo", "limited-print", "unlimited-print", "addon"]) {
    expect(booth).toContain(`id="tab-${id}"`);
    expect(booth).toContain(`href="#${id}"`);
  }
  const groups = [...booth.matchAll(/<section\b[^>]*data-group[^>]*>(.*?)<\/section>/gs)];
  expect(groups.map(g => g[1]!.match(/data-offering=/g)?.length)).toEqual([3, 3, 3, 2]);
  for (const group of groups) expect(group[0]).not.toMatch(/\shidden\b/);
  expect(booth).toContain("Unlimited Photo");
  expect(booth).toContain("Limited Print");
  expect(booth).toContain("Unlimited Print");
  expect(booth).toContain("Tambahan opsional");
  expect(booth).toContain("Tanya tanggal via WhatsApp");
  expect(booth).toContain('href="#harga"');
  expect(booth).toMatch(/class="packages"/);
  expect(booth).toContain("booth-hero-900.jpg");
  expect(booth).not.toContain("instagram.com");
  expect(booth).not.toContain("boothbykami");
  expect(booth).not.toContain("Jalan Yos Sudarso");
  expect(booth).toContain("Area layanan");
  expect(booth).toContain("Kami datang ke lokasi acaramu.");
  expect(booth.match(/<details\b/g)).toHaveLength(
    vertical.faqs.filter((f) => valueOf(f.answer) !== undefined).length,
  );
});

it("dimsamcong stays Stage 1: no invented menu, WhatsApp inquiry plus verified address", () => {
  const vertical = byId("dimsamcong");
  expect(vertical.indexable).toBe(false);
  expect(vertical.offerings).toHaveLength(0);
  expect(dimsam).not.toContain("data-offering=");
  expect(dimsam).not.toContain("Paket & harga");
  expect(dimsam).not.toMatch(/>Menu</);

  expect(dimsam).toContain("Tanya menu via WhatsApp");
  expect(dimsam).toContain("https://wa.me/62811222521?text=");
  expect(dimsam).toContain('href="#lokasi"');
  expect(dimsam).toContain("Lihat lokasi");
  expect(dimsam).toContain("Jalan Yos Sudarso, Jajag Barat (Hotel Surya)");
  expect(dimsam).toContain("https://studio.bykami.id/");
  expect(dimsam).not.toContain("maps.app.goo.gl");
  expect(dimsam).not.toContain("instagram.com");
  expect(dimsam).not.toContain("dimsamcong.jajag");
  expect(dimsam).toContain("/img/dimsam-steamer.svg");
  expect(dimsam.match(/<details\b/g)).toHaveLength(
    vertical.faqs.filter((f) => valueOf(f.answer) !== undefined).length,
  );
});
