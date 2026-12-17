"""Build and manage an isolated owner-run preview. Management provisions a non-root restore timer over sudo."""

import argparse
import fcntl
import getpass
import hashlib
import http.client
import io
import zipfile
import json
import os
from pathlib import Path
import platform
import re
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
import time

ASSETS = "508fbd223bf85a96849b7f6b495bbdf3d3dab0ac931f24ed3a7e5ca135a7f1ab"
BUNDLED = Path(__file__).with_name("assets") / "tiinyos-1.1.1.zip"
BUNDLED_SHA = "bf6c048e2d90641e928985018255837161e620976d63491e805f216f018b2a4c"
ADDRESS = "127.0.0.1:18431"
HEX = re.compile("[0-9a-f]{64}")
BINARY = "pocket-console"
PRIVATE = "private"
RENDERER = "tiinyos-1.1.1"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def digest(file):
    require(
        stat.S_ISREG(file.lstat().st_mode) and file.stat().st_size < 128 << 20,
        "Unexpected release file",
    )
    return hashlib.sha256(file.read_bytes()).hexdigest()


def fingerprint(directory):
    tree = hashlib.sha256()
    total = 0
    require(
        not directory.is_symlink() and directory.is_dir(), "Invalid release directory"
    )
    for path in sorted(directory.rglob("*")):
        require(not path.is_symlink(), "Links are forbidden in releases")
        name = path.relative_to(directory).as_posix()
        if path.is_dir():
            require(
                name in ("renderer", "renderer/assets"), "Unrecognized release folder"
            )
            continue
        require(
            name in (BINARY, "gateway", "host.py", "restore.py", "renderer/index.html", "renderer/desktop.js")
            or name.startswith("renderer/assets/"),
            "Unrecognized release file",
        )
        tree.update(name.encode() + b"\0" + bytes.fromhex(digest(path)))
        total += path.stat().st_size
        require(total <= 192 << 20, "Oversized release")
    require((directory / BINARY).is_file(), "Missing binary")
    return tree.hexdigest()


def prepare_renderer(app, target):
    renderer = app / "dist/renderer"
    target.mkdir(mode=0o700)
    subprocess.run(
        [
            sys.executable,
            "-I",
            str(Path(__file__).with_name("prepare-desktop.py")),
            str(app),
            str(target / "desktop.js"),
        ],
        check=True,
    )
    shutil.copyfile(renderer / "index.html", target / "index.html")
    assets = target / "assets"
    assets.mkdir(mode=0o700)
    tree = hashlib.sha256()
    for path in sorted((renderer / "assets").iterdir()):
        require(stat.S_ISREG(path.lstat().st_mode), "Unexpected asset")
        dest = assets / path.name
        shutil.copyfile(path, dest)
        tree.update(path.name.encode() + b"\0" + bytes.fromhex(digest(dest)))
    require(tree.hexdigest() == ASSETS, "Unexpected renderer assets")


def bundled_renderer(target):
    require(
        BUNDLED.is_file(),
        "Missing TiinyOS archive. Use the bundled edition or --core-only",
    )
    data = BUNDLED.read_bytes()
    require(hashlib.sha256(data).hexdigest() == BUNDLED_SHA, "TiinyOS archive mismatch")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        target.mkdir(mode=0o700)
        (target / "assets").mkdir(mode=0o700)
        for entry in archive.infolist():
            name = entry.filename
            require(
                name in ("index.html", "desktop.js")
                or re.fullmatch(r"assets/[a-zA-Z0-9_-][a-zA-Z0-9._-]*", name),
                "Unexpected TiinyOS asset",
            )
            with (target / name).open("xb") as dest:
                dest.write(archive.read(entry))


def verify_build(info):
    lines = info.splitlines()
    version = re.search(r": go1\.(\d+)\.(\d+)$", lines[0]) if lines else None
    require(
        version and (int(version[1]), int(version[2])) >= (27, 5),
        "Build with Go 1.27.5 or a newer patched release",
    )
    required = {
        "path\tpocket-console/cmd/pocket-console",
        "build\tCGO_ENABLED=0",
        "build\tGOARCH=arm64",
        "build\tGOOS=linux",
        "build\t-trimpath=true",
    }
    require(
        required.issubset({line.strip() for line in lines}),
        "Wrong program or build settings",
    )


