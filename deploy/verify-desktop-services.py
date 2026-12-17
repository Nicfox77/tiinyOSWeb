"""Exercise the browser services without a Pocket, login, or vendor assets."""

import json
import sys
from pathlib import Path
from urllib.parse import parse_qs, urlparse

try:
    from patchright.sync_api import sync_playwright
except ImportError:
    from playwright.sync_api import sync_playwright

root = Path(__file__).resolve().parents[1] / "web/static/js"
library = [
    dict(
        kind="note",
        id="sample",
        title="Test",
        body="<b>Private</b>",
        updated=1,
        revision=1,
    )
]
requests = []
access = dict(mode="local", current="lan", hostname="pocket.local", fingerprint="AB"*32,
              addresses=[dict(kind="lan",device="wlan0",url="https://192.168.2.3:18443/")])
guests = []
container = dict(state="available",version="0.9.1")
memory = dict(stats=dict(total_documents=2,total_nodes=1,pending_operations=0,failed_operations=0),enabled=True, online=True, origin="https://fixture.invalid:9443")


def route(r):
    path = urlparse(r.request.url).path
    requests.append(path)
    if path == "/":
        r.fulfill(
            content_type="text/html",
            body="""<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/desktop.css"><meta name="csrf" content="fixture"><div class="workspace-body"><nav class="workspace-navigation"><button class="workspace-nav-row" aria-label="Vault"><span>Vault</span></button><button>Backup & Restore</button><button>Firmware</button><button>Pocket settings</button><button>Apps and agents</button><button>Tailscale</button></nav><main class="workspace-content"><div class="agent-store-grid"></div>
            <div class="model-store"><div class="model-store-header"><div class="model-store-filter-row"><div class="model-store-tabs"></div></div></div>
            <div class="model-store-list-host"><input aria-label="Catalog search"></div></div></main></div><script src="/qr.js"></script><script src="/manage.js"></script><script src="/services.js"></script><script src="/start.js"></script>""",
        )
    elif path == "/healthz":
        r.fulfill(json=dict(version="0.1.0-alpha.1", source="private.example"))
    elif path == "/desktop.css":
        r.fulfill(content_type="text/css", path=root.parent / "css/desktop.css")
    elif path == "/qr.js":
        r.fulfill(content_type="application/javascript",path=root / "qr.js")
    elif path == "/desktop/manage/access":
        r.fulfill(json=access)
    elif path == "/manage.js":
        r.fulfill(content_type="application/javascript", path=root / "desktop-manage.js")
    elif path == "/services.js":
        r.fulfill(
            content_type="application/javascript", path=root / "desktop-services.js"
        )
    elif path == "/start.js":
        r.fulfill(
            content_type="application/javascript",
            body="""const s = createPocketServices({read:async p=>(await fetch(p)).json()});s.mount();document.addEventListener('click',e=>s.intercept(e.target.closest('button')));""",
        )
    elif path == "/desktop/memory":
        r.fulfill(json=memory)
    elif path == "/banks/pocket":
        r.fulfill(content_type="text/html", body="<h1>Pocket bank</h1>")
    elif path == "/desktop/manage/comfy":
        r.fulfill(json=dict(state="healthy", origin="https://fixture.invalid:9444"))
    elif path == "/desktop/resources":
        r.fulfill(json=dict(npu=20, ram=60, soc=15, temperature=44, watts=None))
    elif path == "/desktop/manage/speed":
        r.fulfill(json=dict(model="Example",at="2026-01-01T12:00:00Z",prefill=200.25,decode=13.5))
    elif path == "/desktop/manage/usage":
        r.fulfill(json=dict(free=2**30,total=4*2**30,docker=[dict(name="service",cpu="5%",memory="1GiB",tasks="1")],guests=None))
    elif path == "/desktop/models":
        r.fulfill(json=dict(Budget="60 units",BudgetUsed=60,Installed=[
            dict(ID="k",Capabilities="image", Name="Krea", Resident=True,Status="ready",Cost="60",Actions=["unload"]),
            dict(ID="c",Capabilities="chat",Name="Coding",Resident=False,Status="absent",Cost="50",Actions=["delete"])]))
    elif path == "/static/img/comfyui.svg":
        r.fulfill(content_type="image/svg+xml", path=root.parent / "img/comfyui.svg")
    elif path == "/static/img/zeroclaw.svg":
        r.fulfill(content_type="image/svg+xml", path=root.parent / "img/zeroclaw.svg")
    elif path == "/desktop/manage/apps":
        r.fulfill(json=dict(apps=[dict(Name="Example",ID="wa-example",Status="running",Version="1")]))
    elif path == "/desktop/manage/custom":
        r.fulfill(json=[dict(name="Workspace UI",status="stopped",backups=2,persistent=True)])
    elif path == "/desktop/manage/zero-docker":
        r.fulfill(json=container)
    elif path == "/desktop/manage/host":
        r.fulfill(json=dict(ready=True, image=True, rows=guests))
    elif path == "/desktop/manage/mesh":
        r.fulfill(json=dict(state="Running", server="https://mesh.example.org",
                            profiles=[dict(id="bade", name="Work", selected=False)]))
    elif path in ("/desktop/manage/review", "/desktop/manage/apply"):
        form = parse_qs(r.request.post_data)
        assert form["csrf"] == ["fixture"]
        op = form["op"][0]
        if op == "console-access":
            assert form["id"] == ["console"] and form["option"] == ["all"]
            if path.endswith("review"):
                return r.fulfill(json=dict(ticket="access"))
            assert form["ticket"] == ["access"]
            access["mode"]="all"
            return r.fulfill(json=access)
        if op in ("zeroclaw", "zero-install", "zero-stop", "zero-start"):
            assert form["id"] == ["studio" if op == "zeroclaw" else "pocket-zeroclaw"]
            assert "option" not in form
            if path.endswith("review"):
                return r.fulfill(json=dict(ticket=op))
            assert form["ticket"] == [op]
            if op == "zeroclaw":
                guests[0].update(canInstall=False,agent="ZeroClaw CLI installed")
            else:
                container.update(state="exited" if op == "zero-stop" else "running")
            return r.fulfill(json=True)
        assert form["op"] == ["mesh-login"] and form["option"] == ["https://mesh.example.org:8443"]
        if path.endswith("review"):
            r.fulfill(json=dict(ticket="approved"))
        else:
            assert form["ticket"] == ["approved"]
            r.fulfill(json=dict(server=form["option"][0], url=form["option"][0]+"/register/test"))
    elif path == "/desktop/library":
        form = parse_qs(r.request.post_data)
        assert form["csrf"] == ["fixture"]
        op = form["op"][0]
        if op == "list":
            r.fulfill(json=library)
        elif op == "get":
            r.fulfill(json=library[0])
        elif op == "save":
            item = json.loads(form["item"][0])
            assert "id" not in item
            library.append(item)
            r.fulfill(json=item)
        else:
            raise AssertionError(op)
    elif path == "/firmware/status":
        r.fulfill(
            json=dict(
                Installed="1",
                Available="3",
                Eligible=["2", "3"],
                Reachable=True,
                UpdateAvailable=True,
                CanPrepare=True,
            )
        )
    elif path == "/controls/confirm":
        assert parse_qs(urlparse(r.request.url).query) == dict(
            area=["settings"], action=["prepare"], id=["2"]
        )
        r.fulfill(
            content_type="text/html",
            body="""<section aria-labelledby="confirm-heading"><form action="/controls/action" method="post"><input name="area" value="settings"><input name="action" value="prepare"><input name="ticket" value="receipt"><input name="id" value="2"><button>Confirm download</button></form></section>""",
        )
    else:
        r.abort()


