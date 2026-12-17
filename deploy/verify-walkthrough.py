"""Exercise the offline walkthrough, including CSP and phone layout."""

import sys
from pathlib import Path

try:
    from patchright.sync_api import sync_playwright
except ImportError:
    from playwright.sync_api import sync_playwright

url = Path(sys.argv[1]).resolve().as_uri()
with sync_playwright() as p:
    browser = p.chromium.launch(
        **({"executable_path": sys.argv[2]} if len(sys.argv) > 2 else {})
    )
    for width in (360, 1280):
        page = browser.new_page(
            viewport={"width": width, "height": 850},
            color_scheme="light" if width > 400 else "dark",
        )
        page.set_default_timeout(10000)
        errors, external = [], []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("request", lambda r: external.append(r.url) if r.url != url else None)
        page.goto(url)
        assert page.locator("nav button").count() == 6, errors
        if len(sys.argv) > 3:
            page.screenshot(
                path=str(Path(sys.argv[3]) / f"walkthrough-{width}.png"), full_page=True
            )
        dialog = page.locator("dialog")

        def click(s):
            dialog.get_by_role("button", name=s, exact=True).click()

        for index, title in enumerate(
            [
                "Set up this Pocket",
                "Resources",
                "Manage models",
                "Agent Store",
                "Environments",
                "Host services",
            ]
        ):
            page.locator("nav button").nth(index).click()
            dialog.get_by_text(title, exact=True).first.wait_for()
            if index == 2:
                click("Profiles")
                dialog.get_by_role("button", name="Review plan").first.click()
                dialog.get_by_text("Load · Coding model · sample/code").wait_for()
                dialog.get_by_text("Offline example.", exact=False).wait_for()
                dialog.get_by_text("Keep loaded · Transcriber").wait_for()
                assert "Next change unavailable" not in dialog.inner_text()
            if index == 3:
                click("Choose installation")
                dialog.get_by_label("Install in environment").select_option("studio")
                click("Install CLI")
                dialog.get_by_text("studio", exact=True).wait_for()
                click("Cancel")
                click("Install Docker service")
                dialog.get_by_text("pocket-zeroclaw", exact=True).wait_for()
                click("Cancel")
                dialog.get_by_text("Connect to ZeroClaw").click()
            if index == 4:
                assert dialog.get_by_role("button", name="Tailscale", exact=True).count() == 0
                for name in ["Restore clean", "Delete snapshot before-upgrade"]:
                    dialog.get_by_text("Resource limits, snapshots and removal", exact=True).first.click()
                    click(name)
                    dialog.get_by_label("Confirm environment name").wait_for()
                    click("Cancel")
                dialog.get_by_text("New Debian environment", exact=True).click()
                dialog.get_by_label("Workspace template").select_option(
                    "Container development"
                )
                dialog.get_by_label("Environment name").fill("project")
                click("Create")
                click("Confirm create environment")
                dialog.get_by_text(
                    "This step needs a connected Pocket.", exact=False
                ).wait_for()
            if index == 5:
                dialog.get_by_text("Tiiny Vault").wait_for()
            assert dialog.evaluate("el=>el.scrollWidth<=el.clientWidth+1"), (
                width,
                title,
            )
            click("Close")
        assert not errors and not external, (errors, external)
        page.close()
    browser.close()
    print("Six offline walkthrough sections passed at 360 and 1280 pixels")