def package(binary, output, app=None, core_only=False):
    require(not os.path.lexists(output), "Choose a new private output directory")
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        root = Path(tmp) / "bundle"
        root.mkdir(mode=0o700)
        shutil.copyfile(binary, root / BINARY)
        (root / BINARY).chmod(0o700)
        with (root / BINARY).open("rb") as f:
            elf = f.read(20)
        require(
            elf[:6] == b"\x7fELF\x02\x01" and elf[18:20] == b"\xb7\0",
            "Expected ARM64 Linux ELF",
        )
        info = subprocess.check_output(
            ["go", "version", "-m", str(root / BINARY)],
            text=True,
            timeout=12,
            env=dict(os.environ, GOTOOLCHAIN="local", GOPROXY="off"),
        )
        verify_build(info)
        shutil.copyfile(Path(__file__).with_name("residency") / "pocket-model-residency.py", root / "restore.py")
        if app:
            prepare_renderer(app, root / "renderer")
        elif not core_only:
            bundled_renderer(root / "renderer")
        result = fingerprint(root)
        root.rename(output)
        return result


def private_dir(path):
    st = path.lstat()
    require(
        path.is_absolute()
        and path.resolve() == path
        and stat.S_ISDIR(st.st_mode)
        and st.st_uid == os.getuid()
        and stat.S_IMODE(st.st_mode) == 0o700,
        "Use a real, owner-only directory with mode 0700",
    )


# Executed from the verified launcher over the owner terminal. No root process
# imports code from /data. The scheduled worker always runs as the SSH user.
SUPERVISOR = r"""
import os, re, subprocess, sys
from pathlib import Path

action, home = sys.argv[1:]
uid = int(os.environ["SUDO_UID"])
if uid <= 0 or not re.fullmatch(r"/data(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)+/console", home):
    sys.exit("Invalid management location or user")
base = Path("/etc/systemd/system")
name = "tiinyos-web-residency"
private = home + "/preview/private"
units = {
    name + ".service": f'''[Unit]
Description=TiinyOS Web model restore after unlock
ConditionPathIsMountPoint=/data
ConditionPathExists={private}/model-control/enabled
ConditionPathExists=!/data/backend/pocket-model-control
ConditionPathExists=!/data/backend/pocket-console

[Service]
Type=oneshot
User={uid}
ExecStart=/usr/bin/python3 -I -B {private}/restore.py --standalone
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths={private}/model-control
RestrictAddressFamilies=AF_INET AF_UNIX
UMask=0077
TimeoutStartSec=10min
''',
    name + ".timer": f'''[Unit]
Description=TiinyOS Web model checks for {uid} at {home}

[Timer]
OnBootSec=45s
OnUnitInactiveSec=10s
AccuracySec=1s

[Install]
WantedBy=timers.target
'''
}
def system(*args):
    subprocess.run(["/usr/bin/systemctl", *args], check=True, timeout=30)

if action != "remove":
    for path in ("/data/backend/pocket-model-control", "/data/backend/pocket-console",
                 "/etc/systemd/system/pocket-model-residency.timer"):
        try:
            os.lstat(path)
        except FileNotFoundError:
            continue
        sys.exit("A native controller or restore timer is installed. Use read-only mode.")
if action == "inspect":
    sys.exit(0)
for filename, text in units.items():
    path = base / filename
    if os.path.lexists(path) and (path.is_symlink() or not path.is_file() or path.read_text() != text):
        sys.exit("Another installation owns the restore service. No changes made.")
timer = name + ".timer"
if action == "prepare":
    for filename, text in units.items():
        path = base / filename
        if not path.exists():
            with path.open("x") as f:
                f.write(text)
                os.fchmod(f.fileno(), 0o644)
    system("daemon-reload")
    system("enable", "--now", timer)
    system("is-active", "--quiet", timer)
elif action == "remove":
    if (base / timer).exists():
        system("disable", "--now", timer)
    # Never kill an in-flight model start.
    if (base / (name + ".service")).exists():
        state = subprocess.check_output(["/usr/bin/systemctl", "show", name + ".service",
            "-p", "ActiveState", "--value"], text=True, timeout=10).strip()
        if state not in ("inactive", "failed"):
            sys.exit("Restore is still finishing. Retry uninstall when idle.")
    for filename in units:
        (base / filename).unlink(missing_ok=True)
    system("daemon-reload")
else:
    sys.exit("Unknown setup action")
"""


