import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { byId, studioGoogleReviews, verticals, type Vertical } from "@bykami/content";

/**
 * The landing audit of 2026-12-19, as a contract against built output: one
 * social card per site, a real 404 page, cache/HSTS headers, structured-data
 * gap-fill that never outruns provenance, the hub's verified NAP and price
 * anchor, real Google reviews on the studio page, trailing-slash canonicals for
 * the two sub-pages, and WebP sources beside every JPEG.
 *
 * Requires `pnpm -r build` with BYKAMI_INDEXABLE=true first (CI's verify job
 * builds that way; a preview build legitimately says noindex everywhere).
 */
const ROOT = new URL("..", import.meta.url).pathname;
const distOf = (id: string) => join(ROOT, "sites", id, "dist");
const read = (id: string, file: string) => readFileSync(join(distOf(id), file), "utf8");

const jsonLd = (html: string): Record<string, unknown>[] =>
  [...html.matchAll(/<script type="application\/ld\+json">(.*?)<\/script>/gs)].map((m) =>
    JSON.parse(m[1]!),
  );

const textOf = (html: string) =>
  html
    .replace(/<script[\s\S]*?<\/script>/g, " ")
    .replace(/<style[\s\S]*?<\/style>/g, " ")
    .replace(/<[^>]+>/g, " ")
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/\s+/g, " ");

/** width/height from a JPEG's SOFn segment — the bytes WhatsApp reads. */
const jpegSize = (buf: Buffer): { width: number; height: number } => {
  let i = 2;
  while (i < buf.length) {
    if (buf[i] !== 0xff) { i++; continue; }
    const marker = buf[i + 1]!;
    if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) {
      return { height: buf.readUInt16BE(i + 5), width: buf.readUInt16BE(i + 7) };
    }
    i += 2 + buf.readUInt16BE(i + 2);
  }
  throw new Error("No SOF segment in JPEG");
};

beforeAll(() => {
  for (const v of verticals) {
    if (!existsSync(join(distOf(v.id), "index.html"))) {
      throw new Error(`No build for ${v.id}. Run \`pnpm -r build\` first.`);
    }
  }
});

describe.each(verticals.map((v) => [v.id, v] as const))("%s — audit contract", (id, vertical: Vertical) => {
  const html = read(id, "index.html");

  it("publishes one 1200×630 social card with a Twitter card", () => {
    for (const needle of [
      `<meta property="og:image" content="https://${vertical.hostname}/img/og.jpg">`,
      `<meta property="og:site_name" content="${vertical.displayName}">`,
      '<meta property="og:image:width" content="1200">',
      '<meta property="og:image:height" content="630">',
      '<meta name="twitter:card" content="summary_large_image">',
      `<meta name="twitter:image" content="https://${vertical.hostname}/img/og.jpg">`,
    ]) {
      expect(html, needle).toContain(needle);
    }
    const jpg = readFileSync(join(distOf(id), "img", "og.jpg"));
    expect(jpg.subarray(0, 2).toString("hex")).toBe("ffd8");
    expect(jpegSize(jpg)).toEqual({ width: 1200, height: 630 });
    expect(jpg.length).toBeLessThan(400 * 1024);
  });

  it("serves a real 404 page kept out of the index and the sitemap", () => {
    const notFound = read(id, "404.html");
    expect(notFound).toContain("Halaman tidak ditemukan");
    expect(notFound).toContain('name="robots" content="noindex, nofollow"');
    expect(notFound).not.toContain('rel="canonical"');
    expect(notFound).toContain('class="site-header"');
    expect(notFound).toContain('class="site-footer"');
    expect(notFound).toContain("https://bykami.id");
    expect(read(id, "sitemap-0.xml")).not.toContain("404");
  });

  it("sends HSTS and long-lived cache headers for hashed assets", () => {
    const headers = read(id, "_headers");
    expect(headers).toContain("Strict-Transport-Security: max-age=31536000");
    expect(headers).toContain("/_astro/*");
    expect(headers).toContain("Cache-Control: public, max-age=31536000, immutable");
    expect(headers).toContain("/img/*");
    expect(headers).toContain("Cache-Control: public, max-age=2592000");
    const shouldIndex = process.env["BYKAMI_INDEXABLE"] === "true" && vertical.indexable;
    expect(headers.includes("X-Robots-Tag")).toBe(!shouldIndex);
  });
});

