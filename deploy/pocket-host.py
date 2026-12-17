#!/usr/bin/python3
"""Small Pocket host broker. Never expose a host command line, a host path or the daemon socket."""
import base64
import errno
import fcntl
import ipaddress
import signal
import termios
import json
import os
import re
import shutil
import socket
import socketserver
import stat
import struct
import subprocess
import time
import threading
import sys
from pathlib import Path
from urllib.parse import urlsplit

INCUS = "/data/pocket-agent-lab/incus"
POOL = "/data/pocket-dev-disk/filesystem"
PRIVATE = Path("/data/backend/pocket-console/private")
TS = "/var/lib/tiiny-tailscale/current/tailscale"
TS_SOCKET = "--socket=/run/tailscale/tailscaled.sock"
SIZES = {"small": ("1", "2GiB"), "medium": ("2", "4GiB"), "large": ("4", "8GiB")}
NAME = re.compile(r"(?!pocket-dev$)[a-z](?:[a-z0-9-]{0,26}[a-z0-9])?")
TAG = "user.pocket.workspace"
SNAP = "recovery"


def run(*args, timeout=15):
    return subprocess.run(args, check=True, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, text=True, timeout=timeout).stdout


def inc(*args, timeout=15):
    return run(INCUS, *args, timeout=timeout)


STANDARD = "https://controlplane.tailscale.com"
PROFILE = re.compile(r"[0-9a-f]{4,32}")


def control_origin(value):
    # No credentials, paths, query strings or fragments. Keep CLI arguments literal.
    if not isinstance(value, str) or len(value) > 255 or not re.fullmatch(
            r"https://[a-zA-Z0-9.-]+(?::[0-9]{1,5})?/?", value):
        raise ValueError()
    url = urlsplit(value)
    host = url.hostname or ""
    if ("." not in host or host.endswith((".localhost", ".localdomain"))
            or not re.fullmatch("[a-z]{2,63}", host.split(".")[-1])
            or any(not re.fullmatch("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", part)
                   for part in host.split(".")) or url.port == 0):
        raise ValueError()
    return "https://" + host + (":" + str(url.port) if url.port not in (None, 443) else "")


def sign_in_url(value, server):
    if not isinstance(value, str) or len(value) > 2048 or re.search(r"[\x00-\x20\\]", value):
        return ""
    parsed = urlsplit(value)
    if parsed.scheme != "https" or not parsed.path.startswith("/"):
        return ""
    origin = "https://" + parsed.netloc
    if origin == server or (server == STANDARD and origin == "https://login.tailscale.com"):
        return value
    return ""


def mesh():
    if not os.access(TS, os.X_OK):
        if any(Path(p).exists() for p in (
                "/var/lib/tailscale/tailscaled.state", "/etc/systemd/system/tiiny-tailscaled.service",
                "/run/tailscale/tailscaled.sock", "/usr/bin/tailscaled", "/usr/sbin/tailscaled")):
            return dict(state="Existing installation requires owner review")
        state = run("/usr/bin/systemctl", "show", "pocket-tailscale-install.service",
                    "--property=ActiveState", "--value").strip()
        if state == "activating":
            return dict(state="Installing")
        return dict(state="Installation failed" if state == "failed" else "Not installed")
    try:
        raw = json.loads(run(TS, TS_SOCKET, "status", "--json", timeout=4))
    except (ValueError, subprocess.SubprocessError):
        return dict(state="Service offline")
    state = raw["BackendState"]
    result = dict(state=state, ips=raw.get("TailscaleIPs") or [])
    try:
        prefs = json.loads(run(TS, TS_SOCKET, "debug", "prefs", timeout=3))
        server = control_origin(prefs.get("ControlURL") or STANDARD)
        profiles = json.loads(run(TS, TS_SOCKET, "switch", "--list", "--json", timeout=3)) or []
        result.update(server=server, profiles=[
            dict(id=p["id"], selected=bool(p.get("selected")),
                 name=(p.get("nickname") or p.get("tailnet") or p["id"])[:100])
            for p in profiles if PROFILE.fullmatch(p["id"])])
        if state == "NeedsLogin":
            result["url"] = sign_in_url(raw.get("AuthURL"), server)
    except (KeyError, TypeError, ValueError, subprocess.SubprocessError):
        result["limited"] = True
    return result


