// Drafts stay on the signed-in account; no message text is stored in browser storage.
(function () {
  "use strict";
  var form = document.querySelector("form[data-draft-url]");
  if (!form || !window.fetch) return;
  var panel = form.querySelector("[data-draft-panel]"), status = form.querySelector("[data-draft-status]");
  var conflict = form.querySelector("[data-draft-conflict]"), other = form.querySelector("[data-draft-other]");
  var restore = form.querySelector("[data-draft-restore]"), keep = form.querySelector("[data-draft-keep]");
  var remove = form.querySelector("[data-draft-delete]"), csrf = form.querySelector('input[name="_csrf"]');
  var names = ["title", "category", "visibility", "body", "location", "delay", "kind"];
  var version = 0, remote = null, paused = true, dirty = false, saving = false, submitting = false, restoring = false, loading = true, pendingSubmit = null, timer;
  function show(message) { panel.hidden = false; status.textContent = message; }
  function fields() {
    var result = {}, data = new FormData(form);
    names.forEach(function (name) { var value = data.get(name); if (typeof value === "string") result[name] = value; });
    return result;
  }
  function displayChoice(current, message) {
    remote = current || null; paused = true; conflict.hidden = false;
    restore.hidden = !remote; other.textContent = remote ? Object.values(remote.data || {}).join("\n") : "Szkic został usunięty w innej karcie.";
    show(message);
  }
  function schedule() { clearTimeout(timer); if (!paused && !submitting) timer = setTimeout(save, 900); }
  function save() {
    if (paused || submitting || saving || !dirty) return;
    saving = true; dirty = false; var failed = false; show("Zapisywanie szkicu…");
    var payload = new URLSearchParams({_csrf:csrf.value, version:String(version), data:JSON.stringify(fields())});
    fetch(form.dataset.draftUrl, {method:"POST", credentials:"same-origin", body:payload})
      .then(function (response) { if (response.redirected) throw new Error("access"); return response.json().then(function (data) { return {status:response.status, data:data}; }); })
      .then(function (response) {
        if (response.status === 409) { dirty = true; displayChoice(response.data.current, "Szkic zmienił się w innej karcie. Wybierz, którą wersję zachować."); return; }
        if (response.status !== 200) throw new Error("save");
        version = response.data.version; show("Szkic zapisany na Twoim koncie.");
      }).catch(function () { failed = true; dirty = true; show("Nie udało się zapisać szkicu. Zmiana pola ponowi próbę."); })
      .finally(function () {
        saving = false;
        if (pendingSubmit) {
          var submitter = pendingSubmit; pendingSubmit = null;
          if (paused) { show("Najpierw wybierz wersję szkicu przed wysłaniem."); return; }
          clearTimeout(timer); form.requestSubmit(submitter); return;
        }
        if (!failed && dirty && !paused && !submitting) schedule();
      });
  }
  form.addEventListener("input", function (event) { if (!restoring && names.includes(event.target.name)) { dirty = true; show("Niezapisane zmiany szkicu."); schedule(); } });
  form.addEventListener("change", function (event) { if (!restoring && names.includes(event.target.name)) { dirty = true; show("Niezapisane zmiany szkicu."); schedule(); } });
  form.addEventListener("submit", function (event) {
    if (loading || saving) { event.preventDefault(); pendingSubmit = event.submitter; show("Trwa sprawdzanie szkicu, za chwilę wyślemy formularz."); return; }
    if (paused && remote) { event.preventDefault(); show("Najpierw wybierz wersję szkicu przed wysłaniem."); return; }
    submitting = true; clearTimeout(timer);
  });
  restore.addEventListener("click", function () {
    if (!remote) return;
    restoring = true;
    Object.entries(remote.data || {}).forEach(function (pair) {
      if (!names.includes(pair[0])) return;
      var controls = form.querySelectorAll('[name="' + pair[0] + '"]');
      controls.forEach(function (control) {
        if (control.type === "radio") control.checked = control.value === pair[1]; else control.value = pair[1];
        control.dispatchEvent(new Event("change", {bubbles:true}));
      });
    });
    restoring = false; version = remote.version; remote = null; paused = false; dirty = false; conflict.hidden = true;
    show("Przywrócono szkic. Załączniki dodaj ponownie.");
  });
  keep.addEventListener("click", function () {
    version = remote ? remote.version : 0; remote = null; paused = false; dirty = true; conflict.hidden = true; schedule();
  });
  remove.addEventListener("click", function () {
    if (saving || submitting) return;
    clearTimeout(timer); paused = true;
    fetch(form.dataset.draftUrl + "/usun", {method:"POST", credentials:"same-origin", body:new URLSearchParams({_csrf:csrf.value})})
      .then(function (response) { if (!response.ok || response.redirected) throw new Error("delete"); version = 0; remote = null; dirty = false; conflict.hidden = true; paused = false; show("Szkic usunięty ze wszystkich kart. Tekst formularza pozostaje na stronie."); })
      .catch(function () { show("Nie udało się usunąć szkicu. Spróbuj ponownie."); });
  });
  fetch(form.dataset.draftUrl, {credentials:"same-origin"}).then(function (response) {
    if (response.redirected) throw new Error("access");
    if (response.status === 404) return response.json().then(function (data) { if (data.error === "no_draft") return null; throw new Error("access"); });
    if (!response.ok) throw new Error("load");
    return response.json();
  }).then(function (data) {
    if (submitting) return;
    loading = false;
    if (data) { version = data.version; displayChoice(data, "Znaleziono zapisany szkic. Wybierz, czy go przywrócić."); }
    else { paused = false; if (dirty) schedule(); }
    if (pendingSubmit) {
      var submitter = pendingSubmit; pendingSubmit = null;
      if (paused) show("Najpierw wybierz wersję szkicu przed wysłaniem."); else { clearTimeout(timer); form.requestSubmit(submitter); }
    }
  }).catch(function () { loading = false; pendingSubmit = null; show("Nie udało się odczytać szkicu. Tekst pozostaje na stronie."); });
})();
