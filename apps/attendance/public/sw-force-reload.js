/*
 * Force-restart tabs / installed-PWA windows when a new release takes over.
 *
 * A web app cannot kill its native iOS/Android process; what it can do is
 * replace the running page. Workbox's clientsClaim makes this worker control
 * the existing windows on activate. Newer pages run src/pwa.ts and answer the
 * "update available" ping so their own safe reload (deferred during a camera
 * capture or focused form) handles the switch. Older pages have no listener:
 * after the ping times out this worker navigates those windows to their current
 * URL, which loads the new build immediately — even for the first release that
 * ships this worker.
 *
 * Only an upgrade navigates: on the very first install registration.active is
 * empty, so a first-time visitor is not reloaded. Navigation is started just
 * after activate settles (not awaited inside event.waitUntil: navigating a
 * client while activate is still pending can stall the page).
 */
(function () {
  var upgrading = false;

  self.addEventListener("install", function () {
    try {
      upgrading = !!(self.registration && self.registration.active);
    } catch (e) {
      upgrading = false;
    }
  });

  function asksToHandleItself(client) {
    return new Promise(function (resolve) {
      var settled = false;
      var channel = new MessageChannel();
      var finish = function (handled) {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        resolve(handled);
      };
      var timer = setTimeout(function () {
        finish(false);
      }, 800);
      channel.port1.onmessage = function (event) {
        if (event.data && event.data.type === "bykami-sw-update-ack") finish(true);
      };
      try {
        client.postMessage({ type: "bykami-sw-update-available" }, [channel.port2]);
      } catch (e) {
        finish(false);
      }
    });
  }

  self.addEventListener("activate", function (event) {
    if (!upgrading) return;
    event.waitUntil(
      (async function () {
        try {
          await self.clients.claim();
        } catch (e) {
          // Continue: navigation below still works for controlled clients.
        }
        var list = [];
        try {
          list = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
        } catch (e) {
          return;
        }
        var legacy = [];
        for (var i = 0; i < list.length; i += 1) {
          var client = list[i];
          if (!client || typeof client.navigate !== "function") continue;
          var aware = await asksToHandleItself(client);
          if (!aware) legacy.push(client);
        }
        if (legacy.length === 0) return;
        // Let the activate event finish before replacing the pages.
        setTimeout(function () {
          legacy.forEach(function (client) {
            try {
              var p = client.navigate(client.url);
              if (p && typeof p.catch === "function") p.catch(function () {});
            } catch (e) {
              // Page already gone; harmless.
            }
          });
        }, 500);
      })(),
    );
  });
})();