def network_change(op, option):
    before = mesh()
    state = before["state"]
    if op == "tailscale" and not option and state == "Service offline":
        run(SYSTEMCTL, "start", "tiiny-tailscaled.service", timeout=10)
        return mesh()
    if before.get("limited") or state not in ("Stopped", "Running", "NeedsLogin", "Starting", "NeedsMachineAuth"):
        raise ValueError()
    if op == "mesh-down" and not option and state in ("Running", "Starting", "NeedsMachineAuth"):
        run(TS, TS_SOCKET, "down", timeout=8)
    elif op == "tailscale" and not option and state == "Stopped":
        # Only bare up preserves all non-default settings on existing profiles.
        try:
            run(TS, TS_SOCKET, "up", timeout=8)
        except subprocess.TimeoutExpired:
            pass
    elif op == "mesh-switch" and PROFILE.fullmatch(option) and any(
            p["id"] == option and not p["selected"] for p in before["profiles"]):
        run(TS, TS_SOCKET, "switch", option, timeout=10)
    elif op == "mesh-login" and state in ("Running", "Stopped", "NeedsLogin", "NeedsMachineAuth"):
        server = control_origin(option)
        # login starts a new profile. Do not log out or reset the previous one.
        try:
            run(TS, TS_SOCKET, "login", "--login-server=" + server, "--accept-dns=false",
                "--accept-routes=false", "--ssh=false", "--hostname=tiiny-pocket",
                "--timeout=5s", timeout=9)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            # Browser authorization often outlives the CLI. Only trust daemon state.
            pass
    else:
        raise ValueError()
    after = mesh()
    if op == "mesh-login" and (after.get("server") != server or not (
            after.get("url") or after["state"] in ("Running", "NeedsMachineAuth", "Starting"))):
        raise ValueError()
    if op == "mesh-down" and after["state"] != "Stopped":
        raise ValueError()
    if op == "tailscale" and after["state"] not in ("Running", "Starting", "NeedsMachineAuth", "NeedsLogin"):
        raise ValueError()
    if op == "mesh-switch" and not any(p["selected"] and p["id"] == option for p in after.get("profiles", [])):
        raise ValueError()
    return after


def inventory():
    if not os.path.ismount(POOL):
        raise ValueError()
    return json.loads(inc("list", "--format=json"))


def image():
    for item in json.loads(inc("image", "list", "--format=json")):
        p = item["properties"]
        if (item["type"] == "container" and item["architecture"] == "aarch64"
                and p.get("os", "").lower() == "debian" and p.get("release") == "bookworm"
                and re.fullmatch("[0-9a-f]{64}", item["fingerprint"])):
            return item["fingerprint"]
    return None


def managed(row):
    c = row["expanded_config"]
    devices = row["expanded_devices"]
    return bool(NAME.fullmatch(row["name"]) and row["type"] == "container"
                and not row["profiles"] and c.get(TAG) == "1"
                and c.get("security.privileged") == "false"
                and set(devices) == {"root", "eth0"}
                and devices["root"].get("pool") == "development"
                and devices["eth0"].get("network") == "pocketbr0")


# Package installation is a guest systemd job. The broker remains responsive
# while apt downloads and configures packages. Never share the host Docker socket.
DEV_UNIT = "pocket-dev-tools.service"
DEV_INSTALL = r"""
set -eu
export PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin DEBIAN_FRONTEND=noninteractive
umask 022
cd /
test "$(dpkg --print-architecture)" = arm64
. /etc/os-release
test "$ID:$VERSION_CODENAME" = debian:bookworm
state=/var/lib/pocket-dev-tools
if ! test -f "$state/started"; then
    ! command -v docker >/dev/null || exit 1
    test ! -e /etc/docker/daemon.json && test ! -e /var/lib/docker || exit 1
    install -d -m 700 "$state"
    touch "$state/started"
fi
apt-get -o Acquire::Retries=1 -o APT::Update::Error-Mode=any update
apt-get install -y --no-install-recommends ca-certificates curl git make openssh-client iptables
# This kernel provides xtables masquerading but lacks nftables masquerading.
update-alternatives --set iptables /usr/sbin/iptables-legacy
update-alternatives --set ip6tables /usr/sbin/ip6tables-legacy
apt-get install -y --no-install-recommends docker.io docker-compose
systemctl enable --now docker
docker info >/dev/null
docker-compose version
if ! command -v kubectl >/dev/null; then
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    cd "$tmp"
    curl -fsSL --proto "=https" --proto-redir "=https" --max-time 120         https://dl.k8s.io/release/v1.37.4/bin/linux/arm64/kubectl -o kubectl
    echo '266da77a984d697e61062c7e37ddfee81b95804913ea7e564a9188a04784d871  kubectl' | sha256sum -c -
    install -m755 kubectl /usr/local/bin/kubectl
fi
kubectl version --client
touch "$state/complete"
"""


def dev_status(name):
    # Report fixed labels only, never guest-provided text or logs.
    try:
        state = inc("exec", name, "-T", "--", "/bin/sh", "-ec", """
if systemctl is-active --quiet pocket-dev-tools.service; then echo installing
elif test -f /var/lib/pocket-dev-tools/complete; then
    if systemctl is-active --quiet docker; then echo ready; else echo offline; fi
elif test -f /var/lib/pocket-dev-tools/started || systemctl is-failed --quiet pocket-dev-tools.service; then echo failed
elif command -v docker >/dev/null || test -e /etc/docker/daemon.json || test -e /var/lib/docker; then echo existing
else echo available; fi
""", timeout=4).strip()
        if state in ("installing", "ready", "offline", "failed", "existing", "available"):
            return state
    except subprocess.SubprocessError:
        pass
    return "unknown"


