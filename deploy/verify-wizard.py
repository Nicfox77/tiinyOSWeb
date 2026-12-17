"""Exercise the packaged browser wizard without any connection to a device."""

import os
from pathlib import Path
import subprocess
import sys
import tempfile
from urllib.parse import urlparse

try:
    from patchright.sync_api import sync_playwright
except ImportError:
    from playwright.sync_api import sync_playwright

with tempfile.TemporaryDirectory() as tmp, sync_playwright() as p:
    ssh = Path(tmp) / "ssh"
    ssh.write_text('#!/bin/sh\nif test "$7" = -T; then cat >/dev/null; fi\n')
    ssh.chmod(0o700)
    home = Path(tmp)
    (home / ".ssh").mkdir()
    key = home / ".ssh/id_ed25519"
    key.write_text("fixture only")
    key.with_suffix(".pub").write_text("fixture public key")
    vendor = home / "tiiny"
    vendor.write_text('#!/bin/sh\necho "$*" >> "$HOME/enrollment"\n')
    vendor.chmod(0o700)
    env = dict(
        os.environ, HOME=tmp, TIINY_NO_BROWSER="1", PATH=tmp + os.pathsep + os.environ["PATH"]
    )
    proc = subprocess.Popen(
        [sys.argv[1], "wizard"], stdout=subprocess.PIPE, text=True, env=env
    )
    try:
        assert "Verified" in proc.stdout.readline()
        url = proc.stdout.readline().strip().split()[-1]
        assert urlparse(url).hostname == "127.0.0.1"
        b = p.chromium.launch(executable_path=sys.argv[2])
        for width in [390, 1200]:
            page = b.new_page(
                viewport={"width": width, "height": 880},
                color_scheme="light" if width > 400 else "dark",
            )
            page.set_default_timeout(5500)
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.goto(url)
            assert page.request.get(url + "../").status == 404
            assert (
                page.request.post(
                    url + "start",
                    headers={"Origin": "https://example.invalid", "X-Setup": "1"},
                ).status
                == 403
            )
            assert page.evaluate("document.body.scrollWidth<=innerWidth")
            page.screenshot(
                path=str(Path(sys.argv[3]) / f"setup-{width}.png"), full_page=True
            )
            with page.expect_popup() as popup:
                page.locator("a[href=tour]").click()
            tour = popup.value
            tour.locator("nav button").first.wait_for()
            assert tour.locator("nav button").count() == 6
            tour.close()
            assert page.locator("#action").input_value() == "install"
            assert not page.locator("#path").is_visible()
            page.locator("#first").click()
            assert page.locator("#action").input_value() == "enroll"
            page.locator("#host").fill("172.16.122.81")
            page.once("dialog", lambda dialog: dialog.accept())
            page.locator("#submit").click()
            page.get_by_text("SSH connection verified.", exact=False).wait_for()
            assert (home / "enrollment").read_text().splitlines() == [
                "connect 172.16.122.81", "login", "ssh enable", "ssh status"
            ]
            (home / "enrollment").unlink()
            assert key.read_text() == "fixture only"
            assert page.locator("#action").input_value() == "install"
            page.locator("summary").click()
            page.locator("#action").select_option("check")
            page.locator("#host").fill("owner@fixture")
            page.locator("#path").fill("/data/../test")
            page.locator("#submit").click()
            page.get_by_text("Enter a trusted SSH", exact=False).first.wait_for()
            page.locator("#path").fill("/data/fixture")
            for text in [
                "Host checks passed",
                "Installation complete",

            ]:
                page.locator("#submit").click()
                page.get_by_text(text, exact=False).wait_for()
            assert page.locator("#action").input_value() == "enable"
            page.locator("#action").select_option("run")
            page.locator("#submit").click()
            page.get_by_text("Session ended.", exact=True).wait_for()
            page.locator("#action").select_option("manage")
            page.once("dialog", lambda dialog: dialog.accept())
            page.locator("#submit").click()
            page.get_by_text("Management session ended.", exact=False).wait_for()
            for action, text in [
                ("enable", "Automatic startup enabled."),
                ("connect", "Tunnel closed."),
                ("disable", "Automatic startup disabled."),
                ("integrate", "Startup and host access enabled."),
            ]:
                page.locator("#action").select_option(action)
                if action in ("enable","integrate"):
                    assert page.locator("#access").is_visible()
                    page.locator("#access").select_option("all" if action=="integrate" else "local")
                if action != "connect":
                    page.once("dialog", lambda dialog: dialog.accept())
                page.locator("#submit").click()
                page.get_by_text(text, exact=False).wait_for()
                if action in ("enable", "integrate"):
                    assert page.locator("#action").input_value() == "connect"
            page.locator("#action").select_option("uninstall")
            page.once("dialog", lambda dialog: dialog.dismiss())
            page.locator("#submit").click()
            assert page.locator("#action").input_value() == "uninstall"
            page.once("dialog", lambda dialog: dialog.accept())
            page.locator("#submit").click()
            page.get_by_text("Console retired.", exact=False).wait_for()
            assert page.locator("#action").input_value() == "install"
            assert not errors, errors
            page.close()
        b.close()
    finally:
        proc.terminate()
        proc.wait(timeout=5)
print(
    "Setup wizard passed desktop, mobile, origin checks, tour, install and run with simulated SSH"
)
