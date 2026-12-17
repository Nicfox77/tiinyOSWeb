"""Run with unshare -Urn and loopback up. No route to hardware is allowed."""

import argparse
import http.client
from http.server import ThreadingHTTPServer, BaseHTTPRequestHandler
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import subprocess
import tempfile
import threading
import time
from unittest.mock import patch
from urllib.parse import urlencode

import preview

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("emulator", type=Path)
parser.add_argument("bundle", type=Path)
parser.add_argument("--chrome")
args = parser.parse_args()
if (
    not {name for _, name in socket.if_nameindex()}
    <= {"lo", "gre0", "gretap0", "erspan0"}
    or len(Path("/proc/net/route").read_text().splitlines()) > 1
):
    raise SystemExit("Require a separate loopback-only network namespace")
os.umask(0o077)
key = secrets.token_hex(32)
password = secrets.token_hex(20)
version = "0.1.62"
pending = False
complete = True
requests = []


class Device(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        requests.append(("POST", self.path))
        self.send_error(405)

    def do_GET(self):
        requests.append(("GET", self.path))
        identity = dict(
            device_model_name="Tiiny Pocket",
            sku_number="test",
            dnpu="test",
            storage="test",
            device_model_version="R31",
        )
        data = {
            "/api/v1/sys/device_info": identity,
            "/api/v2/device": dict(
                data=dict(
                    versions=dict(current=version),
                    admission=dict(status="ready"),
                    execution_gate=dict(status="open"),
                    activity=dict(status="idle"),
                    reboot_pending=pending,
                )
            ),
            "/api/v2/versions": dict(
                data=dict(
                    current_version=version,
                    latest=version,
                    version_selection=dict(target_versions=[]),
                )
            ),
            "/api/v2/jobs/current": dict(data=None),
            "/api/v1/models/": dict(object="list", data=[]),
            "/api/services": [],
            "/api/services/resource-usage": [],
            "/api/v1/sys/status": dict(
                memory=dict(total_bytes=1024, used_bytes=256),
                disk=dict(total_bytes=1024, used_bytes=32),
            ),
            "/api/v1/models/running": dict(running=[], instances=dict(running=[])),
        }
        if self.path not in data or not complete and self.path == "/api/services":
            self.send_error(404)
            return
        if (
            self.path != "/api/v1/sys/device_info"
            and self.headers.get("Authorization") != "Bearer " + key
        ):
            self.send_error(401)
            return
        body = json.dumps(data[self.path]).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def call(path, form=None, cookie=""):
    conn = http.client.HTTPConnection("127.0.0.1", 18431, timeout=10)
    headers = {
        "Cookie": cookie,
        "Origin": "http://127.0.0.1:18431",
        "Content-Type": "application/x-www-form-urlencoded",
    }
    conn.request("POST" if form else "GET", path, urlencode(form or {}), headers)
    res = conn.getresponse()
    cookies = [
        v.split(";")[0] for k, v in res.getheaders() if k.lower() == "set-cookie"
    ]
    data = res.read().decode()
    conn.close()
    assert key not in data and password not in data
    return res.status, cookies, data


def verify(manage=False):
    for _ in range(80):
        try:
            if call("/healthz")[0] == 200:
                break
        except OSError:
            time.sleep(0.1)
    assert call("/desktop/models")[0] == 303
    status, cookies, body = call("/login")
    assert status == 200
    csrf = re.search('name="csrf" value="([^"]+)"', body)[1]
    status, cookies, _ = call(
        "/login", {"csrf": csrf, "password": password}, cookies[0]
    )
    assert status == 303
    session = next(c for c in cookies if c.startswith("pc-session="))
    if (args.bundle / "renderer").is_dir():
        status, _, body = call("/desktop/", cookie=session)
        assert status == 200 and ("pocket-observe" in body) != manage
        csrf = re.search('name="csrf" content="([^"]+)"', body)[1]
        assert call("/desktop/desktop.js", cookie=session)[0] == 200
        assert call("/desktop/models", cookie=session)[0] == 200
        if manage:
            for op, policy in [("service-start", "enabled"), ("service-stop", "disabled")]:
                form = dict(csrf=csrf, op=op, id="residency", option="")
                status, _, data = call("/desktop/manage/review", form, session)
                assert status == 200, (status, data[:100])
                form["ticket"] = json.loads(data)["ticket"]
                assert call("/desktop/manage/apply", form, session)[0] == 200
                assert call("/desktop/manage/apply", form, session)[0] == 403
                data = json.loads(call("/desktop/manage/services", cookie=session)[2])
                assert data["standalone"] and data["units"]["Model residency"]["policy"] == policy
            print("Authenticated management, restore toggle and replay refusal passed")
            return
        data = json.loads(call("/desktop/resources", cookie=session)[2])
        assert data["passive"] and data["ram"] == 25 and "npu" not in data
    else:
        status, _, body = call("/models", cookie=session)
        assert status == 200 and "Read-only preview" in body, (
            status,
            len(body),
            requests[-15:],
        )
        csrf = re.search('name="csrf" value="([^"]+)"', body)[1]
    status, _, data = call("/controls/action", {"csrf": csrf}, session)
    assert status == 403 and "Observation mode" in data
    assert call("/logout", {"csrf": csrf}, session)[0] == 303
    assert call("/models", cookie=session)[0] == 303


def chrome_check():
    try:
        from patchright.sync_api import sync_playwright
    except ImportError:
        from playwright.sync_api import sync_playwright
    base = "http://127.0.0.1:18431"
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(executable_path=args.chrome)
        page = browser.new_page()
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)[:90]))
        page.set_default_timeout(8500)
        page.goto(base + "/login")
        page.locator("input[name=password]").fill(password)
        page.locator("button[type=submit]").click()
        page.wait_for_url(base + "/**")
        page.wait_for_function("() => location.pathname !== '/login'")
        if (args.bundle / "renderer").is_dir():
            page.goto(base + "/desktop/")
            for width in (360, 1280):
                page.set_viewport_size(dict(width=width, height=850))
                page.locator("#pc-observe").click()
                dialog = page.locator("#pocket-service")
                dialog.get_by_text("Set up this Pocket", exact=True).wait_for()
                dialog.get_by_role("button", name="Preview diagnostics").click()
                report = json.loads(dialog.locator("pre").inner_text())
                assert (
                    report["mode"] == "observation" and report["firmware"] == "0.1.62"
                ), report
                assert dialog.evaluate("d=>d.scrollWidth<=d.clientWidth+1")
                dialog.get_by_role("button", name="Back", exact=True).click()
                dialog.get_by_role("button", name="Resources", exact=True).click()
                dialog.get_by_text("25.0%", exact=True).wait_for()
                dialog.get_by_role("button", name="Close", exact=True).click()
        else:
            page.goto(base + "/models")
            page.get_by_text(
                "Read-only preview · Device changes are disabled."
            ).wait_for()
        assert not errors, errors
        browser.close()
        print("Chromium login and preview checks passed")


