import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { App, type ScreenProps } from "./App";
import { Plan } from "./screens/Plan";
import "./styles.css";

const root = document.getElementById("root");
if (!root) throw new Error("kiosk: #root is missing from index.html");

/*
 * Preview harness for reviewing a screen with no booth and no API.
 *
 * `?preview=plan` renders the plan screen against a fixed session, which is how
 * a payment screen gets reviewed at a real portrait size before a provider
 * account exists. Development only: a production bundle is built without it.
 */
const preview = new URLSearchParams(window.location.search).get("preview");

if (import.meta.env.DEV && preview === "plan") {
  const state = {
    session: {
      package_name: "Strip 2×6 · Classic",
      takes: 3,
      state: "awaiting_payment",
    },
    payment: { amount_idr: 50000, expires_in: 300, qr_payload: "" },
    flags: { payments_simulated: false },
  } as unknown as ScreenProps["state"];

  createRoot(root).render(
    <StrictMode>
      <main className="shell">
        <Plan
          state={state}
          plan={null}
          onChoose={() => undefined}
          refresh={async () => null}
          setStep={() => undefined}
          setError={() => undefined}
          onTimings={() => undefined}
        />
      </main>
    </StrictMode>,
  );
} else {
  createRoot(root).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}
