"""Run on the Pocket over SSH. Keep binary transport separate from interactive prompts."""

import base64
import zlib
import hashlib
import io
import os
from pathlib import Path
import platform
import shutil
import stat
import subprocess
import sys
import tempfile
import zipfile


def check_owner(base, allow_create=False):
    if (
        os.getuid() == 0
        or platform.machine() != "aarch64"
        or platform.system() != "Linux"
        or not os.path.ismount("/data")
        or Path("/data") not in base.parents
        or base.parts[2] in ("backend", "docker")
        or base.resolve() != base
    ):
        sys.exit("Use an unlocked ARM64 Pocket and a non-root owner SSH login.")
    if allow_create and not os.path.lexists(base):
        if (
            base.parent != Path("/data")
            or not os.access(base.parent, os.W_OK | os.X_OK)
        ):
            sys.exit("Choose a new writable folder directly under /data.")
        return False
    if (
        base.stat().st_dev != os.stat("/data").st_dev
        or not base.is_dir()
        or base.stat().st_uid != os.getuid()
        or stat.S_IMODE(base.stat().st_mode) != 0o700
    ):
        sys.exit(
            "Use an unlocked ARM64 Pocket and an owner-only directory under /data (0700)."
        )

    return True


def stage(action, directory, token, checksum, bundle_id):
    os.umask(0o077)
    mode = "ssh"
    if action.startswith(("enable-", "integrate-")):
        action, mode = action.split("-", 1)
    base = Path(directory)
    if sys.version_info < (3, 10):
        sys.exit("Pocket setup requires Python 3.10 or newer.")
    exists = check_owner(base, action in ("check", "receive"))
    if action == "check":
        # Use the same passive checks as the on-device installer, without a transfer.
        context = {"__file__": "preview.py", "__name__": "preflight"}
        exec(zlib.decompress(base64.b64decode(token)), context)
        try:
            context["host_check"](base, creating=not exists)
            if os.path.lexists(base / "console"):
                context["private_dir"](base / "console")
        except (ValueError, OSError) as exc:
            sys.exit("Pocket check failed. " + str(exc))
        storage = base if exists else base.parent
        if not os.access(storage, os.W_OK | os.X_OK) or shutil.disk_usage(
            storage
        ).free < (1 << 30) + (128 << 20):
            sys.exit("Setup requires a writable owner directory and 1152 MiB free.")
        print(
            "Host checks passed. Install will verify the management API and idle firmware 0.1.62."
        )
        return
    if not exists:
        base.mkdir(mode=0o700)
        check_owner(base)
    os.chdir(base)
    if action in ("receive", "install"):
        transfer = Path(".setup-" + token)
    if action == "receive":
        if shutil.disk_usage(".").free < (1 << 30) + (128 << 20):
            sys.exit("Keep at least 1 GiB free plus 128 MiB for setup.")
        data = sys.stdin.buffer.read(64 << 20)
        if hashlib.sha256(data).hexdigest() != checksum:
            sys.exit("Transfer verification failed.")
        with transfer.open("xb") as out:
            out.write(data)
        return
    with tempfile.TemporaryDirectory(dir=base) as tmp:
        if action == "install":
            data = transfer.read_bytes()
            transfer.unlink()
            if hashlib.sha256(data).hexdigest() != checksum:
                sys.exit("Staged package changed.")
            with zipfile.ZipFile(io.BytesIO(data)) as archive:
                archive.extractall(tmp)
        else:
            (Path(tmp) / "preview.py").write_bytes(
                zlib.decompress(base64.b64decode(token))
            )
        home = base / "console"
        if action == "install":
            home.mkdir(mode=0o700, exist_ok=True)
        cmd = [sys.executable, "-I", str(Path(tmp) / "preview.py"), action, str(home)]
        if action in ("enable", "integrate"):
            cmd.extend([bundle_id, mode])
        if action == "manage":
            cmd[3] = "run"
            cmd.append("--manage")
        if action == "install":
            cmd.extend([str(Path(tmp) / "bundle"), bundle_id])
        sys.exit(subprocess.call(cmd))


if __name__ == "__main__":
    try:
        stage(*sys.argv[1:])
    except OSError as exc:
        sys.exit("Check the owner directory and available space. " + str(exc))
