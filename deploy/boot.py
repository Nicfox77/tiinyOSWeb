"""Fixed systemd installation actions. Invoked by setup over the owner sudo TTY."""
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import subprocess
import socket
import sys
import time

BASE = Path("/etc/systemd/system")
ROOT = Path("/var/lib/tiinyos-web")
PREFIX = "tiinyos-web-"


def system(*args):
    subprocess.run(["/usr/bin/systemctl", *args], check=True, timeout=50)


def definitions(uid, home, sha, hosts, access=None):
    private = home + "/preview/private"
    binary = home + "/preview/" + sha + "/pocket-console"
    common = """
NoNewPrivileges=yes
PrivateTmp=yes
ProtectHome=yes
UMask=0077
LimitCORE=0
Restart=on-failure
RestartSec=5
"""
    units = {
        "gateway.service": f"""[Unit]
Description=TiinyOS Web unlock gateway
After=local-fs.target
[Service]
DynamicUser=yes
ProtectSystem=strict
ExecStart={ROOT}/gateway -addr 127.0.0.1:18430 -backend http://127.0.0.1:18431
{common}
[Install]
WantedBy=multi-user.target
""",
        "console.service": f"""[Unit]
Description=TiinyOS Web management after unlock
ConditionPathIsMountPoint=/data
ConditionPathExists={private}/admin.json
ConditionPathExists=!/data/backend/pocket-console
ConditionPathExists=!/data/backend/pocket-model-control
[Service]
User={uid}
ProtectSystem=strict
ReadWritePaths={private}
ExecStart={binary} -standalone -addr 127.0.0.1:18431 -public-origin http://127.0.0.1:18430,http://127.0.0.1:18431 -admin-file {private}/admin.json -device-key-file {private}/device-key -model-store-dir {private}/tiinyos-1.1.1
{common}""",
        "console.timer": """[Unit]
Description=Start TiinyOS Web when encrypted storage becomes available
[Timer]
OnBootSec=5s
OnUnitInactiveSec=5s
AccuracySec=1s
[Install]
WantedBy=timers.target
""",
    }
    if access is not None:
        if access not in ("local", "mesh", "ssh", "all", "lan", "usb", "lan-mesh", "usb-mesh"):
            raise SystemExit("Unknown network access mode")
        units["gateway.service"] = units["gateway.service"].replace(
            "DynamicUser=yes", "DynamicUser=yes\nStateDirectory=tiinyos-web-access\n"
            "StateDirectoryMode=0700\nRuntimeDirectory=tiinyos-web-access\nRuntimeDirectoryMode=0755"
        ).replace(" -backend ", f" -access-owner {uid} -access {access} -backend ")
    if hosts:
        units["host.service"] = f"""[Unit]
Description=TiinyOS Web optional host integrations
After=local-fs.target
[Service]
RuntimeDirectory=tiinyos-web
RuntimeDirectoryMode=0711
ProtectSystem=full
RestrictAddressFamilies=AF_UNIX AF_NETLINK
MemoryMax=384M
TasksMax=96
ExecStart=/usr/bin/python3 -I -B {ROOT}/host.py --owner {uid}
{common}
[Install]
WantedBy=multi-user.target
"""
    return {PREFIX + k: v for k, v in units.items()}


def wait_ready():
    for _ in range(30):
        try:
            c = http.client.HTTPConnection("127.0.0.1", 18430, timeout=2)
            c.request("GET", "/healthz")
            r = c.getresponse()
            if r.status == 200 and json.loads(r.read(4096)).get("mode") == "live":
                return
        except (OSError, ValueError, http.client.HTTPException):
            pass
        time.sleep(1)
    raise SystemExit("Gateway or console unavailable. Reverting boot installation.")


