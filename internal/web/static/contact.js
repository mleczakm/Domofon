// Progressive enhancement: the same Formspree endpoint remains usable without JavaScript.
(function () {
  "use strict";
  var form = document.getElementById("contact-form");
  if (!form || !window.fetch || !window.FormData) return;
  var success = form.querySelector("[data-contact-success]");
  var error = form.querySelector("[data-contact-error]");
  var submit = form.querySelector("[data-contact-submit]");
  var sending = false;
  function clearErrors() {
    form.querySelectorAll("[data-contact-field-error]").forEach(function (el) { el.textContent = ""; });
    form.querySelectorAll('[aria-invalid="true"]').forEach(function (el) { el.removeAttribute("aria-invalid"); });
  }
  form.addEventListener("submit", function (event) {
    event.preventDefault();
    if (sending) return;
    sending = true;
    success.hidden = true;
    error.hidden = true;
    clearErrors();
    submit.disabled = true;
    form.setAttribute("aria-busy", "true");
    fetch(form.action, {method: "POST", body: new FormData(form), headers: {Accept: "application/json"}})
      .then(function (response) {
        return response.json().catch(function () { return {}; }).then(function (data) {
          if (!response.ok) {
            if (Array.isArray(data.errors)) data.errors.forEach(function (item) {
              if (!item || typeof item.field !== "string") return;
              var field = form.elements.namedItem(item.field);
              var target = Array.from(form.querySelectorAll("[data-contact-field-error]")).find(function (el) { return el.dataset.contactFieldError === item.field; });
              if (field && target) { field.setAttribute("aria-invalid", "true"); target.textContent = typeof item.message === "string" ? item.message : "Sprawdź to pole."; }
            });
            throw new Error("formspree");
          }
          form.reset();
          success.hidden = false;
          success.focus();
        });
      }).catch(function () { error.hidden = false; error.focus(); })
      .finally(function () { sending = false; submit.disabled = false; form.removeAttribute("aria-busy"); });
  });
})();
