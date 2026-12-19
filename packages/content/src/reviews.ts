/**
 * Owner-authorised customer reviews, quoted verbatim.
 *
 * Google's own reviews must NOT be marked up as `aggregateRating` on this site —
 * self-serving review markup is against Google's structured-data policy. They
 * are content: the rating, the count, the quotes, linking back to the listing
 * they were read from. That is also the form AI answers and humans both read.
 *
 * The numbers and quotes below were read off the Google Maps place page for
 * "studio by KAMI and self photobooth Banyuwangi" on 2026-12-19 (owner-run
 * listing). Do not edit a quote: a trimmed or corrected review is a review
 * nobody wrote. Changing the rating or count is fine when the listing moves.
 */
export interface GoogleReviewQuote {
  author: string;
  /**
   * The month the review was posted, resolved from the relative label the
   * listing showed when read on 2026-12-19 ("2 bulan lalu" → Oktober 2026,
   * "seminggu lalu" → Desember 2026). Stored as a month: the relative phrase
   * rendered on the page ("seminggu lalu") would be false within days.
   */
  when: string;
  rating: number;
  text: string;
}

export interface GoogleReviewSummary {
  asOf: string;
  source: string;
  url: string;
  rating: number;
  count: number;
  quotes: GoogleReviewQuote[];
}

export const studioGoogleReviews: GoogleReviewSummary = {
  asOf: "2026-12-19",
  source:
    'Google Maps listing "studio by KAMI and self photobooth Banyuwangi", read 2026-12-19 (place page 0x2dd3ff0050629a07:0x85532d72d514b5fd)',
  url: "https://maps.app.goo.gl/w4JVKKR2VUjhZdBM7?g_st=ic",
  rating: 4.9,
  count: 212,
  quotes: [
    {
      author: "Kikan Oktaviana",
      when: "Oktober 2026",
      rating: 5,
      text: "Pengalaman foto di sini luar biasa! Hasil fotonya jernih, editingnya natural gak berlebihan. Fotografernya sabar dan ngarahin gayanya enak banget jadi gak kaku. Studio nya juga bersih & estetik. Pasti bakal langganan kesini lagi. Sukses terus!",
    },
    {
      author: "Kiya",
      when: "Desember 2026",
      rating: 5,
      text: "Tempatnya cozy, bersih, dan stafnya ramah banget. Hasil fotonya jernih, estetik, pokoknya worth it dan gak nyesel kesini",
    },
    {
      author: "AMIRUZIDAN",
      when: "Desember 2026",
      rating: 5,
      text: "tempat foto yang bagus, nyaman, propertinya lengkap, pilihannya lucu lucuu, dan hasil editannya josjis",
    },
  ],
};
