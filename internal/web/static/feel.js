// Domofon: the feel of a native app — haptic taps, pressed states, a progress bar while a page loads,
// and sections that slide in as they come into view. Nothing here is needed for the app to work.
(function () {
  "use strict";
  if ("IntersectionObserver" in window) document.documentElement.classList.add("js-reveal");
  var off = false;
  try { off = localStorage.getItem("domofon:haptyka") === "off"; } catch (e) {}

  // iOS Safari has no vibration API, but toggling a native switch gives a system haptic tick (iOS 18+).
  var iosSwitch = null;
  function iosTick() {
    if (!iosSwitch) {
      var label = document.createElement("label");
      label.setAttribute("aria-hidden", "true");
      label.style.cssText = "position:fixed;left:-9999px;top:0;width:1px;height:1px;overflow:hidden;opacity:0;pointer-events:none";
      var input = document.createElement("input");
      input.type = "checkbox";
      input.setAttribute("switch", "");
      input.tabIndex = -1;
      label.appendChild(input);
      document.body.appendChild(label);
      iosSwitch = label;
    }
    iosSwitch.click();
  }
  var patterns = { tap: 8, press: 12, toggle: [6, 50, 10], success: [10, 60, 18], warn: [18, 80, 18] };
  function haptic(kind) {
    if (off) return;
    var p = patterns[kind] || patterns.tap;
    if (navigator.vibrate) { try { navigator.vibrate(p); } catch (e) {} return; }
    if (/iP(hone|ad|od)/.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1)) {
      iosTick();
      if (Array.isArray(p)) setTimeout(iosTick, 70);
    }
  }
  window.domofonHaptic = haptic;

  // iOS applies :active only when a touch listener exists
  document.addEventListener("touchstart", function () {}, { passive: true });

  document.addEventListener("click", function (e) {
    var el = e.target.closest && e.target.closest("button, .btn, .tab, .bell, .bellbtn, .toggle, .tabbar a, summary, .seg label, .kinds label, .check, .swatch");
    if (!el || el.disabled) return;
    if (el.matches(".bell, .toggle, .swatch")) haptic("toggle");
    else if (el.matches(".btn.primary, .tab-new, [type=submit]")) haptic("press");
    else haptic("tap");
  }, true);

  // a thin bar shows that the next page is on its way (only when it takes a moment)
  var bar = document.createElement("div");
  bar.className = "progress";
  bar.setAttribute("aria-hidden", "true");
  document.addEventListener("DOMContentLoaded", function () { document.body.appendChild(bar); });
  var timer = 0;
  function loading() { clearTimeout(timer); timer = setTimeout(function () { bar.classList.add("on"); }, 120); }
  function done() { clearTimeout(timer); bar.classList.remove("on"); document.querySelectorAll(".is-busy").forEach(function (b) { b.classList.remove("is-busy"); });
    document.querySelectorAll(".is-sending").forEach(function (b) { b.classList.remove("is-sending"); if (b.dataset.idleText) b.textContent = b.dataset.idleText; }); }
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[href]");
    if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || a.target || a.hasAttribute("download")) return;
    var url = new URL(a.href, location.href);
    if (url.origin !== location.origin || (url.pathname === location.pathname && url.search === location.search && url.hash)) return;
    loading();
  });
  document.addEventListener("submit", function (e) {
    var form = e.target, button = e.submitter;
    setTimeout(function () { // scripts that send the form themselves cancel the event first
      if (e.defaultPrevented || form.target) return;
      loading();
      if (!button || !button.classList || !button.classList.contains("btn") || form.method.toLowerCase() !== "post") return;
      if (button.dataset.busyText) { // say what is happening, and do not let it be sent twice
        button.dataset.idleText = button.textContent;
        button.textContent = button.dataset.busyText;
        button.classList.add("is-sending");
      } else {
        button.classList.add("is-busy");
      }
    }, 0);
  });
  window.addEventListener("pageshow", done);
  window.addEventListener("pagehide", function () { clearTimeout(timer); });

  // a colour picked from the community photo is saved at once
  document.documentElement.classList.add("js-autosubmit");
  document.addEventListener("change", function (e) {
    var form = e.target.form;
    if (form && form.hasAttribute("data-autosubmit")) { haptic("success"); form.requestSubmit ? form.requestSubmit() : form.submit(); }
    // a chosen photo shows at once, before it is sent
    if (form && form.hasAttribute("data-cover-form") && e.target.files && e.target.files[0] && window.FileReader) {
      var preview = document.querySelector("[data-cover-preview]");
      if (!preview || e.target.files[0].size > 15 * 1024 * 1024) return;
      var reader = new FileReader();
      reader.onload = function () { preview.hidden = false; preview.style.backgroundImage = "linear-gradient(180deg, rgb(0 0 0 / 0) 25%, rgb(0 0 0 / .62)), url(\"" + reader.result + "\")"; };
      reader.readAsDataURL(e.target.files[0]);
    }
  });

  // sections slide in once
  function reveal() {
    var items = document.querySelectorAll(".reveal");
    if (!items.length) return;
    if (!("IntersectionObserver" in window)) { document.documentElement.classList.add("no-io"); return; }
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) { if (entry.isIntersecting) { entry.target.classList.add("in"); io.unobserve(entry.target); } });
    }, { rootMargin: "0px 0px -8% 0px", threshold: 0.08 });
    items.forEach(function (el) { io.observe(el); });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", reveal); else reveal();
})();
