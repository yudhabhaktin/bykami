/**
 * PWA lifecycle: keep the installed Absensi app on the newest release without
 * asking staff to hard-refresh.
 *
 * The workbox service worker is generated with `skipWaiting` + `clientsClaim`,
 * so a newly installed worker takes over immediately. A controlled page then
 * reloads itself on `controllerchange`. `registration.update()` runs on launch,
 * whenever the installed app returns to the foreground, when connectivity comes
 * back, and hourly while left open — so a release that lands while the app is
 * closed or backgrounded is picked up the next time it is resumed.
 *
 * Reload is deferred while a photo modal or live camera is open or a form
 * control has focus, so an update cannot interrupt a capture or unsaved form.
 * The reload is one normal navigation (same URL), not a hard refresh; on the
 * first-ever install the worker claims the page without reloading.
 */
export function registerAttendanceServiceWorker(): void {
  if (!import.meta.env.PROD || !("serviceWorker" in navigator)) return;

  let refreshing = false;
  let controlled = Boolean(navigator.serviceWorker.controller);

  const reloadWhenSafe = (): void => {
    if (refreshing) return;
    if (document.visibilityState !== "hidden") {
      const active = document.activeElement;
      const editing =
        active instanceof HTMLElement &&
        (active.matches("input, textarea, select") || active.isContentEditable);
      const blocking = document.querySelector(".modal-backdrop, .camera-video") !== null;
      if (editing || blocking) {
        window.setTimeout(reloadWhenSafe, 1500);
        return;
      }
    }
    refreshing = true;
    window.location.reload();
  };

  navigator.serviceWorker.addEventListener("controllerchange", () => {
    if (!controlled) {
      // First install: the new worker claims this uncontrolled page. No reload.
      controlled = true;
      return;
    }
    reloadWhenSafe();
  });

  // The service worker pings before forcing a navigation on upgrade. Pages
  // running this code acknowledge it and use reloadWhenSafe instead, so a
  // camera capture or focused form is never interrupted; legacy pages that
  // predate this module cannot acknowledge and are navigated by the worker.
  navigator.serviceWorker.addEventListener("message", (event) => {
    const port = event.ports?.[0];
    if (port && (event.data as { type?: string } | null)?.type === "bykami-sw-update-available") {
      port.postMessage({ type: "bykami-sw-update-ack" });
    }
  });

  const register = (): void => {
    navigator.serviceWorker
      .register("/sw.js", { scope: "/", updateViaCache: "none" })
      .then((registration) => {
        const check = (): void => {
          if (document.visibilityState === "hidden") return;
          void registration.update().catch(() => {});
        };
        window.setTimeout(check, 1000);
        document.addEventListener("visibilitychange", () => {
          if (document.visibilityState === "visible") check();
        });
        window.addEventListener("online", check);
        window.setInterval(check, 60 * 60 * 1000);
      })
      .catch(() => {
        // The app still works online without a service worker.
      });
  };

  if (document.readyState === "complete") register();
  else window.addEventListener("load", register, { once: true });
}
