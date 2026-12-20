(function () {
  "use strict";
  var offer = document.querySelector("[data-install-offer]"), install = document.querySelector("[data-install-button]"), promptEvent;
  window.addEventListener("beforeinstallprompt", function (event) { event.preventDefault(); promptEvent = event; if (offer) offer.hidden = false; });
  if (install) install.addEventListener("click", async function () {
    if (!promptEvent) return;
    await promptEvent.prompt(); promptEvent = null; offer.hidden = true;
  });
  window.addEventListener("appinstalled", function () { if (offer) offer.hidden = true; promptEvent = null; });

  if ("serviceWorker" in navigator && window.isSecureContext) {
    navigator.serviceWorker.register("/sw.js", {scope:"/"}).catch(function () { /* app stays usable without offline support */ });
  }
  var panel = document.querySelector("[data-push-panel]");
  if (panel) {
    var status = panel.querySelector("[data-push-status]"), enable = panel.querySelector("[data-push-enable]");
    var disable = panel.querySelector("[data-push-disable]"), list = panel.querySelector("[data-push-devices]");
    var csrf = panel.querySelector("[data-push-csrf]").value, key = "", base = panel.dataset.pushUrl;
    panel.hidden = false; enable.disabled = true; disable.disabled = true;
    function message(text) { status.textContent = text; }
    function post(path, values) {
      values._csrf = csrf;
      return fetch(path, {method:"POST", credentials:"same-origin", body:new URLSearchParams(values)}).then(function (response) {
        if (response.redirected) throw new Error("Dostęp wygasł. Zaloguj się ponownie.");
        return response.json().catch(function () { return {}; }).then(function (data) { if (!response.ok) throw new Error(data.error || "Nie udało się wykonać operacji."); return data; });
      });
    }
    function decode(text) { var raw = atob((text + "=".repeat((4 - text.length % 4) % 4)).replace(/-/g, "+").replace(/_/g, "/")); return Uint8Array.from(raw, function (c) { return c.charCodeAt(0); }); }
    async function currentSubscription() { var registration = await navigator.serviceWorker.getRegistration("/"); return registration ? registration.pushManager.getSubscription() : null; }
    async function refresh() {
      var response = await fetch(base, {credentials:"same-origin"});
      if (!response.ok || response.redirected) throw new Error("Nie udało się pobrać urządzeń.");
      var data = await response.json(), current = await currentSubscription();
      list.replaceChildren();
      (data.devices || []).forEach(function (device) {
        var row = document.createElement("div"), text = document.createElement("span"), remove = document.createElement("button");
        row.className = "row"; text.textContent = device.label + (device.active ? " · aktywne" : " · nieaktywne") + (current && current.endpoint === device.endpoint ? " · to urządzenie" : "");
        remove.type = "button"; remove.className = "btn"; remove.textContent = "Usuń"; remove.setAttribute("aria-label", "Usuń urządzenie " + device.label);
        remove.addEventListener("click", async function () {
          remove.disabled = true;
          try { await post(base + "/usun", {id:String(device.id)}); if (current && current.endpoint === device.endpoint) await current.unsubscribe(); message("Urządzenie usunięte."); await refresh(); }
          catch (err) { message(err.message); remove.disabled = false; }
        });
        row.append(text, remove); list.append(row);
      });
      enable.disabled = false; disable.disabled = !current;
    }
    enable.addEventListener("click", async function () {
      if (!key) return;
      enable.disabled = true;
      try {
        var permission = await Notification.requestPermission();
        if (permission !== "granted") { message("Nie udzielono zgody na powiadomienia. Aplikacja działa nadal."); enable.disabled = false; return; }
        var reg = await navigator.serviceWorker.register("/sw.js", {scope:"/"});
        var sub = await reg.pushManager.getSubscription(), created = false;
        if (!sub) { sub = await reg.pushManager.subscribe({userVisibleOnly:true, applicationServerKey:decode(key)}); created = true; }
        var json = sub.toJSON();
        try { await post(base, {endpoint:json.endpoint, p256dh:json.keys.p256dh, auth:json.keys.auth}); }
        catch (err) { if (created) await sub.unsubscribe(); throw err; }
        message("Powiadomienia na tym urządzeniu są włączone."); await refresh();
      } catch (err) { message(err.message || "Nie udało się włączyć powiadomień."); enable.disabled = false; }
    });
    disable.addEventListener("click", async function () {
      disable.disabled = true;
      try { var sub = await currentSubscription(); if (sub) { await post(base + "/usun", {endpoint:sub.endpoint}); await sub.unsubscribe(); } message("Powiadomienia na tym urządzeniu wyłączono."); await refresh(); }
      catch (err) { message(err.message || "Nie udało się wyłączyć powiadomień."); disable.disabled = false; }
    });
    if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window) || !window.isSecureContext) {
      message("Ta przeglądarka nie obsługuje powiadomień na urządzeniu.");
    } else {
      fetch("/push/klucz", {credentials:"same-origin"}).then(function (response) { if (!response.ok) throw new Error(); return response.json(); })
        .then(function (data) { if (!data.enabled || !data.key) { message("Powiadomienia na urządzeniu nie są skonfigurowane."); return; } key = data.key; message("Możesz włączyć powiadomienia na tym urządzeniu."); return refresh(); })
        .catch(function () { message("Nie udało się sprawdzić dostępności powiadomień."); });
    }
  }
  document.querySelectorAll("form[data-logout]").forEach(function (form) {
    var started = false;
    form.addEventListener("submit", async function (event) {
      if (started || !("serviceWorker" in navigator)) return;
      event.preventDefault(); started = true;
      try {
        var reg = await navigator.serviceWorker.getRegistration("/");
        var sub = reg && await reg.pushManager.getSubscription();
        if (sub) { var field = document.createElement("input"); field.type="hidden"; field.name="push_endpoint"; field.value=sub.endpoint; form.append(field); await sub.unsubscribe(); }
      } catch (_) { /* signing out remains possible if the browser cannot inspect push */ }
      form.submit();
    });
  });
})();
