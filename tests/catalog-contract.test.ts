import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { byId, offerLd, studioCatalog, studioOffering } from "@bykami/content";

it("renders each active package and only verified Offers in the studio build", () => {
  const html = readFileSync("sites/studio/dist/index.html", "utf8");
  const markup = html.replace(/<script\b[^>]*>.*?<\/script>/gs, "");
  const offers = [...html.matchAll(/<script[^>]+application\/ld\+json[^>]*>(.*?)<\/script>/gs)]
    .flatMap(m => JSON.parse(m[1]!))
    .flatMap(block => block.makesOffer ?? []);
  for (const s of studioCatalog.services) {
    const cards = [...markup.matchAll(new RegExp(`<li[^>]*data-offering="${s.id}"[^>]*>(.*?)</li>`, "gs"))];
    expect(cards, s.id).toHaveLength(1);
    const body = cards[0]![1]!;
    if (s.price_display === "quote") {
      expect(body).not.toMatch(/Rp|\/booking/);
      expect(body).toContain(encodeURIComponent(`Halo, boleh tanya harga ${s.name}?`));
    } else {
      expect(body).toContain("Rp. " + s.price_idr.toLocaleString("id-ID"));
      expect(body).toContain('href="/booking"');
    }
  }
  expect(offers).toEqual(studioCatalog.services.map(studioOffering)
    .map(o => offerLd(byId("studio"), o)).filter(Boolean));
  expect(readFileSync("sites/studio/dist/catalog-version.txt", "utf8")).toBe(studioCatalog.revision + "\n");
});
