import type { Sourced } from "../sourced.ts";
import { verified } from "../sourced.ts";

/**
 * One WhatsApp line for the by KAMI properties — the root, the studio, and the
 * booth. Dimsamcong is deliberately not on it: it keeps the line its own
 * Instagram bio publishes, which is also the vertical whose brand by KAMI does
 * not own.
 *
 * Held here rather than typed into three vertical files because the sharing is
 * itself the fact the owner settled (2026-08-09): changing the number is one
 * edit, and the three cannot silently drift onto different lines.
 *
 * Promoted to `verified` on 2026-12-19: the owner-run Google Maps listing for
 * the studio prints +62 811-377-710, which is the price list's "0811-3777-10"
 * with the leading 0 folded into +62 — the digits questioned here, read off the
 * listing the owner controls. Publishing this one call puts `telephone` on all
 * three properties at once.
 */
export const houseWhatsapp: Sourced<string> = verified(
  "62811377710",
  'refs/Price LIst Studio Indoor.pdf — printed as "0811-3777-10"; owner, 2026-08-09 — confirmed the root, studio, and booth share this line; the owner-run Google Maps listing "studio by KAMI and self photobooth Banyuwangi" prints +62 811-377-710, read 2026-12-19 — the same digits with the leading 0 folded into +62',
);
