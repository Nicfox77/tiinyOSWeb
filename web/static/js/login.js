"use strict";
(function () {
  var root = document.documentElement;
  var theme = document.getElementById("theme-toggle");
  function applyTheme(value) {
    if (value === "light" || value === "dark") root.dataset.theme = value;
  }
  try { applyTheme(localStorage.getItem("pocket-console.theme")); } catch (_) {}
  theme.addEventListener("click", function () {
    var dark = root.dataset.theme === "dark" || (!root.dataset.theme && matchMedia("(prefers-color-scheme: dark)").matches);
    var value = dark ? "light" : "dark";
    applyTheme(value);
    try { localStorage.setItem("pocket-console.theme", value); } catch (_) {}
  });

})();
