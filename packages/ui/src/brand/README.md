# The brand assets

Two things live here, and they are not the same artwork:

- `logo.png` — the full "studio by KAMI" lockup, used where there is room to
  read a wordmark. Trimmed to its own ink and resized from the 4884px master;
  stored as greyscale-plus-alpha rather than RGBA, because the ink is one flat
  black and only the coverage varies, which is a third off the file for a
  worst-case channel error of 4/255.
- `icon.svg` — the camera mark from that lockup, alone, on a dark tile. The app
  icon. The file's own comment says why it is measured rectangles rather than a
  trace, and which of its oddities are in the master artwork.
- `favicon.ico` — the same mark at 16/32/48 px for the root `/favicon.ico`
  request (legacy browsers and Safari fallback). Generated from `icon-512.png`
  with Pillow so the pixels match the PNGs, never a second drawing:

  ```bash
  python3 - <<'PY'
  from PIL import Image
  img = Image.open("icon-512.png").convert("RGBA")
  img.save("favicon.ico", format="ICO", sizes=[(16, 16), (32, 32), (48, 48)])
  PY
  ```

`icon.svg` is the source for the two PNGs beside it, and `favicon.ico` is
derived from those PNGs. They are committed because the surfaces that need them
cannot rasterise anything: iOS ignores SVG for `apple-touch-icon`, a web app
manifest wants a raster icon for the Android home screen, and a browser asking
for `/favicon.ico` cannot use an SVG.

Regenerating them needs a rasteriser, which is deliberately not a dependency of
this workspace — it would be a native build on every `pnpm install` for two
files that change when the logo does, which is roughly never:

```bash
brew install librsvg
cd packages/ui/src/brand
rsvg-convert -w 180 -h 180 icon.svg -o apple-touch-icon.png
rsvg-convert -w 512 -h 512 icon.svg -o icon-512.png
```

`brand.mjs` copies the favicon, icon and the two PNGs into each site's `dist/`
at build time, so the four Astro sites hold no copy of their own. It does not
copy `logo.png`: no site asks for the lockup yet, and an asset shipped to four
`dist/` directories that nothing references is four downloads nobody wanted.

Four surfaces do hold copies, and all four are deliberate:

- `apps/kiosk/public/` — `favicon.ico`, `icon.svg`, `apple-touch-icon.png` and
  `logo.png`. The kiosk bundle is embedded in the Go agent and must build
  without the Astro workspace, which is the same reason it restates the design
  tokens instead of importing `tokens.css`.
- `apps/attendance/public/` — the PWA's own copies (`favicon.ico`, `icon.svg`,
  raster PWA icons); it has no Astro/brand pipeline and is embedded in the Go
  API binary.
- `agent/internal/httpd` serves the customer's download page and takes no copy:
  it reads `dist/logo.png` out of the kiosk bundle it already embeds, at
  `/brand/logo.png`. That path is exempt from the booth's access token — see
  the guard in `httpd.go` — because the person loading it is a customer holding
  only a gallery link.
- `api/internal/admin/` — `logo.png`, `icon.svg`, `favicon.ico` and
  `apple-touch-icon.png`, embedded and served as routes. The console is Go with
  no static asset pipeline, and its CSP names `img-src 'self'` with no `data:`,
  so an inlined URI would be refused.

Change the mark and those copies have to follow. `logo.png`, `favicon.ico` and
`apple-touch-icon.png` are byte-identical across the copies; `shasum` across
them is the check.
