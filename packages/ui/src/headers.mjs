import { writeFile } from "node:fs/promises";
import { byId } from "@bykami/content";

/**
 * Emits a Cloudflare Pages `_headers` file at the end of the build.
 *
 * `robots.txt` stops compliant crawlers from *fetching*, but a URL that is
 * linked from anywhere external can still be indexed without ever being
 * fetched. `X-Robots-Tag: noindex` is the signal that actually prevents that,
 * and unlike a meta tag it also covers `llms.txt`, `sitemap-index.xml`, and
 * every other non-HTML response.
 *
 * That matters here specifically: an indexed *.pages.dev copy would compete
 * with bykami.id for the same queries the moment the real domain launches.
 *
 * Indexing stays opt-in and needs both gates open: BYKAMI_INDEXABLE explicitly
 * "true" (this is the real domain, not a preview) and the vertical's own
 * `indexable` flag (this property has content worth indexing).
 *
 * @param {import("@bykami/content").Vertical["id"]} verticalId
 */
export const pagesHeaders = (verticalId) => ({
  name: "bykami:pages-headers",
  hooks: {
    "astro:build:done": async ({ dir, logger }) => {
      const indexable =
        process.env.BYKAMI_INDEXABLE === "true" && byId(verticalId).indexable;

      /*
       * Cache policy. Vite puts every content-hashed asset under `/_astro/` —
       * the font is the one this site ships — so those can be cached for a year
       * and never revalidated. They were arriving with `max-age=14400`, four
       * hours, which sent every repeat visitor back to the origin for a file
       * whose name already changes when its bytes do. Images under `/img/` are
       * not hashed, so they take a month, not immutable.
       *
       * HSTS is the one security header Pages cannot add itself. One year,
       * without includeSubDomains: it binds only the four hostnames serving
       * these `_headers`, not every subdomain on bykami.id (an unlisted
       * subdomain that only spoke HTTP would become unreachable). Preload is a
       * one-way door and not asked for.
       */
      const lines = [
        "/*",
        ...(indexable ? [] : ["  X-Robots-Tag: noindex, nofollow"]),
        "  X-Content-Type-Options: nosniff",
        "  Referrer-Policy: strict-origin-when-cross-origin",
        "  Strict-Transport-Security: max-age=31536000",
        "",
        "/_astro/*",
        "  Cache-Control: public, max-age=31536000, immutable",
        "",
        "/img/*",
        "  Cache-Control: public, max-age=2592000",
        "",
      ];

      await writeFile(new URL("_headers", dir), lines.join("\n"), "utf8");
      logger.info(indexable ? "_headers written (indexable)" : "_headers written (noindex)");
    },
  },
});