with sync_playwright() as p:
    b = p.chromium.launch(
        **({"executable_path": sys.argv[1]} if len(sys.argv) > 1 else {})
    )
    a = b.new_page()
    a.set_default_timeout(4000)
    a.route("**/*", route)
    a.goto("https://fixture.invalid/")
    d = a.locator("dialog")

    def menu(name):
        a.locator("nav").get_by_role("button", name=name, exact=True).click()

    def click(name):
        d.get_by_role("button", name=name, exact=True).click()

    catalog = a.get_by_label("Catalog search")
    catalog.fill("Coding")
    tool = a.locator(".model-store-filter-row .pc-store-tool")
    tool.click()
    d.get_by_label("Filter models").wait_for()
    assert d.evaluate("el => !el.matches(':modal') && el.parentNode.matches('.model-store')")
    assert not catalog.is_visible()
    a.keyboard.press("Escape")
    assert catalog.is_visible() and catalog.input_value() == "Coding"
    assert tool.evaluate("el => document.activeElement === el")
    menu("Environments")
    d.get_by_label("Environment name").wait_for()
    assert d.evaluate("el => el.parentNode.matches('.workspace-content')")
    assert not catalog.is_visible()
    menu("Apps and agents")
    assert d.evaluate("el => el.matches(':modal')")

    d.get_by_text("Custom Docker · stopped · Persistent data · 2 backups").wait_for()
    d.get_by_text("Vendor Docker · 1 · running").wait_for()
    d.get_by_label("Filter apps").fill("workspace")
    assert not d.get_by_text("Example",exact=True).count()
    click("Close")
    menu("Pocket settings")
    click("Setup guide")
    d.get_by_text("Firmware 1 · Update available").wait_for()
    click("Preview diagnostics")
    with a.expect_download() as support:
        click("Save report")
    content = support.value.path().read_text()
    assert json.loads(content) == dict(format="pocket-support-v1", console="0.1.0-alpha.1",
        firmware="unknown",mode="standard",viewport="wide",updater="idle",modelStatus="available",
        incus="ready",mesh="running",hindsight="online")
    click("Back")
    click("Resources")
    d.get_by_text("NPU · 44 °C", exact=False).wait_for()
    d.get_by_text("1.00 GiB free",exact=False).wait_for()
    d.get_by_text("Decode · 13.50 tok/s").wait_for()
    assert "null W" not in d.inner_text()
    click("Back")
    click("Setup guide")
    click("Manage models")
    click("Profiles")
    d.get_by_label("Profile name").fill("Test")
    d.get_by_label("Coding · 50 units").check()
    click("Save profile")
    d.get_by_text("Choose models with known costs",exact=False).wait_for()
    d.get_by_label("Krea · 60 units").uncheck()
    click("Save profile")
    click("Review plan")
    d.get_by_text("Unload · Krea · k").wait_for()
    d.get_by_text("Load · Coding · c").wait_for()
    assert "/controls/action" not in requests
    click("Close")
    vault = a.locator("#pc-memory")
    assert vault.inner_text() == "Hindsight"
    vault.evaluate("el => el.setAttribute('aria-current', 'page')")
    frame = a.frame_locator("main #pc-bank iframe")
    frame.get_by_text("Pocket bank").wait_for()
    assert not d.is_visible()
    bank = a.locator("#pc-bank iframe").element_handle()
    menu("Environments")
    d.get_by_label("Environment name").wait_for()
    assert not bank.is_visible()
    a.keyboard.press("Escape")
    assert bank.is_visible() and vault.get_attribute("aria-current") == "page"
    vault.evaluate("el => el.removeAttribute('aria-current')")
    a.locator("#pc-bank").wait_for(state="detached")
    a.locator("#pc-comfy").click()
    d.get_by_text("Loaded: Krea", exact=True).wait_for()
    assert d.get_by_text("Krea starter ↗").get_attribute("href").endswith(":9444/?tiiny=krea")
    click("Stop")
    d.get_by_text("Confirm stop comfyui", exact=True).wait_for()
    click("Cancel")
    click("Close")
    zero = a.locator(".agent-store-grid button.agent-store-card#pc-zero")
    assert zero.locator(".agent-store-card-copy strong").inner_text() == "ZeroClaw"
    assert zero.locator(".agent-artwork img").evaluate("img => img.naturalWidth > 0")
    guests.extend([
        dict(name="studio", managed=True, status="Running", canInstall=True),
        dict(name="paused", managed=True, status="Stopped", canInstall=False),
        dict(name="private", managed=False, status="Running", canInstall=True),
        dict(name="busy", managed=True, status="Running", tools="installing", canInstall=True),
    ])
    zero.click()
    picker = d.get_by_label("Install in environment")
    picker.wait_for()
    assert picker.locator("option").all_text_contents() == ["Choose environment…", "studio"]
    assert d.get_by_role("button", name="Install CLI").is_disabled()
    picker.select_option("studio")
    click("Install CLI")
    d.get_by_text("studio", exact=True).wait_for()
    click("Cancel")
    click("Install Docker service")
    d.get_by_text("pocket-zeroclaw", exact=True).wait_for()
    click("Cancel")
    click("Manage environments")
    d.get_by_text("studio", exact=True).wait_for()
    assert "Install ZeroClaw" not in d.inner_text()
    click("Back")
    guests.clear()
    menu("Environments")
    d.get_by_text("New Debian environment", exact=True).wait_for()
    assert d.locator(".pc-limits select").evaluate_all("els=>els.map(e=>e.value)") == ["1", "2", "512"]
    preset=d.get_by_label("Workspace template")
    preset.select_option("Container development")
    assert d.locator(".pc-limits select").evaluate_all("els=>els.map(e=>e.value)") == ["4","8","2048"]
    preset.select_option("Minimal")
    d.get_by_label("Environment name").fill("development")
    for label, value in (("CPUs", "10"), ("RAM (GiB)", "20"), ("Tasks", "4096")):
        d.get_by_label(label, exact=True).select_option(value)
    dev = d.get_by_role("checkbox", name="Container development", exact=False)
    assert not dev.is_checked()
    dev.check()
    click("Create")
    d.get_by_text("Container development enabled", exact=False).wait_for()
    d.get_by_text("10 CPUs · 20 GiB · 4096 tasks", exact=False).wait_for()
    assert "/desktop/manage/apply" not in requests
    click("Back")
    menu("Backup & Restore")
    with a.expect_download() as dl:
        click("Export library")
    artifact = dl.value.path()
    assert json.loads(artifact.read_text())["items"] == library
    d.locator("input[type=file]").set_input_files(artifact)
    a.once("dialog", lambda dialog: dialog.accept())
    click("Import copies")
    d.get_by_text("Imported 1 items.").wait_for()
    assert library[1]["body"] == library[0]["body"]
    click("Close")
    menu("Firmware")
    click("Download 2")
    assert d.locator("[name=ticket]").input_value() == "receipt"
    click("Cancel")
    d.get_by_text("Download 3", exact=True).wait_for()
    assert "/controls/action" not in requests and "/firmware/check" not in requests
    click("Close")
    menu("Tailscale")
    click("Switch to Work")
    click("Cancel")
    click("Disconnect")
    click("Confirm disconnect")
    d.get_by_text("Confirm an independent way back", exact=False).wait_for()
    assert "/desktop/manage/review" not in requests
    click("Cancel")
    click("Sign in to Tailscale")
    click("Cancel")
    d.locator("summary").click()
    d.get_by_label("Custom server URL").fill("https://mesh.example.org:8443/")
    click("Use custom server")
    d.get_by_role("checkbox").check()
    click("Confirm use custom server")
    assert d.get_by_role("link").get_attribute("href") == "https://mesh.example.org:8443/register/test"
    memory.update(origin="https://other.invalid:9443")
    a.reload()
    a.locator("#pc-memory").evaluate("el => el.setAttribute('aria-current', 'page')")
    a.get_by_label("Search memories").wait_for()
    assert not a.locator("#pc-bank iframe").count()
    memory.update(online=False)
    a.get_by_role("button", name="Refresh", exact=True).click()
    a.get_by_text("Hindsight is offline.", exact=False).wait_for()
    memory.update(enabled=False)
    a.get_by_role("button", name="Refresh", exact=True).click()
    a.get_by_role("button", name="Vault", exact=True).wait_for()
    assert not a.locator("#pc-bank").count()
    guests.append(dict(name="studio", managed=True, status="Running", canInstall=True))
    zero.click()
    picker.select_option("studio")
    click("Install CLI")
    click("Confirm install zeroclaw cli")
    d.get_by_text("studio · ZeroClaw CLI installed", exact=True).wait_for()
    for label in ("Install Docker service", "Stop service", "Start service"):
        click(label)
        click("Confirm " + label.lower())
    d.get_by_role("button", name="Stop service").wait_for()
    assert container["state"] == "running"
    a.reload()
    menu("Pocket settings")
    click("Console access")
    d.locator("canvas.pc-access-qr").wait_for()
    assert d.get_by_label("Local network",exact=False).is_disabled()
    d.get_by_label("Tailscale or Headscale").check()
    click("Review changes")
    click("Confirm change console access")
    d.locator("canvas.pc-access-qr").wait_for()
    assert access["mode"]=="all"
    b.close()
    print("Browser memory workspace, library, firmware and network checks passed")
