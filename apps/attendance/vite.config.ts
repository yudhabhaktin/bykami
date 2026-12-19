import { writeFileSync } from "node:fs";
import { resolve } from "node:path";

import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";

const OUT_DIR = "../../api/internal/attendance/dist";

/*
 * The output directory is embedded by the API binary (go:embed all:dist), so it
 * must exist on a clean checkout or `go build` fails on a missing embed
 * pattern. Built assets are gitignored; a committed .gitkeep keeps the folder.
 * emptyOutDir deletes it on every build, so it is put back afterwards.
 */
function keepEmbedMarker(): Plugin {
  return {
    name: "bykami-attendance-keep-embed-marker",
    closeBundle() {
      writeFileSync(resolve(__dirname, OUT_DIR, ".gitkeep"), "");
    },
  };
}

/*
 * Builds straight into the Go API binary, the same pattern as apps/kiosk.
 * `go build` must run after this (CI enforces the order).
 *
 * The service worker precaches the static bundle only. Every /api/v1/* request
 * is NetworkOnly: auth state, attendance rows, photos and check-in POSTs must
 * never be served from cache.
 */
export default defineConfig({
  plugins: [
    react(),
    keepEmbedMarker(),
    VitePWA({
      registerType: "autoUpdate",
      // Registration + update/reload handling lives in src/pwa.ts so a new
      // release is picked up on launch/resume without a hard refresh.
      injectRegister: false,
      includeAssets: ["icon.svg"],
      manifest: {
        name: "Absensi Photobox byKAMI",
        short_name: "Absensi",
        description: "Absensi outlet photobox: GPS + foto langsung (PAP)",
        lang: "id",
        theme_color: "#FFFFFF",
        background_color: "#FAF8F4",
        display: "standalone",
        orientation: "portrait",
        start_url: "/",
        scope: "/",
        icons: [
          { src: "/pwa-192.png", sizes: "192x192", type: "image/png" },
          { src: "/pwa-512.png", sizes: "512x512", type: "image/png" },
          { src: "/maskable-512.png", sizes: "512x512", type: "image/png", purpose: "maskable" },
        ],
      },
      workbox: {
        skipWaiting: true,
        clientsClaim: true,
        cleanupOutdatedCaches: true,
        // Bump ?v= when sw-force-reload.js changes so /sw.js bytes change too
        // (the imported script alone is not part of the generated worker).
        importScripts: ["/sw-force-reload.js?v=1"],
        globPatterns: ["**/*.{js,css,html,svg,png,ico,woff2}"],
        // MapLibre (~1.6 MB with its worker) is only fetched on the admin
        // Outlet page and its tiles need network anyway; keep it out of the
        // install-time precache so staff phones don't download it up front.
        // sw-force-reload.js is imported by the worker itself, not precached.
        globIgnores: ["assets/LocationMap-*", "assets/maplibre-gl-worker-*", "sw-force-reload.js"],
        navigateFallback: "/index.html",
        navigateFallbackDenylist: [/^\/api\//, /^\/healthz/],
        runtimeCaching: [
          {
            urlPattern: ({ url }) => url.pathname.startsWith("/api/v1/"),
            handler: "NetworkOnly",
          },
        ],
      },
    }),
  ],
  build: {
    outDir: OUT_DIR,
    emptyOutDir: true,
    assetsInlineLimit: 0,
  },
  // This app owns the whole hostname (absensi.bykami.id), so assets are
  // root-absolute. A relative base breaks deep links like /admin/attendance:
  // the browser would resolve ./assets/... under /admin/ and get index.html.
  base: "/",
  server: {
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8080",
        headers: { Host: "absensi.bykami.id" },
      },
    },
  },
});