def supervisor(action, home):
    print("Owner sudo required for restore service and controller checks.", flush=True)
    subprocess.run(
        ["/usr/bin/sudo", "--", "/usr/bin/python3", "-I", "-c", SUPERVISOR, action, str(home)],
        check=True,
    )


def prepare_management(home, release, private):
    worker = release / "restore.py"
    require(worker.is_file(), "Update the preview before opening management")
    control = private / "model-control"
    control.mkdir(mode=0o700, exist_ok=True)
    private_dir(control)
    (control / "device.lock").touch(mode=0o600, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=private, delete=False) as f:
        f.write(worker.read_bytes())
    os.replace(f.name, private / "restore.py")
    supervisor("prepare", home)


def host_check(home, *, manage=False, retiring=False, creating=False, owner_check=False):
    require(
        os.geteuid() != 0
        and platform.system() == "Linux"
        and platform.machine() == "aarch64",
        "Requires a non-root owner session on the ARM64 Pocket",
    )
    storage = home.parent if creating else home
    require(
        os.path.ismount("/data")
        and Path("/data") in home.parents
        and storage.stat().st_dev == os.stat("/data").st_dev,
        "Unlock encrypted storage first",
    )
    require(
        not any(
            base in home.parents or base == home
            for base in (Path("/data/backend"), Path("/data/docker"))
        ),
        "Use a dedicated owner folder outside the service directories",
    )
    # Retirement only moves the verified installation inside its locked home.
    if retiring:
        return
    if manage:
        # The owner SSH account often cannot traverse /data/backend. Never
        # infer that management is safe when this inventory is unavailable.
        for name in ("pocket-console", "pocket-model-control"):
            try:
                (Path("/data/backend") / name).lstat()
            except FileNotFoundError:
                continue
            except PermissionError:
                if owner_check:
                    supervisor("inspect", home)
                    break
                raise ValueError(
                    "Cannot verify existing controllers. Use read-only mode."
                ) from None
            raise ValueError("Existing console or shared model control detected")
    require(shutil.disk_usage(storage).free >= 1 << 30, "Keep at least 1 GiB free")
    # Standalone observation owns only 18431. The native UI can stay on 8431.
    for port in (8431, 18431) if manage else (18431,):
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                sock.bind(("127.0.0.1", port))
            except OSError as exc:
                raise ValueError(
                    f"Pocket port {port} unavailable. Stop the previous session first."
                ) from exc


BOOT_CODE = None  # The launcher embeds the reviewed supervisor here.


def boot(action, home, release=None, access="ssh"):
    require(BOOT_CODE, "Use the setup launcher to manage boot services")
    files = []
    if release:
        files.append((release / "gateway").read_bytes())
        if action == "integrate":
            files.append((release / "host.py").read_bytes())
    digests = [hashlib.sha256(f).hexdigest() for f in files]
    subprocess.run(
        ["/usr/bin/sudo", "--", "/usr/bin/python3", "-I", "-c", BOOT_CODE,
         action, str(home), release.name if release else "-", *(digests + ["-"] * (2-len(files))), access],
        input=b"".join(len(f).to_bytes(4, "big") + f for f in files), check=True,
    )


def local_pair():
    # Authentication stays on the Pocket. Never send credentials over redirects.
    def post(host, path, payload, device=""):
        c = http.client.HTTPConnection("127.0.0.1", 6666, timeout=30)
        try:
            headers = {"Host": host, "Content-Type": "application/json"}
            if device:
                headers["x-device-id"] = device
            c.request("POST", path, json.dumps(payload), headers)
            r = c.getresponse()
            require(r.status == 200, "Device authentication refused")
            return json.loads(r.read(65536))
        finally:
            c.close()
    state = post("auth.api.tiiny.local", "/api/v1/connect", {})
    device = state.get("device_id")
    require(device and state.get("data_state") == "unlocked", "Unlock the Pocket first")
    password = credential("Pocket storage password for local pairing: ").decode()
    key = post("auth.api.tiiny", "/api/v1/account/auth",
               {"password": password, "device_id": device}, device).get("auth_key")
    require(isinstance(key, str) and key.strip(), "Management key unavailable")
    return key.encode()


