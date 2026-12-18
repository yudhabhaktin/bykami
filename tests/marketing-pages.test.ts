import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";
import { byId, valueOf } from "@bykami/content";

const ROOT = join(import.meta.dirname, "..");
const read = (site: string) => readFileSync(join(ROOT, "sites", site, "dist", "index.html"), "utf8");

const root = read("root");
const booth = read("booth");
const dimsam = read("dimsamcong");

it("gives every homepage the shared site header/footer instead of the default chrome", () => {
  for (const [site, html] of [["root", root], ["booth", booth], ["dimsamcong", dimsam]]) {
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
  for (const [site, html] of [["root", root], ["booth", booth], ["dimsamcong", dimsam]]) {
    expect(html, site).not.toMatch(/embed\.js|instgrm|<iframe|<blockquote\b[^>]*instagram/i);
  }
});

it("root keeps the people-first order and adds three immediate routes", () => {
  const h1 = root.indexOf("<h1");
  const team = root.indexOf("Orang-orang di balik by KAMI");
  const social = root.indexOf("Keseharian tim");
  const biz = root.indexOf("Usaha kami");
  expect(h1).toBeGreaterThan(-1);
  expect(team).toBeGreaterThan(h1);
  expect(social).toBeGreaterThan(team);
  expect(biz).toBeGreaterThan(social);

  expect(root).toContain('href="https://studio.bykami.id/booking"');
  expect(root).toContain('href="https://booth.bykami.id/"');
  expect(root).toContain('href="https://dimsamcong.bykami.id/"');
  expect(root).toContain("Booking studio");
  expect(root).toContain("Sewa photobooth");
  expect(root).toContain("Dimsamcong Jajag");

  for (const src of ["/img/tim-01.jpg", "/img/tim-02.jpg"]) {
    expect(root).toContain(`src="${src}"`);
    expect(root).toContain(src.replace(".jpg", "-480.jpg"));
  }
  expect(root.match(/instagram\.com\/reel\//g)?.length ?? 0).toBeGreaterThanOrEqual(3);
});

it("booth renders every offering exactly once as a WhatsApp inquiry, not a booking", () => {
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
  expect(booth).toContain("Unlimited Photo");
  expect(booth).toContain("Limited Print");
  expect(booth).toContain("Unlimited Print");
  expect(booth).toContain("Tambahan opsional");
  expect(booth).toContain("Tanya tanggal via WhatsApp");
  expect(booth).toContain('href="#harga"');
  expect(booth.match(/instagram\.com\/p\//g)?.length ?? 0).toBe(6);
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
  expect(dimsam.match(/instagram\.com\/p\//g)?.length ?? 0).toBe(3);
  expect(dimsam.match(/<details\b/g)).toHaveLength(
    vertical.faqs.filter((f) => valueOf(f.answer) !== undefined).length,
  );
});
