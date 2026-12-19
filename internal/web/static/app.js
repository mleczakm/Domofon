// Domofon: live updates over Server-Sent Events, without any library.
(function () {
  "use strict";
  var root = document.documentElement;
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

  function refreshTimeline() {
    var box = document.getElementById("timeline");
    if (!box) return;
    fetch(location.pathname + "?fragment=timeline", { credentials: "same-origin" })
      .then(function (r) { return r.ok ? r.text() : null; })
      .then(function (html) {
        if (html === null) return;
        var known = {};
        box.querySelectorAll("[data-entry]").forEach(function (e) { known[e.getAttribute("data-entry")] = true; });
        box.innerHTML = html;
        box.querySelectorAll("[data-entry]").forEach(function (e) {
          if (!known[e.getAttribute("data-entry")]) e.classList.add("fresh");
        });
      });
  }

  var es = new EventSource(stream);
  es.onopen = function () { if (live) live.classList.add("on"); };
  es.onerror = function () { if (live) live.classList.remove("on"); };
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