def remove(units):
    # Stop activation before stopping the console. Never touch unrelated units.
    owned = []
    for name, text in units.items():
        path = BASE / name
        if os.path.lexists(path):
            if path.is_symlink() or path.read_text() != text:
                raise SystemExit("Boot unit changed. Inspect it before removal.")
            owned.append(name)
    for name in reversed(owned):
        if name.endswith("console.service"):
            system("stop", name)
        else:
            system("disable", "--now", name)
    gateway = PREFIX + "gateway.service"
    if gateway in owned and "StateDirectory=tiinyos-web-access" in units[gateway]:
        system("clean", "--what=state", gateway)
    for name in owned:
        (BASE / name).unlink()
    system("daemon-reload")
    for name in ("gateway", "host.py", "owner.json"):
        (ROOT / name).unlink(missing_ok=True)
    ROOT.rmdir()


def show_addresses():
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(4)
        sock.connect("/run/tiinyos-web-access/control.sock")
        sock.sendall(b"GET / HTTP/1.0\r\nHost: localhost\r\n\r\n")
        response = http.client.HTTPResponse(sock)
        response.begin()
        data = json.loads(response.read(16384))
    print("Console access", data["mode"])
    for row in data["addresses"]:
        print(row["device"], row["url"])
    if data["fingerprint"]:
        print("Compare this SHA-256 certificate fingerprint before signing in", data["fingerprint"])
    if data["failed"]:
        print("One or more HTTPS interfaces failed. Check Console access through SSH.")
    elif not data["addresses"]:
        print("No selected network is available. Use Connect for SSH access.")


def main(action, home, sha, gateway_digest, host_digest, access="ssh"):
    uid = int(os.environ["SUDO_UID"])
    if uid <= 0 or not re.fullmatch(r"/data(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)+/console", home):
        raise SystemExit("Invalid owner or folder")
    if action == "disable":
        if not ROOT.exists():
            return
        record = json.loads((ROOT / "owner.json").read_text())
        if record[:2] != [uid, home]:
            raise SystemExit("Different boot installation")
        remove(definitions(*record))
        return
    if action not in ("enable", "integrate") or not re.fullmatch("[a-f0-9]{64}", sha):
        raise SystemExit("Invalid boot selection")
    hosts = action == "integrate"
    record = [uid, home, sha, hosts, access]
    units = definitions(*record)
    if os.path.lexists(ROOT) or any(os.path.lexists(BASE / n) for n in units):
        raise SystemExit("Boot installation already present. Disable before updating.")
    if any(os.path.lexists(path) for path in ("/var/lib/tiinyos-web-access",
            "/var/lib/private/tiinyos-web-access", "/run/tiinyos-web-access")):
        raise SystemExit("Existing network identity or runtime found. Check the previous installation.")
    for name in ("pocket-console", "pocket-model-control"):
        if os.path.lexists("/data/backend/" + name):
            raise SystemExit("Conflicting controller present")
    files = {"gateway": (gateway_digest, 0o755)}
    if hosts:
        files["host.py"] = (host_digest, 0o600)
    contents = {}
    for name, (expected, mode) in files.items():
        size = int.from_bytes(sys.stdin.buffer.read(4), "big")
        data = sys.stdin.buffer.read(min(size, 32 << 20))
        if not data or len(data) != size or hashlib.sha256(data).hexdigest() != expected:
            raise SystemExit("Invalid boot payload")
        contents[name] = data
    ROOT.mkdir(mode=0o755)
    ROOT.chmod(0o755)
    try:
        (ROOT / "owner.json").write_text(json.dumps(record))
        for name, data in contents.items():
            (ROOT / name).write_bytes(data)
            (ROOT / name).chmod(files[name][1])
        for name, text in units.items():
            with (BASE / name).open("x") as f:
                f.write(text)
                os.fchmod(f.fileno(), 0o644)
        system("daemon-reload")
        for name in units:
            if not name.endswith("console.service"):
                system("enable", "--now", name)
        wait_ready()
        show_addresses()
        if hosts:
            system("is-active", "--quiet", PREFIX + "host.service")
    except BaseException:
        remove(units)
        raise


if __name__ == "__main__":
    main(*sys.argv[1:])