describe("root hub", () => {
  const html = read("root", "index.html");
  const text = textOf(html);

  it("publishes the verified studio NAP, hours, WhatsApp and catalogue-anchored from-prices", () => {
    expect(text).toContain("Jalan Yos Sudarso, Jajag Barat (Hotel Surya), Jajag, Gambiran, Banyuwangi, Jawa Timur");
    expect(text).toContain("Setiap hari 09.00–21.00 WIB");
    expect(text).toContain("+62 811-377-710");
    expect(text).toContain("Self photo mulai");
    expect(text).toContain("Rp 45.000");
    expect(text).toContain("Photobox mulai");
    expect(text).toContain("Rp 25.000");
    expect(text).toContain("Sewa photobooth mulai");
    expect(text).toContain("Rp 1.000.000");
    // The add-on prices must never be mistaken for a package's from-price.
    expect(text).not.toContain("Sewa photobooth mulai Rp 200.000");
  });

  it("labels directory links by action, not by hostname", () => {
    expect(text).toContain("Lihat paket & booking studio");
    expect(text).toContain("Sewa photobooth");
    expect(text).toContain("Lihat Dimsamcong");
    expect(text).not.toContain("Buka studio.bykami.id");
    expect(text).not.toContain("Buka booth.bykami.id");
  });

  it("writes a click-worthy meta description, with a price and a place", () => {
    const desc = html.match(/<meta name="description" content="([^"]*)"/)![1]!;
    expect(desc.length).toBeLessThanOrEqual(155);
    expect(desc).toContain("Rp 45.000");
    expect(desc).toContain("Jajag");
  });

  it("tells search engines the umbrella's children and its telephone", () => {
    const org = jsonLd(html).find((b) => b["@type"] === "Organization")!;
    expect(org["telephone"]).toBe("+62811377710");
    expect(org["subOrganization"]).toEqual([
      { "@type": "Organization", "@id": "https://studio.bykami.id/#organization" },
      { "@type": "Organization", "@id": "https://booth.bykami.id/#organization" },
      { "@type": "Organization", "@id": "https://dimsamcong.bykami.id/#organization" },
    ]);
  });
});

describe("studio", () => {
  const html = read("studio", "index.html");
  const text = textOf(html);

  it("enriches PhotographyBusiness without publishing unverified facts", () => {
    const biz = jsonLd(html).find((b) => b["@type"] === "PhotographyBusiness")!;
    expect(biz["telephone"]).toBe("+62811377710");
    expect(biz["geo"]).toEqual({ "@type": "GeoCoordinates", latitude: -8.4341371, longitude: 114.1783316 });
    const address = biz["address"] as Record<string, string>;
    expect(address["addressRegion"]).toBe("Jawa Timur");
    expect(address["postalCode"]).toBe("68486");
    expect(biz["makesOffer"]).toBeUndefined();
    expect(JSON.stringify(biz)).not.toContain("aggregateRating");
  });

  it("quotes the real Google reviews with rating and count, without review markup", () => {
    expect(text).toContain("4,9");
    expect(text).toContain("dari 212 ulasan di Google");
    for (const q of studioGoogleReviews.quotes) {
      expect(text, q.author).toContain(q.text);
      expect(text).toContain(q.author);
    }
    expect(html).not.toContain("aggregateRating");
    expect(studioGoogleReviews.count).toBe(212);
    expect(studioGoogleReviews.rating).toBe(4.9);
  });

  it("points sub-page canonicals at the trailing-slash URL the build serves", () => {
    expect(read("root", "kartu/index.html")).toContain('rel="canonical" href="https://bykami.id/kartu/"');
    expect(read("studio", "booking/index.html")).toContain(
      'rel="canonical" href="https://studio.bykami.id/booking/"',
    );
  });
});

describe("booth", () => {
  it("keeps unverified areaServed out of structured data", () => {
    const org = jsonLd(read("booth", "index.html")).find((b) => b["@type"] === "Organization")!;
    expect(org["areaServed"]).toBeUndefined();
    expect(org["telephone"]).toBe("+62811377710");
  });
});

describe("images", () => {
  it("serves a WebP source beside every JPEG print and the sources exist", () => {
    const expectations: Record<string, number> = { root: 2, studio: 6, booth: 4, dimsamcong: 0 };
    for (const v of verticals) {
      const html = read(v.id, "index.html");
      const sources = [...html.matchAll(/<source type="image\/webp" srcset="([^"]+)"/g)];
      expect(sources.length, v.id).toBe(expectations[v.id]);
      for (const [, srcset] of sources) {
        for (const entry of srcset!.split(",")) {
          const url = entry.trim().split(" ")[0]!;
          expect(existsSync(join(distOf(v.id), url)), `${v.id}: ${url}`).toBe(true);
        }
      }
      // the JPEG fallback stays in the markup for browsers without WebP
      if (expectations[v.id]! > 0) expect(html).toContain('type="image/webp"');
    }
  });
});
