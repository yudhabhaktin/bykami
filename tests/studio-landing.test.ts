import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { byId } from "@bykami/content";

const html = readFileSync("sites/studio/dist/index.html", "utf8");

it("serves four readable Studio groups with each offering exactly once before JS", () => {
  const groups = [...html.matchAll(/<section\b[^>]*data-group[^>]*>(.*?)<\/section>/gs)];
  expect(groups.map(g => g[1]!.match(/data-offering=/g)?.length)).toEqual([7, 3, 3, 4]);
  for (const offering of byId("studio").offerings) {
    expect(html.split(`data-offering="${offering.id}"`)).toHaveLength(2);
  }
  for (const group of groups) expect(group[0]).not.toMatch(/\shidden\b/);
});

it("keeps rates tied to their units and outdoor quotes on WhatsApp only", () => {
  const items = [...html.matchAll(/<li\b[^>]*data-offering="([^"]+)"[^>]*>(.*?)<\/li>/gs)];
  expect(items).toHaveLength(17);
  for (const [, id, body] of items) {
    if (/^(foto|video)grafer-/.test(id!)) {
      expect(body).toContain('href="https://wa.me/');
      expect(body).not.toMatch(/Rp|\/booking/);
    } else {
      expect(body).toContain("Rp");
      if (id!.startsWith("photobox-") || id === "pas-foto") expect(body).toContain("per orang");
      if (id === "marry-me" || id === "nikah-dinas") expect(body).toContain("per 2 orang");
    }
  }
});

it("links every priced package to the booking chooser and labels social links with their captions", () => {
  const items = [...html.matchAll(/<li\b[^>]*data-offering="([^"]+)"[^>]*>(.*?)<\/li>/gs)];
  for (const [, id, body] of items) {
    if (/^(fotografer|videografer)-/.test(id!)) {
      expect(body).not.toContain('href="/booking"');
    } else {
      expect(body).toContain('href="/booking"');
    }
  }
  expect(html).not.toMatch(/>Post \d+</);
  expect(html).not.toMatch(/>Video \d+</);
  expect(html).toContain("Pengen pas foto tapi juga bisa sambil seru-seruan");
});

it("retains six unique prints, both hero links, five steps and nine native answers", () => {
  const main = html.match(/<main\b[^>]*>(.*?)<\/main>/s)![1]!;
  const prints = [...main.matchAll(/<img src="(\/img\/studio-\d+.jpg)" alt="[^"]+"/g)];
  expect(prints).toHaveLength(6);
  expect(new Set(prints.map(m => m[1])).size).toBe(6);
  expect(main).toMatch(/href="\/booking".*href="#harga".*<img/s);
  expect(main.match(/<ol\b[^>]*>(.*?)<\/ol>/s)![1]!.match(/<li\b/g)).toHaveLength(5);
  expect(main.match(/<details\b/g)).toHaveLength(9);
  expect(main.match(/href="https:\/\/www\.(instagram|tiktok)\.com\//g)).toHaveLength(8);
  expect(main).not.toMatch(/embed\.js|<iframe|<blockquote/);
});

it("uses the owner-supplied Google Maps link in the simplified footer", () => {
  expect(html).toContain('class="studio-footer"');
  expect(html).toMatch(
    /<a[^>]*href="https:\/\/maps\.app\.goo\.gl\/w4JVKKR2VUjhZdBM7\?g_st=ic"[^>]*target="_blank"/,
  );
  expect(html).toContain("Petunjuk arah");
  expect(html).not.toContain('class="footer"');
});

it("uses one local inline icon family and a drawn photostrip ornament", () => {
  const main = html.match(/<main\b[^>]*>(.*?)<\/main>/s)![1]!;
  expect(main).toMatch(/<svg class="hero-strip enter"[^>]*aria-hidden="true"/);
  expect(main).not.toMatch(/<img[^>]+src="[^"]*icons\//);
  for (const name of [
    "clock", "users", "printer", "smile", "camera", "contact", "video",
    "list-checks", "calendar-clock", "map-pin", "aperture", "arrow-up-right",
    "message-circle", "calendar-check", "chevron-down", "instagram", "tiktok",
  ]) {
    expect(main).toContain(`data-icon="${name}"`);
  }
  expect(main).not.toMatch(/data-icon="[^"]+"[^>]*role="img"/);
  for (const cls of ["bg-frame", "bg-contact"]) {
    expect(main).toMatch(new RegExp(`<svg class="bg-vector ${cls}"[^>]*aria-hidden="true"`));
  }
  expect(main).not.toContain("bg-lens");
  expect(main).not.toContain('class="figures"');
  expect(main).toMatch(/<svg class="bg-reel"[^>]*aria-hidden="true"/);
  expect(html).toContain("sf-vector");
});

it("renders the Studio header consistent with the footer", () => {
  expect(html).toContain('class="studio-header"');
  expect(html).not.toMatch(/<header class="nav"/);
  expect(html).toMatch(/<a class="sh-brand"[^>]*href="\/"[^>]*>.*?<span class="sh-full"[^>]*>studio by KAMI<\/span>/s);
  expect(html).toContain('aria-label="Vertikal lain"');
  expect(html).toMatch(/<a class="sh-parent"[^>]*href="https:\/\/bykami\.id"[^>]*title="Landing page by KAMI"/);
  expect(html).toContain('data-icon="arrow-up-right"');
  for (const href of ["https://bykami.id", "https://booth.bykami.id", "https://dimsamcong.bykami.id"]) {
    expect(html).toContain(`href="${href}"`);
  }
  expect(html).toContain('aria-label="Instagram @studiobykami"');
  expect(html).toContain('aria-label="TikTok @studiobykami"');
  expect(html).toMatch(/<svg class="sh-vector"[^>]*aria-hidden="true"/);
});