def install_dev(name):
    if dev_status(name) not in ("available", "failed"):
        raise ValueError()
    inc("exec", name, "-T", "--", "/usr/bin/systemd-run", "--unit=" + DEV_UNIT,
        "--collect", "--description=Pocket development tools", "/bin/sh", "-ec", DEV_INSTALL, timeout=10)
    return True


ZERO = "/usr/local/bin/zeroclaw"

# Only the selected unprivileged guest contacts upstream. Stage the official
# installer as nobody and publish just the CLI, atomically and without replacement.
ZERO_INSTALL = r"""
set -eu
umask 022
cd /
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
if command -v zeroclaw >/dev/null || test -L /usr/local/bin/zeroclaw || test -e /usr/local/bin/zeroclaw; then
    exit 1
fi
if ! command -v curl >/dev/null || ! test -s /etc/ssl/certs/ca-certificates.crt; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get -o Acquire::Retries=1 -o APT::Update::Error-Mode=any update
    apt-get install -y --no-install-recommends curl ca-certificates
fi
mkdir -p /usr/local/bin
stage=$(mktemp -d /usr/local/bin/.zero.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
chmod 711 "$stage"
install -d -m 700 -o nobody -g nogroup "$stage/build"
cd "$stage/build"
# The upstream installer can fall back to cloning source. Block that path
# so an unavailable release cannot trigger a Rust toolchain installation.
ln -s /bin/false git
setpriv --reuid=nobody --regid=nogroup --clear-groups --no-new-privs \
    env -i HOME="$PWD" PATH="$PWD:/usr/bin:/bin" TMPDIR="$PWD" /bin/sh -ec '
    curl -fsSL --proto "=https" --proto-redir "=https" --max-time 15 \
      https://raw.githubusercontent.com/zeroclaw-labs/zeroclaw/master/install.sh -o install.sh
    sh install.sh --prebuilt --without-tui --skip-quickstart --no-modify-path
    test -f .cargo/bin/zeroclaw && test ! -L .cargo/bin/zeroclaw
    .cargo/bin/zeroclaw --version
'
install -m 755 .cargo/bin/zeroclaw "$stage/cli"
ln -T "$stage/cli" /usr/local/bin/zeroclaw
"""


