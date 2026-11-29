import { useState } from "react";

import type { ScreenProps } from "../App";
import { rupiah } from "../api";
import { INSTALMENTS, planSchedule } from "../plan";

/*
 * Pay in four, or pay once.
 *
 * Afterpay is a payment plan, not a payment method: the booth still takes the
 * money, only later and in pieces. So this screen is a *choice* about the shape
 * of the payment, and it comes before the QR — a customer who has already
 * scanned is not going to read a schedule.
 *
 * The layout is bento. The two choices are the two top cells, equal in weight,
 * because a screen where one option is a card and the other is a line of grey
 * text is not a choice, it is a recommendation with an escape hatch. The
 * schedule spans the full width underneath and appears with the plan it
 * describes; the reassurance cell answers the one question a customer asks at
 * arm's length on a booth panel — what happens if the card is declined.
 */

type PlanProps = ScreenProps & {
  /** What the customer chose; null until they choose. */
  plan: "full" | "installments" | null;
  onChoose: (plan: "full" | "installments") => void;
};

export function Plan({ state, setStep, onChoose }: PlanProps) {
  // Defaults to the plan: someone who has walked up to a "pay in four" screen
  // and pressed the button expects the four, and paying once is one tap away.
  const [choice, setChoice] = useState<"full" | "installments">("installments");

  const total = state.payment?.amount_idr ?? 0;
  const due = planSchedule(total);
  const per = due[1]?.amount ?? Math.round(total / INSTALMENTS);

  const confirm = () => {
    onChoose(choice);
    setStep("pay");
  };

  return (
    <div className="grow plan-screen">
      <div className="page-head">
        <h1>Bayar bagaimana?</h1>
        <p className="muted">
          {state.session?.package_name} · {rupiah(total)}
        </p>
      </div>

      <div className="bento">
        {/* Two choices, equal weight. The selected one takes the accent fill and
            the thicker outline — the same idiom the cut cards use, and the
            reason both are cards rather than a card and a link. */}
        <button
          type="button"
          className="card plan-choice"
          aria-pressed={choice === "installments"}
          onClick={() => setChoice("installments")}
        >
          <span className="plan-choice-head">
            <span className="plan-choice-title">Bayar 4 kali</span>
            {choice === "installments" ? (
              <span className="plan-choice-mark" aria-hidden="true">
                ✓
              </span>
            ) : (
              <span className="afterpay-chip">Afterpay</span>
            )}
          </span>
          <span className="big-number">{rupiah(per)}</span>
          <span className="muted plan-note">
            4 × {rupiah(per)} · tanpa bunga
          </span>
        </button>

        <button
          type="button"
          className="card plan-choice"
          aria-pressed={choice === "full"}
          onClick={() => setChoice("full")}
        >
          <span className="plan-choice-head">
            <span className="plan-choice-title">Bayar penuh</span>
            <span
              className={
                choice === "full"
                  ? "plan-choice-mark"
                  : "plan-choice-mark plan-choice-mark-empty"
              }
              aria-hidden="true"
            >
              {choice === "full" ? "✓" : ""}
            </span>
          </span>
          <span className="big-number">{rupiah(total)}</span>
          <span className="muted plan-note">sekali bayar, selesai</span>
        </button>

        {/* The schedule belongs to the plan, so it appears with it. */}
        {choice === "installments" && (
          <section
            className="card bento-wide"
            aria-labelledby="plan-schedule-title"
          >
            <h2 id="plan-schedule-title">Jadwal pembayaran</h2>
            <ol className="plan-schedule">
              {due.map((step) => (
                <li key={step.index} className="plan-step">
                  <span className="plan-step-when">{step.label}</span>
                  <span className="plan-step-amount">{rupiah(step.amount)}</span>
                </li>
              ))}
            </ol>
            <p className="muted plan-note">
              Tiga pembayaran berikutnya otomatis dari kartu yang sama. Bisa
              dipercepat kapan saja lewat tautan di email.
            </p>
          </section>
        )}

        {choice === "installments" && (
          <section
            className="card bento-wide"
            aria-labelledby="plan-safe-title"
          >
            <h2 id="plan-safe-title">Kalau kartu gagal</h2>
            <p className="muted plan-note">
              Kami kirim pengingat dan coba lagi besok. Sesi foto tetap jalan —
              tidak ada yang dibatalkan di depan mesin.
            </p>
          </section>
        )}
      </div>

      <div className="plan-actions">
        <button className="btn" onClick={confirm}>
          Lanjutkan ·{" "}
          {choice === "installments" ? rupiah(per) : rupiah(total)} sekarang
        </button>
        <p className="muted plan-terms">
          {choice === "installments"
            ? "Dengan melanjutkan kamu setuju pada syarat Afterpay. Perlu kartu debit atau kredit atas namamu."
            : "Bayar sekali di mesin ini. Tidak perlu akun atau kartu tersimpan."}
        </p>
      </div>
    </div>
  );
}
