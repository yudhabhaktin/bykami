import { blocked, unverified, verified } from "../sourced.ts";
import { houseWhatsapp } from "./contact.ts";
import { offering, type Offering, type Vertical } from "../schema.ts";
import { catalog } from "../catalog/schema.ts";
import data from "../catalog/studio.json" with { type: "json" };

const PDF = "refs/Price LIst Studio Indoor.pdf (owner PDF, not owner-confirmed)";
const BOOKING = "studiobykami-{self,photobox}.youcanbook.me, read 2026-08-10";

const QUOTED_PER_JOB = "Withheld on purpose — quoted per job via WhatsApp.";
export const studioCatalog = catalog.parse(data);

export function studioOffering(s: (typeof studioCatalog.services)[number], orderIndex: number): Offering {
  const source = "Katalog studio";
  return offering.parse({
    id: s.package_id,
    groupId: s.group_id,
    pricePerPerson: s.price_per_person,
    serviceLine: s.service_line,
    name: s.name,
    description: s.description,
    orderIndex,
    priceIDR: s.price_status === "quote" ? blocked(QUOTED_PER_JOB)
      : s.price_status === "verified" ? verified(s.price_idr, "admin, dikonfirmasi")
      : unverified(s.price_idr, "seed PDF/YouCanBook.me, belum dikonfirmasi"),
    durationMinutes: unverified(s.duration_minutes, source),
    headcount: unverified({ min: s.headcount_min, max: s.headcount_max }, source),
    ...(s.prints_included === null ? {} : { printsIncluded: unverified(s.prints_included, source) }),
  });
}