def install_zero(name):
    subprocess.run([INCUS, "exec", name, "-T", "--", "/usr/bin/timeout", "-k", "3", "78",
                    "/bin/sh", "-ec", ZERO_INSTALL], check=True, timeout=85,
                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return True


def files(name, folder, admin=False):
    if len(folder) > 300 or not folder.startswith("/") or any(
            part in (".", "..") for part in folder.split("/")):
        raise ValueError()
    # Only the guest resolves the path. No Incus file pulls or host mount access.
    uid = "0" if admin else "65534"
    raw = inc("exec", name, "-T", "--user", uid, "--group", uid, "--cwd", "/",
              "--", "/bin/sh", "-ec",
              'test -r "$1" && test -d "$1" || exit 1; '
              'find "$1" -maxdepth 1 -mindepth 1 -printf "%y %s %f\\0" | head -z -n 200',
              "files", folder, timeout=5)
    entries = []
    for item in raw.split(chr(0)):
        if not item:
            continue
        kind, size, label = item.split(" ", 2)
        entries.append(dict(name=label, size=int(size), directory=kind == "d", regular=kind == "f"))
    return sorted(entries, key=lambda item: (not item["directory"], item["name"]))


# All shell and filesystem access runs *inside* a marked guest. The broker
# never resolves a browser-supplied path or command on the Pocket host.
ACCESS = "user.pocket.browser"
CHUNK = 512 * 1024
MAX_FILE = 128 * 1024 * 1024
sessions = {}


class Terminal:
    def __init__(self, name, rows, cols):
        self.name = name
        self.last = time.monotonic()
        self.buffer = b""
        self.fd, slave = os.openpty()
        try:
            self.resize(rows, cols)
            os.set_blocking(self.fd, False)
            self.process = subprocess.Popen(
                [INCUS, "exec", name, "-t", "--env", "TERM=xterm-256color",
                 "--env", "HOME=/root", "--cwd", "/root", "--", "/bin/bash", "-il"],
                stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
        except Exception:
            os.close(self.fd)
            raise
        finally:
            os.close(slave)

    def resize(self, rows, cols):
        if not 2 <= rows <= 240 or not 10 <= cols <= 500:
            raise ValueError()
        self.size = rows, cols
        fcntl.ioctl(self.fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))

    def exchange(self, rows, cols, data):
        if len(data) > 32768:
            raise ValueError()
        self.last = time.monotonic()
        if self.size != (rows, cols):
            self.resize(rows, cols)
            self.process.send_signal(signal.SIGWINCH)
        self.buffer += base64.b64decode(data, validate=True)
        if len(self.buffer) > 131072:
            raise ValueError()
        out = bytearray()
        try:
            if self.buffer:
                self.buffer = self.buffer[os.write(self.fd, self.buffer):]
            while len(out) < 65536:
                chunk = os.read(self.fd, 8192)
                if not chunk:
                    break
                out.extend(chunk)
        except BlockingIOError:
            pass
        except OSError as err:
            if err.errno != errno.EIO:
                raise
        return dict(data=base64.b64encode(out).decode(),
                    ended=not out and self.process.poll() is not None)

    def close(self):
        os.close(self.fd)
        try:
            self.process.wait(timeout=0.3)
        except subprocess.TimeoutExpired:
            self.process.terminate()
            try:
                self.process.wait(timeout=1)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()


def expire(name=None):
    for token, term in list(sessions.items()):
        if (name is not None and name == term.name) or time.monotonic() - term.last > 90:
            sessions.pop(token).close()


class Broker(socketserver.UnixStreamServer):
    def service_actions(self):
        expire()


def transfer(name, op, args):
    path = args["path"]
    if (not path.startswith("/") or len(path.encode()) > 300 or
            any(p in ("", ".", "..") for p in path[1:].split("/"))):
        raise ValueError()
    offset, size = args["offset"], args["size"]
    if not 0 <= offset <= size <= MAX_FILE or offset % CHUNK:
        raise ValueError()
    count = min(CHUNK, size - offset)
    argv = [INCUS, "exec", name, "-T", "--", "/bin/sh", "-ec"]
    if op == "download":
        script = """
        test -f "$1" && test ! -L "$1" && test "$(stat -c %s -- "$1")" = "$2" || exit 1
        exec dd if="$1" bs=524288 skip="$3" count=1 status=none
        """
        chunk = subprocess.run(argv + [script, "download", path, str(size), str(offset // CHUNK)],
                               check=True, timeout=15, stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout
        if len(chunk) != count:
            raise ValueError()
        return dict(data=base64.b64encode(chunk).decode())
    chunk = base64.b64decode(args["data"], validate=True)
    if len(chunk) != count:
        raise ValueError()
    # Keep incomplete data in the destination directory. Publish with link(2)
    # so an existing file, directory, or symlink can never be overwritten.
    script = """
    umask 077
    test ! -e "$1" && test ! -L "$1" || exit 1
    tmp="${1%/*}/.pocket-upload-$2"
    if [ "$3" = 0 ]; then (set -C; : > "$tmp"); fi
    test -f "$tmp" && test ! -L "$tmp" && test "$(stat -c %s -- "$tmp")" = "$3" || exit 1
    cat >> "$tmp"
    test "$(stat -c %s -- "$tmp")" = "$4"
    if [ "$4" = "$5" ]; then ln -T -- "$tmp" "$1"; rm -- "$tmp"; fi
    """
    subprocess.run(argv + [script, "upload", path, args["token"], str(offset),
                           str(offset + count), str(size)], input=chunk, check=True, timeout=15,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return True


def guest(name, args):
    op, token = args["action"], args["token"]
    if not NAME.fullmatch(name) or not re.fullmatch("[0-9a-f]{64}", token):
        raise ValueError()
    if op in ("poll", "close"):
        term = sessions[token]
        if term.name != name:
            raise ValueError()
        if op == "close":
            sessions.pop(token).close()
            return True
        result = term.exchange(args["rows"], args["cols"], args["data"])
        if result["ended"]:
            sessions.pop(token).close()
        return result
    row = next((r for r in inventory() if r["name"] == name), None)
    if not (row and managed(row) and row["status"] == "Running"
            and row["expanded_config"].get(ACCESS) == "1"):
        raise ValueError()
    if op == "open" and token not in sessions and len(sessions) < 4:
        sessions[token] = Terminal(name, args["rows"], args["cols"])
        return True
    if op in ("upload", "download"):
        return transfer(name, op, args)
    if op == "list":
        return files(name, args["path"], admin=True)
    raise ValueError()


def describe(row):
    c = row["expanded_config"]
    name = row["name"]
    agent = ""
    nesting = managed(row) and c.get("security.nesting") == "true"
    can_install = False
    if managed(row) and row["status"] == "Running":
        try:
            inc("exec", name, "--", "/usr/bin/test", "-x", ZERO, timeout=3)
            agent = "ZeroClaw CLI installed"
        except subprocess.CalledProcessError:
            can_install = True
    return dict(name=name, managed=managed(row), status=row["status"], agent=agent,
                nesting=nesting, tools=dev_status(name) if nesting and row["status"] == "Running" else "",
                canInstall=can_install, browser=managed(row) and c.get(ACCESS) == "1",
                cpu=c.get("limits.cpu"), memory=c.get("limits.memory"), tasks=c.get("limits.processes"),
                resources=f"{c.get('limits.cpu', 'shared')} CPU · {c.get('limits.memory', 'shared')} RAM · {c.get('limits.processes', 'shared')} tasks",
                snapshots=snapshot_names(row),
                snapshot=SNAP in snapshot_names(row))


def snapshot_names(row):
    return sorted(s["name"] for s in row.get("snapshots") or [] if NAME.fullmatch(s["name"]))


def limits(size):
    if size in SIZES:
        cpu, ram = SIZES[size]
        tasks = "512"
    else:
        match = re.fullmatch(r"([1-9]|10)-([2-9]|1[0-9]|20)-(512|1024|2048|4096)", size)
        if not match:
            raise ValueError()
        cpu, gib, tasks = match.groups()
        ram = gib + "GiB"
    return ["limits.cpu=" + cpu, "limits.memory=" + ram, "limits.processes=" + tasks]


DOCKER = "/usr/bin/docker"
SYSTEMCTL = "/usr/bin/systemctl"

UPLOAD = "ainode-local-models"
VAULT = ("vault-llama", "vault-ocr", "kb_service")
SERVICES = {"vault": VAULT, "hindsight": ("pocket-hindsight",)}
UNITS = {
    "Model residency": "pocket-model-residency.timer",
    "USB uploader gate": "pocket-usb-uploader.timer",
    "Legacy Vault stop rule": "pocket-stop-vault.service",
    "Incus watchdog": "pocket-development.timer",
    "Memory gateway": "pocket-memory.service",
    "Console gateway": "pocket-console-gateway.service",
    "Signed maintenance": "pocket-console-maintenance.service",
    "Tailscale": "tiiny-tailscaled.service",
    "Graphical desktop": "gdm.service",
    "Resume preparation": "cix_resume_prepare.service",
}
SERVICE_LOCK = threading.Lock()


def usb_address():
    try:
        site = json.loads((PRIVATE / "site.json").read_text())
        ip = ipaddress.IPv4Address(site["usb_address"])
        if (int(ip) % 4 == 1 and any(ip in ipaddress.ip_network(n) for n in
                ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))
                and ("guest_network" not in site or ip not in ipaddress.ip_network(site["guest_network"]))):
            return str(ip)
    except (OSError, KeyError, ValueError, TypeError):
        pass
    return ""


def usb_ready(address):
    if not address:
        return False
    interfaces = json.loads(run("/usr/sbin/ip", "-j", "-4", "addr", "show", timeout=3))
    return any(item["ifname"] == "usb0" and "LOWER_UP" in item["flags"] and
               any(addr.get("local") == address for addr in item.get("addr_info", []))
               for item in interfaces)


def uploader_gate():
    # Only control the known host-network uploader, never change its bind address.
    if not os.path.ismount("/data") or not Path("/run/docker.sock").is_socket():
        return
    address = usb_address()
    if not address:
        return
    ready = usb_ready(address)
    listing = run(DOCKER, "ps", "-a", "--filter", "name=^/ainode-local-models$",
                  "--format", "{{.Names}}", timeout=5)
    if listing.strip() != UPLOAD:
        return
    info = json.loads(run(DOCKER, "inspect", UPLOAD, timeout=5))[0]
    env = dict(row.split("=", 1) for row in info["Config"]["Env"] if "=" in row)
    if (info["Name"] != "/" + UPLOAD or info["HostConfig"]["NetworkMode"] != "host"
            or env.get("BIND_ADDRESS") != address or env.get("PORT") != "18433"):
        raise ValueError("Unexpected uploader configuration")
    cid = info["Id"]
    if info["HostConfig"]["RestartPolicy"]["Name"] != "no":
        run(DOCKER, "update", "--restart=no", cid, timeout=6)
    state = info["State"]["Status"]
    if not ready and state in ("running", "restarting"):
        run(DOCKER, "stop", "-t", "15", cid, timeout=22)
    elif ready and state in ("created", "exited") and usb_ready(address):
        run(DOCKER, "start", cid, timeout=12)


def service_containers():
    fmt = '{{.ID}}|{{.Names}}|{{.State}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.service"}}'
    rows = {}
    for line in run(DOCKER, "ps", "-a", "--no-trunc", "--format", fmt, timeout=6).splitlines():
        cid, name, state, project, service = line.split("|", 4)
        if project == "aibox" and service in VAULT:
            key = service
        elif name in ("pocket-hindsight", UPLOAD, "pocket-tiinyos-services", "wa-pocket-audio"):
            key = name
        else:
            continue
        if key in rows or not re.fullmatch("[a-f0-9]{64}", cid):
            raise ValueError("Ambiguous container")
        rows[key] = (cid, state)
    return rows


def unit_states():
    raw = run(SYSTEMCTL, "show", "--property=Id,ActiveState,UnitFileState,Result",
              *UNITS.values(), timeout=5)
    by_id = {}
    for block in raw.strip().split("\n\n"):
        fields = dict(line.split("=", 1) for line in block.splitlines() if "=" in line)
        by_id[fields.get("Id")] = dict(state=fields.get("ActiveState"),
                                      policy=fields.get("UnitFileState"), result=fields.get("Result"))
    return {label: by_id.get(unit, {}) for label, unit in UNITS.items()}


def service_status():
    rows = service_containers()
    address=usb_address()
    return dict(containers={name: state for name, (_, state) in rows.items()},
                units=unit_states(), usb=usb_ready(address), usbAddress=address,
                display=Path("/dev/dri/card0").exists() or Path("/dev/fb0").exists())


def service_change(op, target):
    if op not in ("service-start", "service-stop") or target not in (*SERVICES, "residency"):
        raise ValueError()
    start = op == "service-start"
    with SERVICE_LOCK:
        if target == "residency":
            run(SYSTEMCTL, "enable" if start else "disable", "--now",
                UNITS["Model residency"], timeout=12)
            timer = unit_states()["Model residency"]
            if (timer.get("state"), timer.get("policy")) != (
                    ("active", "enabled") if start else ("inactive", "disabled")):
                raise ValueError()
            return True
        rows = service_containers()
        names = SERVICES[target]
        if any(key not in rows or rows[key][1] not in ("created", "running", "exited") for key in names):
            raise ValueError()
        ids = [rows[key][0] for key in (names if start else reversed(names))
               if (rows[key][1] == "running") != start]
        if ids:
            if start:
                run(DOCKER, "start", *ids, timeout=55)
            else:
                run(DOCKER, "stop", "-t", "75" if target == "hindsight" else "30", *ids, timeout=81)
        after = service_containers()
        if any(after[key][0] != rows[key][0] or after[key][1] not in (
                ("running",) if start else ("exited", "created")) for key in names):
            raise ValueError()
        return True


# Official Debian ARM64 manifest, 0.9.1 (3dfe4a2). Neither the image nor
# Docker arguments come from the request. Keep configuration in its own volume.
ZERO_APP = "pocket-zeroclaw"
ZERO_IMAGE = "ghcr.io/zeroclaw-labs/zeroclaw@sha256:e31300dd04e9c3ef29ce52e8bfbefdecbbb5616bfe45c8c89b1059404c1d40f3"
ZERO_PORT = {"42617/tcp": [{"HostIp": "127.0.0.1", "HostPort": "42617"}]}


def zero_status():
    cid = run(DOCKER, "ps", "-aq", "--no-trunc", "--filter", "name=^/pocket-zeroclaw$", timeout=4).strip()
    if not cid:
        return "available", None
    if not re.fullmatch("[a-f0-9]{64}", cid):
        raise ValueError()
    info = json.loads(run(DOCKER, "inspect", "--type", "container", cid, timeout=4))[0]
    config, host, mounts = info["Config"], info["HostConfig"], info["Mounts"]
    if (info["Name"] != "/" + ZERO_APP or config["Image"] != ZERO_IMAGE
            or (config.get("Labels") or {}).get("pocket.app") != "zeroclaw"
            or host["Privileged"] or host["NetworkMode"] != "bridge"
            or host["PortBindings"] != ZERO_PORT or len(mounts) != 1
            or mounts[0]["Type"] != "volume" or mounts[0]["Destination"] != "/zeroclaw-data"):
        return "conflict", None
    return info["State"]["Status"], cid


def zero_change(op):
    state, cid = zero_status()
    if op == "zero-install" and state == "available":
        # Use a fresh Docker-managed volume. Never adopt existing agent state.
        run(DOCKER, "pull", "--quiet", ZERO_IMAGE, timeout=60)
        run(DOCKER, "create", "--name", ZERO_APP, "--label", "pocket.app=zeroclaw",
            "--network", "bridge", "--publish", "127.0.0.1:42617:42617",
            "--mount", "type=volume,dst=/zeroclaw-data", "--restart", "unless-stopped",
            "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
            "--cpus", "2", "--memory", "1g", "--pids-limit", "256",
            "--env", "ZEROCLAW_gateway__host=0.0.0.0",
            "--env", "ZEROCLAW_gateway__allow_public_bind=true",
            "--env", "ZEROCLAW_gateway__require_pairing=true", ZERO_IMAGE, timeout=8)
        state, cid = zero_status()
    elif op == "zero-stop" and cid and state in ("running", "restarting"):
        run(DOCKER, "stop", "-t", "20", cid, timeout=30)
        return True
    elif op != "zero-start":
        raise ValueError()
    if not cid or state not in ("created", "exited"):
        raise ValueError()
    run(DOCKER, "start", cid, timeout=8)
    return True


COMFY = "pocket-comfyui"
COMFY_IMAGE = "pocket-owner/comfyui:0.40.0"
COMFY_CREATE = "/var/lib/pocket-owner/console-host/create-comfy.sh"


def comfy_status():
    if not os.access(COMFY_CREATE, os.X_OK):
        return dict(state="Not packaged")
    ids = run(DOCKER, "ps", "-aq", "--no-trunc", "--filter", "name=^/pocket-comfyui$", timeout=4).strip()
    if not ids:
        ready = run(DOCKER, "image", "ls", "-q", COMFY_IMAGE, timeout=4).strip()
        return dict(state="Available" if ready else "Not packaged")
    if not re.fullmatch("[a-f0-9]{64}", ids):
        raise ValueError()
    info = json.loads(run(DOCKER, "inspect", ids, timeout=4))[0]
    if (info["Name"] != "/" + COMFY or info["Config"]["Image"] != COMFY_IMAGE
            or (info["Config"].get("Labels") or {}).get("pocket.app") != "comfyui"):
        raise ValueError()
    runtime = info["State"]
    state = runtime["Status"]
    if state == "running":
        state = runtime.get("Health", {}).get("Status", "starting")
    return dict(state=state, cid=ids)


def comfy_change(op):
    current = comfy_status()
    if op == "comfy-install" and current["state"] == "Available":
        run(COMFY_CREATE, timeout=25)
        current = comfy_status()
    elif op == "comfy-stop" and current["state"] in ("starting", "healthy", "unhealthy", "restarting"):
        run(DOCKER, "stop", "-t", "20", current["cid"], timeout=30)
        return True
    elif op != "comfy-start":
        raise ValueError()
    if current["state"] not in ("created", "exited"):
        raise ValueError()
    run(DOCKER, "start", current["cid"], timeout=20)
    return True


def usage():
    # Project a bounded set of counters. No command lines, mounts, logs or environment.
    disk = shutil.disk_usage("/data")
    data = dict(free=disk.free, total=disk.total, docker=None, guests=None)
    try:
        stats = run(DOCKER, "stats", "--no-stream", "--format",
                    "{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}|{{.PIDs}}", timeout=5)
        containers = []
        for line in stats.splitlines()[:64]:
            name, cpu, memory, tasks = line.split("|")
            if re.fullmatch(r"[a-zA-Z0-9_.-]{1,128}", name):
                containers.append(dict(name=name, cpu=cpu[:16], memory=memory[:64], tasks=tasks[:12]))
        data["docker"] = containers
    except (OSError, ValueError, subprocess.SubprocessError):
        pass
    try:
        guests = []
        for row in inventory():
            if managed(row):
                state = row.get("state") or {}
                guests.append(dict(name=row["name"], status=row["status"],
                                   memory=(state.get("memory") or {}).get("usage"),
                                   tasks=state.get("processes")))
        data["guests"] = guests
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        pass
    return data


def dispatch(op, id, option):
    if op == "zero-docker" and id == "" and option == "":
        return dict(state=zero_status()[0], version="0.9.1")
    if op in ("zero-install", "zero-start", "zero-stop"):
        if id != ZERO_APP or option != "":
            raise ValueError()
        return zero_change(op)
    if op == "usage" and id == "" and option == "":
        return usage()
    if op == "comfy" and id == "" and option == "":
        return dict(state=comfy_status()["state"])
    if op in ("comfy-install", "comfy-start", "comfy-stop") and id == "pocket-comfyui" and option == "":
        return comfy_change(op)
    if op == "services" and id == "" and option == "":
        return service_status()
    if op in ("service-start", "service-stop") and option == "":
        return service_change(op, id)
    if op == "guest":
        expire()
        return guest(id, option)
    if op == "status":
        m = mesh()
        try:
            rows = [describe(r) for r in inventory()]
            return dict(ready=True, image=bool(image()), rows=rows, mesh=m)
        except (OSError, ValueError, KeyError, subprocess.SubprocessError):
            return dict(ready=False, mesh=m)
    if op == "install-mesh" and id == "pocket" and mesh()["state"] == "Not installed":
        run("/usr/bin/systemctl", "start", "--no-block", "pocket-tailscale-install.service")
        return True
    if op == "mesh" and id == "" and option == "":
        return mesh()
    if op in ("tailscale", "mesh-down", "mesh-login", "mesh-switch") and id == "pocket":
        return network_change(op, option)
    if not NAME.fullmatch(id):
        raise ValueError()
    rows = inventory()
    row = next((r for r in rows if r["name"] == id), None)
    if op == "create":
        expire(id)
        fingerprint = image()
        if (row or not fingerprint or sum(managed(r) for r in rows) >= 8
                or shutil.disk_usage(POOL).free < 16 * 2**30):
            raise ValueError()
        # The embedded LXC runtime lacks a compiled-in rootfs staging directory.
        staging = "/data/pocket-agent-lab/lxc-rootfs-" + id
        size = option.removesuffix("-browser")
        config = limits(size.removesuffix("-dev")) + [
            "security.nesting=" + ("true" if size.endswith("-dev") else "false"),
            ACCESS + ("=1" if option.endswith("-browser") else "=0"), TAG + "=1", "security.privileged=false", "boot.autostart=false",
                                   "raw.lxc=lxc.rootfs.mount = " + staging +
                                   "\nlxc.cgroup2.cpu.weight = 10"]
        Path(staging).mkdir(exist_ok=True, mode=0o755)
        if Path(staging).is_symlink():
            raise ValueError()
        inc("init", fingerprint, id, "--no-profiles", "--storage", "development",
            "--network", "pocketbr0", *(v for entry in config for v in ("-c", entry)), timeout=75)
        return True
    if not row or not managed(row):
        raise ValueError()
    if op in ("enable-browser", "disable-browser"):
        expire(id)
        inc("config", "set", id, ACCESS + ("=1" if op == "enable-browser" else "=0"))
        return True
    if op == "files" and row["status"] == "Running":
        return files(id, option)
    if op == "zeroclaw" and not option and row["status"] == "Running":
        guest = describe(row)
        if not guest["canInstall"] or guest["tools"] == "installing":
            raise ValueError()
        return install_zero(id)
    if op == "dev-tools" and not option and row["status"] == "Running" and row["expanded_config"].get("security.nesting") == "true":
        return install_dev(id)
    if op == "halt" and row["status"] == "Running":
        if row["expanded_config"].get("security.nesting") == "true" and dev_status(id) == "installing":
            raise ValueError()
        expire(id)
        inc("stop", id, "--timeout=30", timeout=40)
        return True
    if row["status"] != "Stopped":
        raise ValueError()
    expire(id)
    if op == "boot":
        inc("start", id, timeout=45)
    elif op in ("enable-dev", "disable-dev") and not option:
        inc("config", "set", id, "security.nesting=" + ("true" if op == "enable-dev" else "false"))
    elif op == "resize":
        inc("config", "set", id, *limits(option))
    elif op == "remove":
        inc("delete", id, timeout=60)
        try:
            Path("/data/pocket-agent-lab/lxc-rootfs-" + id).rmdir()
        except OSError:
            pass
    elif op in ("snapshot", "restore", "snapshot-create", "snapshot-restore", "snapshot-delete"):
        if op in ("snapshot", "restore"):
            if option:
                raise ValueError()
            label = SNAP
            operation = "create" if op == "snapshot" else "restore"
        else:
            label = option
            operation = op.removeprefix("snapshot-")
        names = snapshot_names(row)
        if not NAME.fullmatch(label) or (operation != "create") != (label in names):
            raise ValueError()
        if operation == "delete":
            inc("snapshot", "delete", id, label, timeout=75)
            return True
        if operation == "create" and len(row.get("snapshots") or []) >= 8:
            raise ValueError()
        if shutil.disk_usage(POOL).free < 16 * 2**30:
            raise ValueError()
        inc("snapshot", operation, id, label, timeout=75)
        if operation == "restore":
            # Never silently restore a previously revoked browser grant.
            inc("config", "set", id, ACCESS + "=0", "security.nesting=false")
    else:
        raise ValueError()
    return True


OWNER_UID = 0


class Request(socketserver.StreamRequestHandler):
    def handle(self):
        self.connection.settimeout(5)
        _, uid, _ = struct.unpack("3i", self.connection.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        if uid != OWNER_UID:
            return
        try:
            if OWNER_UID and not os.path.ismount("/data"):
                raise ValueError()
            args = json.loads(self.rfile.readline(1024 * 1024))
            if OWNER_UID and args.get("id") == "residency" and args.get("op") in ("service-start","service-stop"):
                raise ValueError()
            response = {"value": dispatch(**args)}
        except (ValueError, TypeError, KeyError, OSError, subprocess.SubprocessError):
            response = {"error": "operation unavailable or unconfirmed"}
        self.wfile.write(json.dumps(response).encode() + b"\n")


if __name__ == "__main__":
    os.umask(0o077)
    if sys.argv[1:] == ["--usb-uploader"]:
        uploader_gate()
        sys.exit(0)
    if len(sys.argv) == 3 and sys.argv[1] == "--owner":
        OWNER_UID = int(sys.argv[2])
        if OWNER_UID <= 0:
            raise SystemExit("Require non-root console user")
        PRIVATE = Path("/run/tiinyos-web")
        UNITS["Console gateway"] = "tiinyos-web-gateway.service"
        if not os.access(TS, os.X_OK) and os.access("/usr/bin/tailscale", os.X_OK):
            TS = "/usr/bin/tailscale"
        sock = PRIVATE / "host.sock"
        sock.unlink(missing_ok=True)
        with Broker(str(sock), Request) as server:
            os.chown(sock, OWNER_UID, -1)
            os.chmod(sock, 0o600)
            server.serve_forever()
        sys.exit(0)
    while not os.path.ismount("/data") or not PRIVATE.is_dir():
        time.sleep(5)
    os.chdir(PRIVATE)
    if os.stat(".").st_uid or os.stat(".").st_mode & 0o077:
        raise RuntimeError("private console directory required")
    sock = Path("host.sock")
    if sock.exists() and stat.S_ISSOCK(sock.lstat().st_mode):
        sock.unlink()
    with Broker(str(sock), Request) as server:
        server.serve_forever()