def credential(prompt):
    require(sys.stdin.isatty(), "Use an interactive owner terminal")
    value = getpass.getpass(prompt)
    require(
        value and value.strip() == value and "\n" not in value and "\r" not in value,
        "Invalid input",
    )
    return value.encode()


def check(binary, key):
    subprocess.run([str(binary), "-preview-check"], check=True, input=key, timeout=32)


def read_state(root):
    private_dir(root)
    path = root / "selection.json"
    require(stat.S_ISREG(path.lstat().st_mode), "Invalid selection")
    state = json.loads(path.read_text())
    require(
        set(state) == {"current", "previous"}
        and HEX.fullmatch(state["current"])
        and (state["previous"] is None or HEX.fullmatch(state["previous"])),
        "Invalid selection",
    )
    for sha in filter(None, state.values()):
        require(fingerprint(root / sha) == sha, "Installed release changed")
    private_dir(root / PRIVATE)
    return state


def select(root, current, previous):
    with tempfile.NamedTemporaryFile(dir=root, mode="w", delete=False) as f:
        json.dump(dict(current=current, previous=previous), f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, root / "selection.json")


def key_for(root):
    p = root / PRIVATE / "device-key"
    st = p.lstat()
    require(
        stat.S_ISREG(st.st_mode)
        and st.st_uid == os.getuid()
        and not st.st_mode & 0o077,
        "Invalid device credential permissions",
    )
    return p.read_bytes()


def install(home, bundle, expected, dry=False):
    require(
        expected and HEX.fullmatch(expected) and fingerprint(bundle) == expected,
        "Bundle digest mismatch. Compare with the build machine",
    )
    root = home / "preview"
    existing = os.path.lexists(root)
    state = read_state(root) if existing else None
    if state:
        require(state["current"] != expected, "Already selected")
    else:
        for prior in home.iterdir():
            require(re.fullmatch(r"retired-[0-9]+", prior.name), "Use a new empty home")
            private_dir(prior)
    with tempfile.TemporaryDirectory(dir=home) as tmp:
        stage = Path(tmp) / "preview"
        stage.mkdir(mode=0o700)
        dest = stage / expected
        shutil.copytree(bundle, dest, symlinks=True)
        require(fingerprint(dest) == expected, "Release changed during staging")
        binary = dest / BINARY
        binary.chmod(0o700)
        key = key_for(root) if existing else credential("Pocket management API key: ")
        if not existing and key == b"pair":
            key = local_pair()
        check(binary, key)
        if dry:
            return
        if existing:
            if os.path.lexists(root / expected):
                require(
                    fingerprint(root / expected) == expected, "Existing release changed"
                )
            else:
                dest.rename(root / expected)
            select(root, expected, state["current"])
        else:
            private = stage / PRIVATE
            private.mkdir(mode=0o700)
            password = credential("New console password (16+ characters): ")
            require(
                password != key
                and 16 <= len(password) <= 1024
                and password == credential("Repeat password: "),
                "Check the new password",
            )
            subprocess.run(
                [str(binary), "-provision-admin", str(private / "admin.json")],
                input=password,
                stdout=subprocess.DEVNULL,
                check=True,
                timeout=20,
            )
            with (private / "device-key").open("xb") as f:
                os.fchmod(f.fileno(), 0o600)
                f.write(key)
            select(stage, expected, None)
            stage.rename(root)


