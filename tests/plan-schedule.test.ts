import { describe, expect, it } from "vitest";

import { INSTALMENTS, planSchedule } from "../apps/kiosk/src/plan";

/*
 * The plan has to add up. A booth customer sees the total once, in the header,
 * and the four amounts once, in the strip — if those disagree the screen is
 * charging a price nobody agreed to.
 */
describe("planSchedule", () => {
  it("returns four instalments", () => {
    expect(planSchedule(50_000)).toHaveLength(INSTALMENTS);
  });

  it("sums to the price exactly when it divides evenly", () => {
    const plan = planSchedule(50_000);
    expect(plan.map((i) => i.amount)).toEqual([12_500, 12_500, 12_500, 12_500]);
    expect(plan.reduce((sum, i) => sum + i.amount, 0)).toBe(50_000);
  });

  it("puts the rounding remainder on the last instalment, not on the customer", () => {
    const plan = planSchedule(50_001);
    expect(plan[0].amount).toBe(12_500);
    expect(plan[3].amount).toBe(12_501);
    expect(plan.reduce((sum, i) => sum + i.amount, 0)).toBe(50_001);
  });

  it("charges the first instalment today and the rest every two weeks", () => {
    const start = new Date("2026-03-01T09:00:00+07:00");
    const plan = planSchedule(50_000, start);
    expect(plan[0].label).toBe("Hari ini");
    expect(plan[0].date.toDateString()).toBe(start.toDateString());
    expect(plan[1].date.getDate()).toBe(15);
    expect(plan[2].date.getDate()).toBe(29);
    expect(plan[3].date.getDate()).toBe(12);
  });
});
