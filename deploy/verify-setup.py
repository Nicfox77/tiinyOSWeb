"""Exercise a built launcher over an isolated fake SSH transport. No hardware."""

import io
import shlex
import types
from unittest.mock import patch
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

import preview


def rehearse(root, commands, data):
    # Execute the exact SSH command locally with only device checks and launch mocked.
    remote = root / "owner"
    old = os.getcwd()
    mask = os.umask(0o077)

    def launch(cmd):
        source = Path(preview.__file__)
        expected = source.read_bytes()
        if cmd[3] != "install":
            expected = expected.replace(b"BOOT_CODE = None", b"BOOT_CODE = " + repr(source.with_name("boot.py").read_text()).encode())
        assert Path(cmd[2]).read_bytes() == expected
        if cmd[3] == "install":
            assert preview.fingerprint(Path(cmd[-2])) == cmd[-1]
        else:
            assert cmd[3] == "run"
        return 0

    try:
        for command in commands:
            args = shlex.split(command)
            assert args[:3] == ["python3", "-I", "-c"]
            env = {"__name__": "fixture"}
            exec(args[3], env)
            env["check_owner"] = lambda base, allow_create=False: base.exists()
            with patch.object(
                sys, "stdin", types.SimpleNamespace(buffer=io.BytesIO(data))
            ), patch.object(subprocess, "call", side_effect=launch) as proc:
                try:
                    env["stage"](args[4], str(remote), *args[6:])
                    assert args[4] == "receive"
                    assert remote.stat().st_mode & 0o777 == 0o700
                except SystemExit as exc:
                    assert exc.code == 0 and proc.call_count == 1
        assert list(remote.iterdir()) == [remote / "console"]
    finally:
        os.chdir(old)
        os.umask(mask)


def main(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        ssh = root / "ssh"
        ssh.write_text(
            """#!/bin/sh
set -eu
printf '%s\\n' "$@" >>"$TEST_ROOT/args"
if test "$7" = -T; then cat >"$TEST_ROOT/payload"; fi
"""
        )
        ssh.chmod(0o700)
        env = dict(
            os.environ, PATH=tmp + os.pathsep + os.environ["PATH"], TEST_ROOT=tmp
        )
        args = ["owner@fixture", "/data/test"]
        log = root / "args"
        subprocess.run([exe, "verify"], env=env, check=True)
        for bad in [
            ["-oProxyCommand=x", args[1]],
            [args[0], "/data/../tmp"],
            [args[0], "/data/tmp;exit"],
        ]:
            assert subprocess.run(
                [exe, "install", *bad], env=env, capture_output=True
            ).returncode
        assert not log.exists()
        subprocess.run([exe, "check", "172.16.122.81", args[1]], env=env, check=True)
        assert "-p\n3588\ntiiny@172.16.122.81\n" in log.read_text()
        log.unlink()
        subprocess.run([exe, "install", args[0] + ":3588", args[1]], env=env, check=True)
        assert log.read_text().count("-p\n3588\nowner@fixture\n") == 3
        log.unlink()
        subprocess.run([exe, "install", *args], env=env, check=True)
        commands = log.read_text().splitlines()
        assert commands.count("StrictHostKeyChecking=yes") == 3
        assert " check " in commands[8]
        assert " receive " in commands[17] and " install " in commands[-1]
        data = (root / "payload").read_bytes()
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            archive.extractall(tmp)
        assert preview.fingerprint(root / "bundle") == commands[-1].split()[-1]
        assert (root / "preview.py").read_bytes() == Path(preview.__file__).read_bytes()
        assert (root / "bundle/renderer/desktop.js").is_file()
        log.unlink()
        subprocess.run([exe, "run", *args], env=env, check=True)
        cmd = log.read_text()
        assert "127.0.0.1:18431:127.0.0.1:18431" in cmd and " receive " not in cmd
        rehearse(root, [commands[17], commands[-1], cmd.splitlines()[-1]], data)
        log.unlink()
        subprocess.run([exe, "manage", *args], env=env, check=True)
        cmd = log.read_text()
        assert "127.0.0.1:18431:127.0.0.1:18431" in cmd and " manage " in cmd
        log.unlink()
        subprocess.run([exe, "connect", *args], env=env, check=True)
        cmd = log.read_text()
        assert "-N" in cmd and "127.0.0.1:18430:127.0.0.1:18430" in cmd and "python" not in cmd
        assert (root / "bundle/gateway").is_file()
        assert (root / "bundle/host.py").read_bytes() == Path(preview.__file__).with_name("pocket-host.py").read_bytes()
        log.unlink()
        subprocess.run([exe, "integrate", *args, "all"], env=env, check=True)
        assert " integrate-all " in log.read_text()
        log.unlink()
        assert subprocess.run([exe, "enable", *args, "public"], env=env, capture_output=True).returncode
        assert not log.exists()
        print("Verified SSH arguments, embedded bundle, device helper and tunnel.")


if __name__ == "__main__":
    main(sys.argv[1])