def operate(home, action, manage=False, expected=None, access="ssh"):
    root = home / "preview"
    state = read_state(root)
    if manage:
        require(
            not any(home.glob("retired-*")),
            "Review retired operation records before using management",
        )
    marker = root / PRIVATE / "boot-enabled"
    if action in ("disable", "uninstall") and marker.exists():
        boot("disable", home)
        marker.unlink()
    if action == "disable":
        return
    if action == "uninstall":
        if (root / PRIVATE / "restore.py").exists():
            supervisor("remove", home)
        backup = home / ("retired-" + str(time.time_ns()))
        root.rename(backup)
        print(
            "Retired. Private credentials, releases and operation records retained in",
            backup.name,
        )
        return
    sha = state["previous" if action == "rollback" else "current"]
    require(sha, "No previous release")
    release = root / sha
    if action in ("enable", "integrate"):
        require(sha == expected, "Use the launcher matching this installation")
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            sock.bind(("127.0.0.1", 18430))
    binary = release / BINARY
    check(binary, key_for(root))
    if action == "rollback":
        select(root, sha, state["current"])
        return
    private = root / PRIVATE
    print(
        "Open http://" + ADDRESS + " through owner SSH. Stop with Ctrl+C.", flush=True
    )
    # Place a private renderer beside private records without duplicating user data.
    # The console resolves its workspace from the renderer's parent.
    renderer = private / RENDERER
    if os.path.lexists(renderer):
        require(
            renderer.is_symlink()
            and renderer.readlink()
            in [
                Path("..") / p.name / "renderer"
                for p in root.iterdir()
                if HEX.fullmatch(p.name)
            ],
            "Unrecognized renderer path",
        )
        renderer.unlink()
    if (release / "renderer").is_dir():
        renderer.symlink_to(Path("..") / sha / "renderer")
    if manage:
        prepare_management(home, release, private)
    if action in ("enable", "integrate"):
        marker.touch(mode=0o600, exist_ok=False)
        boot(action, home, release, access)
        print("Boot services enabled. Use Connect to open the unlock gateway.")
        return
    print("Management enabled" if manage else "Read-only preview", flush=True)
    subprocess.run(
        [
            str(binary),
            *(["-standalone"] if manage else ["-observe"]),
            "-addr",
            ADDRESS,
            "-admin-file",
            str(private / "admin.json"),
            "-device-key-file",
            str(private / "device-key"),
            "-model-store-dir",
            str(renderer),
        ],
        check=True,
    )


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(required=True, dest="action")
    pkg = sub.add_parser("package")
    pkg.add_argument("binary", type=Path)
    pkg.add_argument("output", type=Path)
    ui = pkg.add_mutually_exclusive_group()
    ui.add_argument(
        "--core-only", action="store_true", help="Omit the bundled TiinyOS interface"
    )
    ui.add_argument(
        "--app", type=Path, help="Owner-supplied extracted macOS TiinyOS 1.1.1 app"
    )
    for action in ("preflight", "install", "run", "rollback", "uninstall", "enable", "integrate", "disable"):
        cmd = sub.add_parser(action)
        cmd.add_argument("home", type=Path)
        if action in ("enable", "integrate"):
            cmd.add_argument("expected")
            cmd.add_argument("access", nargs="?", default="ssh")
        if action == "run":
            cmd.add_argument(
                "--manage",
                action="store_true",
                help="Enable authenticated device changes for this session",
            )
        if action in ("preflight", "install"):
            cmd.add_argument("bundle", type=Path)
            cmd.add_argument("digest")
    args = parser.parse_args()
    if args.action == "package":
        print(package(args.binary, args.output, args.app, args.core_only))
        return
    if args.action in ("enable", "integrate"):
        args.manage = True
    private_dir(args.home)
    lock = os.open(args.home, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.action not in ("uninstall", "disable"):
            require(not (args.home / "preview" / PRIVATE / "boot-enabled").exists(),
                    "Disable boot services before foreground use or updates")
        host_check(
            args.home,
            manage=getattr(args, "manage", False),
            owner_check=True,
            retiring=args.action in ("uninstall", "disable"),
        )
        if args.action in ("preflight", "install"):
            install(args.home, args.bundle, args.digest, args.action == "preflight")
        else:
            operate(args.home, args.action, getattr(args, "manage", False), getattr(args, "expected", None), getattr(args,"access","ssh"))
    finally:
        os.close(lock)
    print(args.action, "complete")


if __name__ == "__main__":
    try:
        main()
    except (
        OSError,
        subprocess.SubprocessError,
        http.client.HTTPException,
        ValueError,
        TypeError,
        KeyError,
    ) as error:
        sys.exit(
            str(error)
            if type(error) is ValueError
            else "Stopped. Check device state, paths, ownership, space and ports."
        )
