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
    hint.textContent = comment ? "Komentarz widzą osoby mające dostęp do sprawy. Nie jest wysyłany do zarządcy." : "Wiadomość zostanie przygotowana do wysyłki do zarządcy i będzie widoczna osobom mającym dostęp do sprawy.";
    button.textContent = comment ? "Dodaj komentarz" : (delay.querySelector("select").selectedIndex ? "Zaplanuj" : "Wyślij do zarządcy");
  }
  kinds.forEach(function (kind) { kind.addEventListener("change", updateKind); });
  var delaySelect = document.querySelector("[data-delay] select");
  if (delaySelect) delaySelect.addEventListener("change", updateKind);
  updateKind();
  document.querySelectorAll("form[data-single-submit]").forEach(function (form) {
    var submitting = false;
    form.addEventListener("submit", function (event) {
      if (submitting) { event.preventDefault(); return; }
      submitting = true;
      setTimeout(function () { form.querySelectorAll('button[type="submit"]').forEach(function (button) { button.disabled = true; }); }, 0);
    });
    window.addEventListener("pageshow", function () { submitting = false; form.querySelectorAll('button[type="submit"]').forEach(function (button) { button.disabled = false; }); });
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
      if (saved && saved.split("?")[0] === listReturn.getAttribute("href")) listReturn.href = saved;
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
      toast("W sprawie są nowe zmiany. Odśwież stronę, aby je zobaczyć.");
    } else if (newbar) {
      newbar.hidden = false;
    }
  });
})();
