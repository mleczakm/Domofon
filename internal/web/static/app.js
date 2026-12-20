// Domofon: live updates over Server-Sent Events, without any library.
(function () {
  "use strict";
  var root = document.documentElement;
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
  var submittingForms = new WeakSet();
  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form.matches("form[data-single-submit]")) return;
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

  function toast(text, url) {
    if (!toasts) return;
    var el = document.createElement("div");
    el.className = "toast";
    el.setAttribute("role", "status");
    var span = document.createElement("span");
    span.textContent = text + " ";
    el.appendChild(span);
    if (url) {
      var a = document.createElement("a");
      a.href = url;
      a.textContent = "Zobacz";
      el.appendChild(a);
    }
    toasts.appendChild(el);
    setTimeout(function () { el.remove(); }, 9000);
  }

  function setUnread(n) {
    if (!badge) return;
    badge.textContent = String(n);
    badge.hidden = n < 1;
    var btn = badge.closest("a");
    if (btn) btn.setAttribute("aria-label", "Powiadomienia: " + n + " nowe");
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
