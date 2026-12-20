// Contact form (GOV.UK pattern): errors next to the fields and in a summary at the top, what was typed is
// kept, the button says "Wysyłanie…" and cannot be pressed twice, and a clear confirmation follows.
// Without JavaScript the same Formspree endpoint still works, with the browser's own checks.
(function () {
  "use strict";
  var form = document.getElementById("contact-form");
  if (!form || !window.fetch || !window.FormData) return;
  form.noValidate = true; // our messages replace the browser's bubbles
  var success = form.querySelector("[data-contact-success]");
  var error = form.querySelector("[data-contact-error]");
  var summary = form.querySelector("[data-contact-summary]");
  var summaryList = form.querySelector("[data-contact-summary-list]");
  var submit = form.querySelector("[data-contact-submit]");
  var label = submit.textContent;
  var sending = false;
  var messages = {
    name: "Wpisz imię i nazwisko.",
    email: "Wpisz adres e-mail, np. jan.kowalski@example.com.",
    email_format: "Adres e-mail powinien wyglądać tak: jan.kowalski@example.com.",
    message: "Napisz wiadomość — kilka zdań wystarczy.",
    lokale: "Liczbę lokali wpisz cyframi, np. 24.",
    zgoda: "Zaznacz, że akceptujesz politykę prywatności."
  };
  function slot(name) {
    return Array.from(form.querySelectorAll("[data-contact-field-error]")).find(function (el) { return el.dataset.contactFieldError === name; });
  }
  function clearErrors() {
    form.querySelectorAll("[data-contact-field-error]").forEach(function (el) { el.textContent = ""; });
    form.querySelectorAll('[aria-invalid="true"]').forEach(function (el) { el.removeAttribute("aria-invalid"); });
    summaryList.textContent = "";
    summary.hidden = true;
  }
  function mark(name, text) {
    var field = form.elements.namedItem(name);
    var target = slot(name);
    if (!field || !target) return;
    field.setAttribute("aria-invalid", "true");
    target.textContent = text;
    var li = document.createElement("li");
    var a = document.createElement("a");
    a.href = "#" + field.id;
    a.textContent = text;
    a.addEventListener("click", function (e) { e.preventDefault(); field.focus(); });
    li.appendChild(a);
    summaryList.appendChild(li);
  }
  function check() {
    var v = function (n) { return (form.elements.namedItem(n).value || "").trim(); };
    if (!v("name")) mark("name", messages.name);
    if (!v("email")) mark("email", messages.email);
    else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v("email"))) mark("email", messages.email_format);
    if (v("lokale") && !/^[0-9]+$/.test(v("lokale"))) mark("lokale", messages.lokale);
    if (!v("message")) mark("message", messages.message);
    if (!form.elements.namedItem("zgoda").checked) mark("zgoda", messages.zgoda);
    return summaryList.children.length === 0;
  }
  function showSummary() { summary.hidden = false; summary.focus(); }
  form.addEventListener("submit", function (event) {
    event.preventDefault();
    if (sending) return;
    success.hidden = true;
    error.hidden = true;
    clearErrors();
    if (!check()) { showSummary(); return; }
    sending = true;
    submit.disabled = true;
    submit.textContent = "Wysyłanie…";
    form.setAttribute("aria-busy", "true");
    fetch(form.action, {method: "POST", body: new FormData(form), headers: {Accept: "application/json"}})
      .then(function (response) {
        return response.json().catch(function () { return {}; }).then(function (data) {
          if (!response.ok) {
            var known = false;
            if (Array.isArray(data.errors)) data.errors.forEach(function (item) {
              if (!item || typeof item.field !== "string" || !slot(item.field)) return;
              known = true;
              mark(item.field, typeof item.message === "string" ? item.message : "Sprawdź to pole.");
            });
            if (known) { showSummary(); return; }
            throw new Error("formspree");
          }
          form.reset();
          success.hidden = false;
          success.focus();
          if (window.domofonHaptic) window.domofonHaptic("success");
        });
      }).catch(function () { error.hidden = false; error.focus(); })
      .finally(function () { sending = false; submit.disabled = false; submit.textContent = label; form.removeAttribute("aria-busy"); });
  });
})();
