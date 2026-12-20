// Sign-in and password pages: a "Pokaż hasło" switch next to password fields and focus on the error.
(function () {
  "use strict";
  document.querySelectorAll("input[type=password][data-reveal]").forEach(function (input, i) {
    var wrap = input.parentElement.classList.contains("reveal-wrap") ? input.parentElement : null;
    if (!wrap) {
      wrap = document.createElement("div");
      wrap.className = "reveal-wrap";
      input.parentNode.insertBefore(wrap, input);
      wrap.appendChild(input);
    }
    var button = document.createElement("button");
    button.type = "button";
    button.className = "reveal-btn";
    button.textContent = "Pokaż hasło";
    button.setAttribute("aria-pressed", "false");
    button.setAttribute("aria-controls", input.id || (input.id = "haslo-" + i));
    button.addEventListener("click", function () {
      var show = input.type === "password";
      input.type = show ? "text" : "password";
      button.setAttribute("aria-pressed", String(show));
    });
    // the password is never left visible in the page that goes back in history
    input.form && input.form.addEventListener("submit", function () { input.type = "password"; button.setAttribute("aria-pressed", "false"); });
    wrap.appendChild(button);
  });
  var err = document.querySelector("[data-focus-on-load]");
  if (err) err.focus();
})();
