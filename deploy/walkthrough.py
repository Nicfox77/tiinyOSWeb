"""Produce a single network-disabled HTML walkthrough from project-owned assets."""

import base64
from hashlib import sha256
from pathlib import Path
import sys

root = Path(__file__).resolve().parents[1]
static = root / "web/static"


def digest(content):
    return (
        "'sha256-" + base64.b64encode(sha256(content.encode()).digest()).decode() + "'"
    )


license_path = root / "LICENSE"
if not license_path.is_file():
    license_path = root / "release/public/LICENSE"
license_text = license_path.read_text()
style = (static / "css/desktop.css").read_text() + (
    root / "deploy/walkthrough.css"
).read_text()
code = (static / "js/desktop-manage.js").read_text() + (
    root / "deploy/walkthrough.js"
).read_text()
assert "</script" not in code.lower() and "</style" not in style.lower()
policy = f"default-src 'none'; base-uri 'none'; form-action 'none'; script-src {digest(code)}; style-src {digest(style)}"
html = f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="{policy}">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>tiinyOSWeb · Offline walkthrough</title>
<style>{style}</style></head><body>
<main id="tour">
<div class="top"><strong>tiinyOSWeb</strong><span>Offline · Sample data</span></div>
<h1>Explore the Pocket</h1>
<p>Try the browser controls for a standalone AI workspace. This interactive tour uses fictional readings and keeps changes in this tab until you reload.</p>
<nav aria-label="Try a feature"></nav>
<footer>Independent project · Early access · No device connection</footer>
<details><summary>License</summary><p>Copyright 2026 tiinyOSWeb contributors</p><div>{license_text}</div></details>
</main>
<dialog id="pocket-service" aria-labelledby="title"><header><h2 id="title"></h2><button id="close">Close</button></header><p role="status"></p></dialog>
<script>{code}</script></body></html>"""
with Path(sys.argv[1]).open("x") as out:
    out.write(html)
