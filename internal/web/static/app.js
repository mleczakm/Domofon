// Domofon: live updates over Server-Sent Events, without any library.
(function () {
  "use strict";
  var root = document.documentElement;
  document.querySelectorAll('[data-ann-link]').forEach(function (link) { link.hidden = false; });
  document.querySelectorAll("details.account-menu").forEach(function (menu) {
    document.addEventListener("keydown", function (e) { if (e.key === "Escape" && menu.open) { menu.open = false; menu.querySelector("summary").focus(); } });
    document.addEventListener("click", function (e) { if (!menu.contains(e.target)) menu.open = false; });
  });
  var kinds = document.querySelectorAll('input[name="kind"][type="radio"]');
  function updateKind() {
    var selected = document.querySelector('input[name="kind"]:checked');
    var delay = document.querySelector("[data-delay]");
    var hint = document.querySelector("[data-kind-hint]");
    var button = document.querySelector("[data-entry-submit]");
    if (!selected || !delay || !hint || !button) return;
    var comment = selected.value === "comment";
    delay.hidden = comment;
    var previewButton = document.querySelector("[data-preview-button]");
    if (previewButton) previewButton.hidden = comment;
    hint.textContent = comment ? "Komentarz widzą osoby mające dostęp do sprawy. Nie jest wysyłany do zarządcy." : "Wiadomość zostanie przygotowana do wysyłki do zarządcy i będzie widoczna osobom mającym dostęp do sprawy.";
    button.textContent = comment ? "Dodaj komentarz" : (delay.querySelector("select").selectedIndex ? "Zaplanuj" : "Wyślij do zarządcy");
  }
  kinds.forEach(function (kind) { kind.addEventListener("change", updateKind); });
  var delaySelect = document.querySelector("[data-delay] select");
  if (delaySelect) delaySelect.addEventListener("change", updateKind);
  updateKind();
  document.querySelectorAll("form[data-preview-url]").forEach(function (form) {
    var button = form.querySelector("[data-preview-button]");
    var result = form.querySelector("[data-preview-result]");
    if (!button || !result) return;
    var sequence = 0;
    function updateAvailability() {
      var selected = form.querySelector('input[name="kind"]:checked');
      button.hidden = !!selected && selected.value === "comment";
    }
    updateAvailability();
    function invalidate() { sequence++; result.hidden = true; updateAvailability(); }
    form.addEventListener("input", invalidate);
    form.addEventListener("change", invalidate);
    button.addEventListener("click", function () {
      var version = ++sequence;
      button.disabled = true;
      result.hidden = false;
      result.textContent = "Ładowanie podglądu…";
      fetch(form.dataset.previewUrl, {method:"POST", body:new FormData(form), credentials:"same-origin", headers:{Accept:"application/json"}})
        .then(function (response) { if (!response.ok || response.redirected) throw new Error("preview"); return response.json(); })
        .then(function (data) {
          if (version !== sequence) return;
          if (!data.ok || !data.preview) {
            var errors = Object.values(data.errors || {});
            result.textContent = errors.length ? errors.join(" ") : "Nie udało się przygotować podglądu. Sprawdź formularz.";
          } else {
            var p = data.preview;
            result.textContent = "Do: " + (p.to || "brak adresu") + "\nOd: " + p.from + "\nTemat: " + p.subject + "\n" + p.scope + "\nTermin: " + p.send_label + (p.recipient_ok ? "" : "\nBrak poprawnego adresu zarządcy — wysyłka się nie powiedzie.") + (p.counts_variable ? "\n" + p.counts_note : "") + "\n\n" + p.body;
          }
          result.focus();
        }).catch(function () { if (version === sequence) { result.textContent = "Nie udało się pobrać podglądu. Sprawdź połączenie i spróbuj ponownie."; result.focus(); } })
        .finally(function () { button.disabled = false; });
    });
  });
  document.querySelectorAll("[data-digest-preview]").forEach(function (details) {
    var output = details.querySelector("[data-digest-output]");
    details.addEventListener("toggle", function () {
      if (!details.open) return;
      output.textContent = "Ładowanie podglądu…";
      fetch(details.dataset.digestPreview, {credentials:"same-origin"}).then(function (response) {
        if (!response.ok || response.redirected) throw new Error("preview"); return response.json();
      }).then(function (data) {
        if (!data.preview) throw new Error("preview");
        output.textContent = (data.sample ? "Przykładowe dane — nie jest to gotowa wiadomość.\n\n" : "") + data.preview.subject + "\n\n" + data.preview.body;
      }).catch(function () { output.textContent = "Nie udało się pobrać podglądu. Spróbuj ponownie."; });
    });
  });
  var similar = document.querySelector("[data-similar-issues]");
  if (similar && window.fetch) {
    var issueForm = similar.closest("form"), title = issueForm.querySelector('[name="title"]');
    var category = issueForm.querySelector('[name="category"]'), locationField = issueForm.querySelector('[name="location"]');
    var timer = 0, requestVersion = 0;
    function findSimilar() {
      var version = ++requestVersion;
      clearTimeout(timer);
      similar.hidden = true;
      if (title.value.trim().length < 4) return;
      timer = setTimeout(function () {
        var query = new URLSearchParams({title:title.value, kategoria:category.value, lokalizacja:locationField.value});
        fetch(similar.dataset.similarUrl + "?" + query, {credentials:"same-origin"})
          .then(function (response) { if (!response.ok || response.redirected) throw new Error("similar"); return response.json(); })
          .then(function (data) {
            if (version !== requestVersion || !Array.isArray(data.suggestions) || !data.suggestions.length) return;
            similar.replaceChildren();
            var heading = document.createElement("strong"); heading.textContent = "Podobne otwarte sprawy"; similar.append(heading);
            var list = document.createElement("ul");
            data.suggestions.forEach(function (item) {
              if (!Number.isSafeInteger(item.number) || item.number < 1 || typeof item.url !== "string") return;
              var target = new URL(item.url, location.origin);
              var prefix = similar.dataset.similarUrl.replace(/sprawy\/podobne$/, "sprawy/");
              if (target.origin !== location.origin || target.pathname !== prefix + item.number) return;
              var li = document.createElement("li"), link = document.createElement("a");
              link.href = target.href; link.target = "_blank"; link.rel = "noopener";
              link.textContent = "#" + item.number + " " + item.title + (item.can_join ? " — otwórz i dołącz" : " — otwórz sprawę");
              li.append(link); list.append(li);
            });
            if (!list.childElementCount) return;
            similar.append(list); var note = document.createElement("p"); note.className = "hint"; note.textContent = "Otwórz sprawę w nowej karcie lub kontynuuj zgłoszenie osobno. Wpisany tekst zostanie tutaj."; similar.append(note); similar.hidden = false;
          }).catch(function () { if (version === requestVersion) similar.hidden = true; });
      }, 350);
    }
    [title, category, locationField].forEach(function (field) { field.addEventListener("input", findSimilar); field.addEventListener("change", findSimilar); });
  }
  document.querySelectorAll("[data-attachment-picker]").forEach(function (picker) {
    var form = picker.closest("form"), input = picker.querySelector('input[type="file"]');
    var list = picker.querySelector("[data-attachment-list]"), status = picker.querySelector("[data-attachment-status]");
    var csrf = form.querySelector('input[name="_csrf"]');
    if (!window.fetch || !window.FormData || !csrf) return;
    picker.hidden = false;
    var busy = false, uploadedBytes = 0;
    function setBusy(value) {
      busy = value; input.disabled = value;
      form.querySelectorAll('button[type="submit"]').forEach(function (button) { button.disabled = value; });
    }
    function fail(message) { status.textContent = message || "Nie udało się dodać załącznika. Spróbuj ponownie."; }
    function json(response) {
      if (response.redirected) throw new Error("Nie udało się sprawdzić dostępu.");
      return response.json().catch(function () { return {}; }).then(function (data) {
        if (!response.ok) throw new Error(data.error || "Nie udało się dodać załącznika.");
        return data;
      });
    }
    function addRow(file) {
      if (!Number.isSafeInteger(file.id) || file.id < 1 || typeof file.url !== "string") throw new Error("Nieprawidłowa odpowiedź serwera.");
      var link = new URL(file.url, location.origin);
      if (link.origin !== location.origin || link.pathname !== picker.dataset.uploadUrl + "/" + file.id) throw new Error("Nieprawidłowy adres załącznika.");
      var row = document.createElement("div"), label = document.createElement("span"), hidden = document.createElement("input"), remove = document.createElement("button");
      row.className = "row"; label.textContent = file.name + " · " + Math.ceil(file.size / 1024) + " KB";
      hidden.type = "hidden"; hidden.name = "attachment"; hidden.value = String(file.id);
      remove.type = "button"; remove.className = "btn"; remove.textContent = "Usuń"; remove.setAttribute("aria-label", "Usuń załącznik " + file.name);
      row.append(label, hidden, remove);
      if (file.image) { var image = document.createElement("img"); image.className = "attachment-thumb"; image.src = link.href; image.alt = "Podgląd: " + file.name; row.append(image); }
      list.append(row); uploadedBytes += file.size;
      remove.addEventListener("click", function () {
        if (busy) return;
        setBusy(true); status.textContent = "Usuwanie załącznika…";
        fetch(link.pathname + "/usun", {method:"POST", credentials:"same-origin", body:new URLSearchParams({_csrf:csrf.value})})
          .then(json).then(function () { uploadedBytes -= file.size; row.remove(); status.textContent = "Załącznik usunięty."; })
          .catch(function (err) { fail(err.message); }).finally(function () { setBusy(false); });
      });
    }
    input.addEventListener("change", async function () {
      if (busy || !input.files.length) return;
      var files = Array.from(input.files);
      if (list.querySelectorAll('input[name="attachment"]').length + files.length > 3) { fail("Możesz dodać najwyżej 3 pliki."); input.value = ""; return; }
      setBusy(true);
      try {
        for (var file of files) {
          if (file.size > 12 * 1024 * 1024) throw new Error("Plik jest za duży do przesłania.");
          status.textContent = "Dodawanie: " + file.name + "…";
          var data = new FormData(); data.append("_csrf", csrf.value); data.append("file", file);
          var uploaded = await fetch(picker.dataset.uploadUrl, {method:"POST", credentials:"same-origin", body:data}).then(json);
          addRow(uploaded);
          if (uploadedBytes > 10 * 1024 * 1024) { fail("Pliki przekraczają łącznie 10 MB. Usuń jeden z nich przed wysłaniem."); return; }
        }
        status.textContent = "Załączniki gotowe do wysłania.";
      } catch (err) { fail(err.message); }
      finally { input.value = ""; setBusy(false); }
    });
    form.addEventListener("submit", function (event) {
      if (busy || uploadedBytes > 10 * 1024 * 1024) { event.preventDefault(); fail("Poczekaj na pliki lub zmniejsz łączny rozmiar załączników."); }
    });
  });
  var submittingForms = new WeakSet();
  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (event.defaultPrevented || !form.matches("form[data-single-submit]")) return;
    if (submittingForms.has(form)) { event.preventDefault(); return; }
    submittingForms.add(form);
    setTimeout(function () { form.querySelectorAll('button[type="submit"]').forEach(function (button) { button.disabled = true; }); }, 0);
  });
  window.addEventListener("pageshow", function () {
    submittingForms = new WeakSet();
    document.querySelectorAll('form[data-single-submit] button[type="submit"]').forEach(function (button) { button.disabled = false; });
  });
  document.querySelectorAll("form[data-mail-preview]").forEach(function (form) {
    var select = form.querySelector('select[name="issue"]');
    var output = form.querySelector("[data-preview-output]");
    var attach = form.querySelector("[data-attach]");
    var fallback = form.querySelector("[data-preview-fallback]");
    if (fallback) fallback.hidden = true;
    var version = 0;
    attach.disabled = true;
    select.addEventListener("change", function () {
      var current = ++version;
      attach.disabled = true;
      output.textContent = select.value ? "Ładowanie podglądu…" : "Wybierz sprawę.";
      if (!select.value) return;
      fetch(form.dataset.mailPreview + "?issue=" + encodeURIComponent(select.value), {credentials:"same-origin"})
        .then(function (response) { if (!response.ok || response.redirected) throw new Error("preview"); return response.json(); })
        .then(function (data) {
          if (current !== version) return;
          output.textContent = "Sprawa #" + data.issue + ": " + data.title + ". Autor: " + data.author + ". Powiadomionych obserwujących: " + data.recipients + ". " + (data.closed ? "Sprawa jest zamknięta. " : "") + "Podgląd odpowiedzi: " + data.entry_preview;
          attach.disabled = false;
        }).catch(function () { if (current === version) { output.textContent = "Nie udało się pobrać podglądu. Wybierz sprawę ponownie lub skorzystaj z odnośnika poniżej."; if (fallback) fallback.hidden = false; } });
    });
  });
  var summary = document.querySelector("[data-error-summary]");
  if (summary) summary.focus();
  var newDelay = document.querySelector("[data-new-delay]");
  var newSubmit = document.querySelector("[data-new-submit]");
  if (newDelay && newSubmit) {
    var updateNewSubmit = function () { newSubmit.textContent = newDelay.value === "now" ? "Wyślij do zarządcy" : "Zaplanuj wysyłkę"; };
    newDelay.addEventListener("change", updateNewSubmit);
    updateNewSubmit();
  }
  var issueList = document.querySelector(".list-heading");
  var listReturn = document.querySelector("[data-list-return]");
  try {
    if (issueList) {
      var scrollKey = "domofon-list-scroll:" + location.pathname + location.search;
      var y = sessionStorage.getItem(scrollKey);
      if (y !== null) { sessionStorage.removeItem(scrollKey); window.scrollTo(0, Number(y)); }
      document.querySelectorAll(".issue a.title, .issue form").forEach(function (el) {
        el.addEventListener(el.tagName === "FORM" ? "submit" : "click", function () {
          sessionStorage.setItem("domofon-list-url", location.pathname + location.search);
          sessionStorage.setItem(scrollKey, String(window.scrollY));
          var back = el.querySelector('input[name="dalej"]');
          if (back) back.value = location.pathname + location.search;
        });
      });
    }
    if (listReturn) {
      var saved = sessionStorage.getItem("domofon-list-url");
      if (saved && saved.split("?")[0] === listReturn.getAttribute("href").split("?")[0] && listReturn.getAttribute("href").indexOf("?") === -1) listReturn.href = saved;
    }
  } catch (_) { /* Storage can be disabled. Normal links and forms still work. */ }
  var stream = root.getAttribute("data-events");
  if (!stream || !window.EventSource) return;

  var live = document.querySelector(".live");
  var badge = document.querySelector("[data-unread]");
  var toasts = document.querySelector(".toasts");
  var issueNumber = root.getAttribute("data-issue");
  var newbar = document.querySelector(".newbar");

  // A quiet message in the corner: announced once by the live region around it, never takes focus, can be
  // closed, and stays while the pointer or the keyboard is on it.
  function toast(text, url) {
    if (!toasts) return;
    var el = document.createElement("div");
    el.className = "toast";
    var span = document.createElement("span");
    span.textContent = text + " ";
    el.appendChild(span);
    if (url) {
      var a = document.createElement("a");
      a.href = url;
      a.textContent = "Zobacz";
      span.appendChild(a);
    }
    var close = document.createElement("button");
    close.type = "button";
    close.className = "toast-close";
    close.setAttribute("aria-label", "Zamknij powiadomienie");
    close.textContent = "×";
    close.addEventListener("click", function () { el.remove(); });
    el.appendChild(close);
    while (toasts.children.length >= 3) toasts.removeChild(toasts.firstChild);
    toasts.appendChild(el);
    var timer;
    function later() { clearTimeout(timer); timer = setTimeout(function () { el.remove(); }, 12000); }
    el.addEventListener("mouseenter", function () { clearTimeout(timer); });
    el.addEventListener("mouseleave", later);
    el.addEventListener("focusin", function () { clearTimeout(timer); });
    el.addEventListener("focusout", later);
    later();
  }

  function setUnread(n) {
    if (!badge) return;
    badge.textContent = String(n);
    badge.hidden = n < 1;
    var btn = badge.closest("a");
    if (btn) btn.setAttribute("aria-label", "Powiadomienia, nieprzeczytane: " + n);
  }

  var refreshSerial = 0;
  function refreshTimeline() {
    var box = document.getElementById("timeline");
    if (!box) return;
    var serial = ++refreshSerial;
    fetch(location.pathname + "?fragment=timeline", {credentials:"same-origin"})
      .then(function (response) {
        if (!response.ok || response.redirected) throw new Error("access");
        return response.text();
      }).then(function (html) {
        if (serial !== refreshSerial) return;
        var editing = box.contains(document.activeElement) || box.querySelector("details[open]") || Array.from(box.querySelectorAll('input:not([type="hidden"]), textarea')).some(function (input) { return input.value.trim() !== ""; });
        if (editing) { toast("W sprawie są nowe zmiany. Zakończ edycję i odśwież stronę."); return; }
        var y = window.scrollY, x = window.scrollX;
        box.innerHTML = html;
        var snapshot = box.querySelector("[data-issue-summary]");
        var follow = document.querySelector("[data-follow-button]");
        var support = document.querySelector("[data-support-button]");
        if (snapshot && follow) {
          var following = snapshot.dataset.following === "true";
          follow.setAttribute("aria-pressed", String(following));
          var followText = following ? "Obserwujesz" : "Obserwuj sprawę";
          var textNode = Array.from(follow.childNodes).find(function (node) { return node.nodeType === Node.TEXT_NODE; });
          if (textNode) textNode.nodeValue = followText;
        }
        if (snapshot && support) {
          support.setAttribute("aria-pressed", snapshot.dataset.supporting);
          support.textContent = snapshot.querySelector("[data-support-label]").textContent;
        }
        window.scrollTo(x, y);
      }).catch(function () { toast("Nie udało się odświeżyć sprawy. Sprawdź dostęp i odśwież stronę."); });
  }

  var es = new EventSource(stream);
  var disconnected = false;
  es.onopen = function () {
    if (live) live.classList.add("on");
    if (disconnected) toast("Połączenie na żywo zostało przywrócone. Odśwież stronę, aby sprawdzić zmiany.");
    disconnected = false;
  };
  es.onerror = function () {
    if (live) live.classList.remove("on");
    if (!disconnected) toast("Połączenie na żywo przerwane. Trwa próba ponownego połączenia.");
    disconnected = true;
  };
  es.addEventListener("notify", function (ev) {
    var d = JSON.parse(ev.data);
    setUnread(d.unread);
    toast(d.text, d.url);
  });
  es.addEventListener("issue", function (ev) {
    var d = JSON.parse(ev.data);
    if (issueNumber && String(d.number) === issueNumber) {
      refreshTimeline();
    } else if (newbar) {
      newbar.hidden = false;
    }
  });
})();
