"""Build self-contained SSH preview launchers from a reviewed ARM64 console."""

import argparse
import base64
import zlib
import hashlib
from pathlib import Path
import shutil
import subprocess
import tempfile
import zipfile
import os
import sys

root = Path(__file__).resolve().parent
sys.path.insert(0, str(root))
import preview

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("output", type=Path)
args = parser.parse_args()
os.umask(0o077)
args.output.mkdir(mode=0o700)
with tempfile.TemporaryDirectory() as work:
    work = Path(work)
    bundle = work / "bundle"
    bundle_id = preview.package(args.binary, bundle)
    subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
                    "-o", str(bundle / "gateway"), "./cmd/pocket-console-gateway"],
                   cwd=root.parent, check=True,
                   env=dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0"))
    shutil.copyfile(root / "pocket-host.py", bundle / "host.py")
    bundle_id = preview.fingerprint(bundle)
    shutil.copyfile(root / "preview.py", work / "preview.py")
    payload = work / "payload.zip"
    with zipfile.ZipFile(payload, "x") as archive:
        for path in [work / "preview.py", *sorted(bundle.rglob("*"))]:
            if path.is_file():
                entry = zipfile.ZipInfo(path.relative_to(work).as_posix())
                archive.writestr(
                    entry, path.read_bytes(), compress_type=zipfile.ZIP_DEFLATED
                )
    helper = base64.b64encode(
        zlib.compress((work / "preview.py").read_bytes().replace(
            b"BOOT_CODE = None", b"BOOT_CODE = " + repr((root / "boot.py").read_text()).encode()
        ))
    ).decode()
    sha = hashlib.sha256(payload.read_bytes()).hexdigest()
    subprocess.run(
        [sys.executable, "-I", str(root / "walkthrough.py"), str(work / "tour.html")],
        check=True,
    )
    for name in ("main.go", "enroll.go", "stage.py", "wizard.go", "wizard.html"):
        shutil.copyfile(root / "setup" / name, work / name)
    (work / "embedded.go").write_text(
        'package main\nimport _ "embed"\n//go:embed payload.zip\nvar release []byte\n//go:embed tour.html\nvar walkthrough []byte\n'
        f'func init() {{payload=release;tour=walkthrough;checksum="{sha}";bundleID="{bundle_id}";helper="{helper}"}}\n'
    )
    for system in ("linux", "darwin", "windows"):
        for arch in ("amd64", "arm64"):
            name = f"tiinyOSWeb-setup-{system}-{arch}" + (
                ".exe" if system == "windows" else ""
            )
            output = args.output.resolve() / name
            subprocess.run(
                [
                    "go",
                    "build",
                    "-trimpath",
                    "-buildvcs=false",
                    "-ldflags=-s -w",
                    "-o",
                    str(output),
                    "main.go",
                    "embedded.go",
                    "enroll.go",
                    "wizard.go",
                ],
                cwd=work,
                check=True,
                env=dict(
                    os.environ,
                    GOOS=system,
                    GOARCH=arch,
                    CGO_ENABLED="0",
                    GOTOOLCHAIN="local",
                    GOPROXY="off",
                ),
            )
            print(hashlib.sha256(output.read_bytes()).hexdigest(), name, flush=True)