run = subprocess.run


def emulate(cmd, **kwargs):
    command = [str(args.emulator), *cmd]
    if "-addr" not in cmd:
        return run(command, **kwargs)
    with subprocess.Popen(command, stdout=subprocess.DEVNULL) as server:
        try:
            verify("-standalone" in cmd)
            if args.chrome and "-standalone" not in cmd:
                with patch.object(subprocess, "run", run):
                    chrome_check()
        finally:
            server.send_signal(signal.SIGTERM)
            server.wait(timeout=10)
        assert server.returncode == 0


with ThreadingHTTPServer(
    ("127.0.0.1", 60000), Device
) as device, tempfile.TemporaryDirectory() as tmp:
    threading.Thread(target=device.serve_forever, daemon=True).start()
    for version, pending, token, complete in [
        ("0.1.61", False, key, True),
        ("0.1.62", True, key, True),
        ("0.1.62", False, key, False),
        ("0.1.62", False, "invalid", True),
    ]:
        r = run(
            [str(args.emulator), str(args.bundle / preview.BINARY), "-preview-check"],
            input=token.encode(),
            capture_output=True,
            timeout=30,
        )
        assert r.returncode == 1 and token.encode() not in r.stdout + r.stderr
    home = Path(tmp)
    with patch.object(subprocess, "run", side_effect=emulate), patch.object(
        preview,
        "credential",
        side_effect=[key.encode(), password.encode(), password.encode()],
    ):
        preview.install(home, args.bundle, preview.fingerprint(args.bundle))
        preview.operate(home, "run")
        with patch.object(preview, "supervisor") as system:
            if (args.bundle / "renderer").is_dir():
                preview.operate(home, "run", manage=True)
                system.assert_called_once_with("prepare", home)
            preview.operate(home, "uninstall")
            if (args.bundle / "renderer").is_dir():
                system.assert_called_with("remove", home)
    device.shutdown()
assert requests and all(
    method == "GET" and "/npu/" not in path for method, path in requests
)
print(
    "ARM64 simulated startup, refusals, login, observation, logout and retirement passed"
)
