/*
 * The instalment schedule, without React.
 *
 * Split out of the screen so the arithmetic can be tested on its own: a plan
 * that does not add up to the price is the one bug a customer notices at the
 * machine, and it is the one a screenshot cannot prove.
 */

/** The plan shape Afterpay uses: four payments, the first one today. */
export const INSTALMENTS = 4;

export type Instalment = {
  /** 0-based position in the plan. */
  index: number;
  /** Booth copy: "Hari ini" for the first, a day and month for the rest. */
  label: string;
  /** Whole rupiah. */
  amount: number;
  /** The date the charge lands. */
  date: Date;
};

function label(date: Date, index: number): string {
  if (index === 0) return "Hari ini";
  return date.toLocaleDateString("id-ID", { day: "numeric", month: "short" });
}

/**
 * Four payments, every two weeks from today.
 *
 * The last instalment absorbs the rounding remainder, so the four amounts always
 * sum to the price: Rp 50.000 divides evenly, but Rp 50.001 does not, and a plan
 * that charges a rupiah too many is worse than one that charges the remainder at
 * the end.
 */
export function planSchedule(total: number, start = new Date()): Instalment[] {
  const per = Math.round(total / INSTALMENTS);
  const last = total - per * (INSTALMENTS - 1);

  return Array.from({ length: INSTALMENTS }, (_, index) => {
    const date = new Date(start);
    date.setDate(date.getDate() + index * 14);
    return {
      index,
      label: label(date, index),
      amount: index === INSTALMENTS - 1 ? last : per,
      date,
    };
  });
}
