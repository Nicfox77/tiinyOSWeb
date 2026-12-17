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

  var form = document.getElementById("unlock-form");
  var button = document.getElementById("unlock-button");
  var heading = document.getElementById("heading");
  var description = document.getElementById("description");
  var message = document.getElementById("message");
  var submitting = false;
  var waiting = false;
  var checking = false;
  function say(text, error) {
    message.textContent = text;
    message.className = error ? "error" : "";
  }
  async function check() {
    if (checking) return;
    checking = true;
    try {
      var response = await fetch("/unlock/state", {cache: "no-store", redirect: "error"});
      var data = await response.json();
      if (!response.ok) throw new Error();
      if (data.ready) {
        form.hidden = true;
        heading.textContent = "Your console is ready";
        description.textContent = "Opening Pocket Console…";
        document.getElementById("open-console").hidden = false;
        window.location.replace("/");
      } else if (data.storage === "locked" && !waiting) {
        form.hidden = false;
        heading.textContent = "Unlock your Tiiny";
        description.textContent = "Enter your device password to unlock storage and start your apps.";
        button.disabled = submitting;
      } else {
        form.hidden = true;
        heading.textContent = data.storage === "pending" ? "Checking the unlock request" : "Starting your console";
        description.textContent = data.storage === "pending" ? "Waiting for the device to confirm. Your password will not be sent again." : "Storage is unlocking or your apps are starting. This page will open the console when it is ready.";
      }
    } catch (_) {
      form.hidden = true;
      heading.textContent = "Waiting for your Tiiny";
      description.textContent = "The device is not answering yet. We’ll keep checking.";
    } finally {
      checking = false;
      window.setTimeout(check, 2000);
    }
  }
  form.addEventListener("submit", async function (event) {
    event.preventDefault();
    if (submitting || waiting) return;
    submitting = true;
    button.disabled = true;
    var body = new URLSearchParams(new FormData(form));
    document.getElementById("password").value = "";
    say("Unlocking your device…", false);
    try {
      var response = await fetch("/unlock/submit", {method: "POST", body: body, redirect: "error"});
      body.delete("password");
      var data = await response.json();
      if (response.ok) {
        waiting = true;
        form.hidden = true;
        say("Password accepted. Starting your apps…", false);
      } else {
        waiting = response.status === 502 || response.status === 409;
        say(data.error || "The unlock could not be confirmed. Check the device status.", true);
      }
    } catch (_) {
      waiting = true;
      say("The unlock could not be confirmed. Waiting for device status; your password will not be sent again.", true);
    } finally {
      body.delete("password");
      submitting = false;
      button.disabled = waiting;
    }
  });
  check();
})();
