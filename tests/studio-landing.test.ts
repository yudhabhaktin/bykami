import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { byId } from "@bykami/content";

const html = readFileSync("sites/studio/dist/index.html", "utf8");

it("serves four readable Studio groups with each offering exactly once before JS", () => {
  const groups = [...html.matchAll(/<section\b[^>]*data-group[^>]*>(.*?)<\/section>/gs)];
  expect(groups.map(g => g[1]!.match(/data-offering=/g)?.length)).toEqual([7, 4, 3, 5]);
  for (const offering of byId("studio").offerings) {
    expect(html.split(`data-offering="${offering.id}"`)).toHaveLength(2);
  }
  for (const group of groups) expect(group[0]).not.toMatch(/\shidden\b/);
});

it("keeps rates tied to their units and outdoor quotes on WhatsApp only", () => {
  const items = [...html.matchAll(/<li\b[^>]*data-offering="([^"]+)"[^>]*>(.*?)<\/li>/gs)];
  expect(items).toHaveLength(19);
  for (const [, id, body] of items) {
    if (/^(fotografer|photographer|videographer)-/.test(id!)) {
      expect(body).toContain('href="https://wa.me/');
      expect(body).not.toMatch(/Rp|\/booking/);
    } else {
      expect(body).toContain("Rp. ");
      if (id!.startsWith("photobox-")) {
        expect(body).not.toContain("per orang");
        expect(body).not.toContain("/ orang");
        expect(body).toContain("10 menit 1-5 orang");
        expect(body).toContain("2 strip print 2R tiap orang");
      }
      if (id === "pas-formal") expect(body).toContain("per orang");
      if (id === "pas-marry-me" || id === "pas-kedinasan") expect(body).toContain("per 2 orang");
    }
  }
});

it("links every priced package to the booking chooser and drops the old social link list", () => {
  const items = [...html.matchAll(/<li\b[^>]*data-offering="([^"]+)"[^>]*>(.*?)<\/li>/gs)];
  for (const [, id, body] of items) {
    if (/^(fotografer|photographer|videographer)-/.test(id!)) {
      expect(body).not.toContain('href="/booking"');
    } else {
      expect(body).toContain('href="/booking"');
    }
  }
  expect(html).not.toContain("Kabar studio");
  expect(html).not.toContain("social-post");
});

it("retains six unique prints, both hero links, five steps and seven native answers", () => {
  const main = html.match(/<main\b[^>]*>(.*?)<\/main>/s)![1]!;
  const prints = [...main.matchAll(/<img src="(\/img\/studio-\d+.jpg)" alt="[^"]+"/g)];
  expect(prints).toHaveLength(6);
  expect(new Set(prints.map(m => m[1])).size).toBe(6);
  expect(main).toMatch(/href="\/booking".*href="#harga".*<img/s);
  expect(main.match(/<ol\b[^>]*>(.*?)<\/ol>/s)![1]!.match(/<li\b/g)).toHaveLength(5);
  expect(main.match(/<details\b/g)).toHaveLength(7);
  expect(main).not.toMatch(/href="https:\/\/www\.(instagram|tiktok)\.com\//);
  expect(main).not.toMatch(/embed\.js|instgrm|<iframe|instagram-media|tiktok-embed|social-post/);
});

it("uses the owner-supplied Google Maps link in the simplified footer", () => {
  expect(html).toContain('class="site-footer"');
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
    "list-checks", "calendar-clock", "map-pin", "aperture",
    "message-circle", "calendar-check", "chevron-down",
  ]) {
    expect(main).toContain(`data-icon="${name}"`);
  }
  expect(main).not.toMatch(/data-icon="[^"]+"[^>]*role="img"/);
  expect(main).toMatch(/<svg class="bg-vector bg-frame"[^>]*aria-hidden="true"/);
  expect(main).not.toContain("bg-contact");
  expect(main).not.toContain("bg-lens");
  expect(main).not.toContain('class="figures"');
  expect(main).toMatch(/<svg class="bg-reel"[^>]*aria-hidden="true"/);
  expect(html).toContain("sf-vector");
});

it("renders the Studio header consistent with the footer", () => {
  expect(html).toContain('class="site-header"');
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


it("shows the fifth Photobox room Lighting with the four-line copy and a per-person note", () => {
  const main = html.match(/<main\b[^>]*>(.*?)<\/main>/s)![1]!;
  expect(main).toContain('data-offering="photobox-lighting"');
  expect(main).toMatch(/<li\b[^>]*data-offering="photobox-lighting"[^>]*>(?:(?!<\/li>).)*Lighting(?:(?!<\/li>).)*Rp\. 30\.000(?:(?!<\/li>).)*10 menit 1-5 orang(?:(?!<\/li>).)*2 strip print 2R tiap orang/s);
  expect(main).toContain("Harga photobox berlaku per orang.");
});

it("renders the catalog copy, group notes and revision", () => {
  for (const label of ["MINI", "Pas Foto (close up)", "Marry Me (pas foto)", "Pas Foto Nikah Dinas",
    "Fotografer Studio", "Harga photobox berlaku per orang.", "Di studio", "Luar studio"]) {
    expect(html).toContain(label);
  }
  const fixture = JSON.parse(readFileSync("packages/content/src/catalog/studio.json", "utf8"));
  expect(readFileSync("sites/studio/dist/catalog-version.txt", "utf8")).toBe(fixture.revision + "\n");
});