export const studio: Vertical = {
  id: "studio",
  displayName: "studio by KAMI",
  shortName: "studio",
  hostname: "studio.bykami.id",
  tagline: "Self photo studio di Banyuwangi",
  description:
    "Self photo studio, photobox, dan pas foto di Jajag, Banyuwangi. Sewa studio dengan lighting siap pakai, potret sendiri tanpa fotografer, hasil langsung cetak.",
  schemaType: "PhotographyBusiness",
  indexable: true,

  nap: {
    legalName: "studio by KAMI",
    displayName: "studio by KAMI",
    // The first owner-confirmed fact in the catalogue, and the one that opens
    // the LocalBusiness block.
    //
    // Two sources disagreed on the village: the price list says Jajag, and the
    // studio's own TikTok captions say Wringinagung. Both are in Gambiran
    // district, so neither is obviously a typo for the other and picking by
    // recency would have picked the wrong one — the captions are newer and they
    // are the ones that are wrong. The owner settled it: Jajag.
    //
    // The 68486 postcode was added 2026-12-19 from the owner-run Google Maps
    // listing, whose address prints "Sumberjaya, Wringin Agung, Kec. Gambiran,
    // … 68486" — the village spelling the owner rejected in favour of Jajag.
    // 68486 covers the Gambiran area so the number stands, but the listing's
    // street line still disagrees with this address and belongs corrected on
    // Google's side, not copied here.
    address: verified(
      {
        streetAddress: "Jalan Yos Sudarso, Jajag Barat (Hotel Surya)",
        addressLocality: "Jajag, Gambiran, Banyuwangi",
        addressRegion: "Jawa Timur",
        postalCode: "68486",
        addressCountry: "ID" as const,
      },
      "owner, 2026-08-09 — confirmed Jajag against the Wringinagung in the TikTok captions; 2026-12-19 — `addressRegion` corrected to the province and the 68486 postcode added from the owner-run Google Maps listing",
    ),
    // Resolved from the share link the owner supplied (2026-12-19): the pin is
    // the studio door, -8.4341371 114.1783316. Read off the resolved URL, not
    // typed from a map glance — the same coordinates the link redirect lands on.
    geo: verified(
      { latitude: -8.4341371, longitude: 114.1783316 },
      "resolved from the owner-supplied Google Maps link, 2026-12-19",
    ),
    // The pin the studio itself sent customers to, off the booking pages'
    // location field. Two pins were configured, one per calendar, and they are
    // different places: this is the self-photo one. The photobox pin is
    // maps.app.goo.gl/Wvj9tN5ymvmdt9mj8, which is worth knowing because two pins
    // is the strongest evidence in any source that the two are separate rooms.
    //
    // A shortlink, which is not ideal — it resolves through Google and cannot be
    // read to check the coordinates. It is what the studio published, so it is
    // what a customer following directions actually used.
    mapsUrl: verified("https://maps.app.goo.gl/w4JVKKR2VUjhZdBM7?g_st=ic", "owner, 2026-12-19 — supplied the current Google Maps share link"),
    // Every day, 09.00–21.00. The studio's own TikTok captions say so and the
    // owner confirmed it — which is the order that mattered, because those same
    // captions were the source that got the village wrong. A source being right
    // about one fact and wrong about another is the ordinary case, not a
    // surprise, and it is why confirmation is per-fact rather than per-source.
    //
    // No holiday or Lebaran variation recorded. "Mo-Su" claims there is none, so
    // if the studio closes for Idulfitri this is the line that will be wrong.
    openingHours: verified(
      ["Mo-Su 09:00-21:00"],
      "owner, 2026-08-09 — confirming the hours in the TikTok captions; no holiday variation given",
    ),
    // Shared with the other three properties — see verticals/contact.ts. This is
    // where the number came from, so the shared constant carries this PDF as its
    // source.
    whatsapp: houseWhatsapp,
    // The strongest source any fact here has: the page is built in this
    // repository and deployed by its own CI, so this is read off the thing
    // itself rather than off a document about it.
    //
    // It replaces the two YouCanBook.me calendars, whose URLs were never
    // recorded and which are the reason this was blocked. Those presented six
    // choices over one shared availability pool; this one knows the studio runs
    // photobox and self-photo in parallel.
    bookingUrl: verified(
      "/booking",
      "sites/studio/src/pages/booking.astro — in-house booking, live since 2026-08-10",
    ),
  },

  social: {
    instagram: verified(
      "studiobykami",
      "owner, 2026-08-08 — https://www.instagram.com/studiobykami/",
    ),
    tiktok: verified(
      "studiobykami",
      "owner, 2026-08-08 — https://www.tiktok.com/@studiobykami/video/7660164668975107346",
    ),
    /*
     * Three, chosen by the owner, down from twelve. Each embed is an iframe and
     * a script, so twelve of them was the heaviest thing on the page by a wide
     * margin, spent on content that is not indexable as this page's own. Three
     * is what the TikTok section carries and it is enough to show the account is
     * active, which is the whole job.
     *
     * These have captions where the twelve did not, and the difference is that
     * these have been looked at. Instagram serves the signup wall to a logged-out
     * browser, but `/embed/captioned/` is public — it renders the post and its
     * caption, which is how each of these was read and how each was checked to
     * be portrait and to be this account's.
     *
     * Trimmed to the sentence a human wrote, the same rule the videos below
     * follow: the hashtag block, the booking links and the repeated address are
     * noise in a fallback line. The first post's caption also sells a
     * differently-named studio at this address — an older post, before the
     * rename — and the trim drops that too rather than putting another brand's
     * name on this page.
     */
    posts: verified(
      [
        {
          kind: "p",
          shortcode: "C_ZhSLqSUXx",
          caption: "Pengen pas foto tapi juga bisa sambil seru-seruan di self photo studio?",
        },
        {
          kind: "p",
          shortcode: "DCOuh9ZSz_Y",
          caption: "Abadikan moment bersama keluarga tercinta di studio by KAMI.",
        },
        {
          kind: "p",
          shortcode: "DJB9l4DPRN0",
          caption:
            "Kebahagiaan adalah momen spesial yang akan selalu berkesan di hati, diabadikan melalui foto bersama studio by KAMI.",
        },
      ],
      "owner, 2026-08-09 — permalinks supplied directly; each rendered via /embed/captioned/ and its caption read back",
    ),
    /*
     * Captions here are real, unlike the Instagram set above, and the difference
     * is worth naming: TikTok publishes an unauthenticated oembed endpoint, so
     * each video's own caption could be read back from tiktok.com rather than
     * guessed. Trimmed to the sentence a human wrote — the hashtag block and the
     * repeated address are noise in a fallback line.
     */
    videos: verified(
      [
        {
          id: "7539932808274382087",
          caption:
            "Terimakasih atas partisipasi Kamu yang sangat luar biasa. Kami tunggu kehadiran Kamu di lain waktu.",
        },
        { id: "7535857483055729928", caption: "Booking ur photo session now" },
        { id: "7535315445877001480", caption: "Booking ur photo session now" },
      ],
      "owner, 2026-08-08 — video URLs supplied directly; captions read from tiktok.com/oembed",
    ),
  },

  brand: {
    logoSvg: blocked("Original vector never supplied. See design/assets-needed.md."),
    accentColor: blocked("Derived from the logo vector, which is blocked."),
  },

  offerings: studioCatalog.services.map(studioOffering),
  backdrops: [],

  promos: [
    {
      id: "bogo",
      headline: "Buy 1 Get 1",
      mechanic: blocked(
        "Seen in Instagram captions (design/direction.md). Terms, eligible packages, and end date all unknown.",
      ),
    },
  ],

  faqs: [
    {
      id: "apa-itu-self-photo",
      question: "Apa itu self photo studio?",
      topic: "session",
      answer: unverified(
        "Kamu sewa ruang studio yang sudah tertata lighting-nya, lalu memotret sendiri pakai remote shutter. Tidak ada fotografer di dalam ruangan, jadi kamu bebas bergaya sesuai waktu yang kamu pesan.",
        "Format description in design/direction.md",
      ),
    },
    {
      id: "paket-mana",
      question: "Paket mana yang cocok untuk rombongan saya?",
      topic: "capacity",
      answer: blocked(
        "Depends on the unresolved capacity conflict — the PDF and the booking calendar disagree on headcount per package.",
      ),
    },
    {
      id: "dapat-file",
      question: "Apakah saya dapat file digitalnya?",
      topic: "results",
      answer: unverified(
        "Paket self photo tertulis “all file” dengan syarat dan ketentuan. Detail ketentuannya belum kami konfirmasi.",
        `${PDF} — "All file t&c", terms never spelled out`,
      ),
    },
    {
      id: "kapan-file-dikirim",
      question: "Berapa lama file saya dikirim?",
      topic: "results",
      answer: blocked("Delivery window is unknown. Owner must confirm."),
    },
    {
      id: "harus-booking",
      question: "Harus booking dulu atau bisa langsung datang?",
      topic: "booking",
      // Deliberately still blocked. The booking calendar accepts a slot half an
      // hour out, which says how late you may book — and nothing about whether
      // somebody who walks in without booking is served. Answering the second
      // from the first would be a guess printed as a fact.
      answer: blocked(
        "Walk-in policy still unknown. The booking calendar's 30-minute minimum notice says how late a slot can be taken, not whether an unbooked visitor is turned away.",
      ),
    },
    {
      id: "cara-booking",
      question: "Bagaimana cara booking?",
      topic: "booking",
      answer: unverified(
        "Pilih paket dan jam yang tersedia di halaman booking, isi nama dan nomor WhatsApp, lalu jadwalmu langsung terkonfirmasi. Bisa juga chat admin lewat WhatsApp.",
        `${BOOKING} — the form asks for Nama, No WhatsApp, Alamat Email and Jumlah Orang`,
      ),
    },
    {
      id: "bayar-dp",
      question: "Apakah harus bayar DP?",
      topic: "booking",
      answer: unverified(
        "Booking tanpa DP — pembayaran dilakukan di studio.",
        "Tagline BOOKING TANPA DP recorded in design/booking-phase2.md",
      ),
    },
    {
      id: "reschedule",
      question: "Bisa reschedule atau batal?",
      topic: "policy",
      // The one policy the booking form stated outright, and it had to be ticked
      // before a booking went through. Recorded as the studio worded it: the
      // charge covers arriving late as well as cancelling or moving a slot, which
      // is not what most people assume.
      answer: unverified(
        "Bisa, asal lebih dari 6 jam sebelum jadwal. Terlambat, batal, atau reschedule kurang dari 6 jam sebelum jadwal dikenakan denda Rp20.000.",
        `${BOOKING} — "Terlambat, cancel dan reschedule kurang dari H-6 jam dikenakan denda sebesar 20k"`,
      ),
    },
    {
      id: "bawa-properti",
      question: "Boleh bawa properti sendiri?",
      topic: "policy",
      // The booking terms make a customer liable for damaging the studio's own
      // props, which is a different question from whether they may bring theirs.
      answer: blocked(
        "Props policy still unknown. The booking terms cover damage to the studio's property, not whether a customer may bring their own.",
      ),
    },
    {
      id: "bawa-hewan",
      question: "Boleh bawa hewan peliharaan?",
      topic: "policy",
      answer: blocked("Pet policy unknown."),
    },
    {
      id: "ganti-background",
      question: "Bisa ganti background saat sesi berlangsung?",
      topic: "session",
      answer: blocked("Backdrop-switching rules unknown; the backdrop list itself is missing."),
    },
    {
      id: "pas-foto-ukuran",
      question: "Ukuran pas foto bisa custom?",
      topic: "results",
      answer: unverified(
        "Bisa. Cetak 4R dan ukuran bisa disesuaikan.",
        `${PDF} — "1 PRINT 4R (bs custom ukuran)"`,
      ),
    },
    {
      id: "lokasi",
      question: "Di mana lokasi studionya?",
      topic: "location",
      answer: unverified(
        "Jalan Yos Sudarso, Jajag Barat (Hotel Surya), Banyuwangi.",
        `${PDF} — footer line`,
      ),
    },
    {
      id: "jam-buka",
      question: "Jam berapa studio buka?",
      topic: "location",
      answer: blocked("Opening hours unknown."),
    },
    {
      id: "parkir",
      question: "Ada tempat parkir?",
      topic: "location",
      answer: blocked("Parking unknown."),
    },
  ],
};
