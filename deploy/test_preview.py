import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import preview as p
import boot


class Preview(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name) / "owner"
        self.home.mkdir(mode=0o700)
        self.bundle = Path(tmp.name) / "fixture"
        self.bundle.mkdir()
        self.binary = self.bundle / p.BINARY
        self.binary.write_bytes(b"simulated first binary")
        self.sha = p.fingerprint(self.bundle)
        self.root = self.home / "preview"

    def first(self, dry=False):
        def provision(cmd, **kwargs):
            self.assertEqual(cmd[1], "-provision-admin")
            self.assertEqual(kwargs["input"], b"fixture admin password")
            Path(cmd[2]).write_bytes(b"synthetic admin hash")

        with patch.object(
            p,
            "credential",
            side_effect=[
                b"fixture",
                b"fixture admin password",
                b"fixture admin password",
            ],
        ), patch.object(p, "check"), patch.object(
            subprocess, "run", side_effect=provision
        ):
            p.install(self.home, self.bundle, self.sha, dry)

    def test_lifecycle(self):
        self.first(True)
        self.assertFalse(list(self.home.iterdir()))
        self.first()
        self.assertEqual(p.key_for(self.root), b"fixture")
        marker = self.root / p.PRIVATE / "history"
        marker.write_text("keep")
        self.binary.write_bytes(b"simulated new binary")
        second = p.fingerprint(self.bundle)
        with patch.object(p, "check"):
            p.install(self.home, self.bundle, second)
            self.assertEqual(p.read_state(self.root)["current"], second)
            p.operate(self.home, "rollback")
        self.assertEqual(p.read_state(self.root)["current"], self.sha)
        self.assertEqual(marker.read_text(), "keep")
        p.operate(self.home, "uninstall")
        self.assertFalse(self.root.exists())
        self.assertEqual(
            next(self.home.glob("retired-*/private/history")).read_text(), "keep"
        )

    def test_boot_modes(self):
        plain = boot.definitions(1000, "/data/owner/console", self.sha, False)
        self.assertNotIn("tiinyos-web-host.service", plain)
        direct = boot.definitions(1000, "/data/owner/console", self.sha, False, "mesh")
        self.assertIn("-access-owner 1000 -access mesh", direct["tiinyos-web-gateway.service"])
        with self.assertRaises(SystemExit):
            boot.definitions(1000, "/data/owner/console", self.sha, False, "public")
        gateway = plain["tiinyos-web-gateway.service"]
        self.assertNotIn("/data/", gateway)
        self.assertIn("DynamicUser=yes", gateway)
        self.assertIn("-addr 127.0.0.1:18430", gateway)
        console = plain["tiinyos-web-console.service"]
        self.assertIn("ConditionPathIsMountPoint=/data", console)
        self.assertIn("User=1000", console)
        self.assertIn("http://127.0.0.1:18430,http://127.0.0.1:18431", console)
        full = boot.definitions(1000, "/data/owner/console", self.sha, True)
        self.assertIn("--owner 1000", full["tiinyos-web-host.service"])
        with patch.object(boot, "BASE", self.home), patch.object(boot, "system") as system:
            (self.home / "tiinyos-web-console.service").write_text("another installation")
            with self.assertRaises(SystemExit):
                boot.remove(full)
            system.assert_not_called()

    def test_pairing(self):
        with patch.object(p.http.client, "HTTPConnection") as conn, patch.object(p, "credential", return_value=b"sample"):
            reply = conn.return_value.getresponse.return_value
            reply.status = 200
            reply.read.side_effect = [b'{"device_id":"fixture","data_state":"unlocked"}', b'{"auth_key":"test-key"}']
            self.assertEqual(p.local_pair(), b"test-key")
            self.assertEqual(conn.call_count, 2)
            self.assertEqual(conn.return_value.request.call_args.args[1], "/api/v1/account/auth")
            reply.status = 302
            with self.assertRaises(ValueError):
                p.local_pair()

    def test_reinstall(self):
        self.first()
        p.operate(self.home, "uninstall")
        retired = next(self.home.glob("retired-*"))
        self.first()
        self.assertEqual(p.read_state(self.root), p.read_state(retired))
        with self.assertRaisesRegex(ValueError, "retired operation records"):
            p.operate(self.home, "run", manage=True)
        p.operate(self.home, "uninstall")
        self.assertEqual(len(list(self.home.glob("retired-*"))), 2)

    def test_failed_checks(self):
        with patch.object(p, "check", side_effect=ValueError("blocked")), patch.object(
            p, "credential", return_value=b"fixture"
        ):
            with self.assertRaises(ValueError):
                p.install(self.home, self.bundle, self.sha)
        self.assertFalse(list(self.home.iterdir()))
        with self.assertRaises(ValueError):
            p.install(self.home, self.bundle, "a" * 64)
        (self.home / "prior").touch()
        with self.assertRaises(ValueError):
            self.first()
        self.assertTrue((self.home / "prior").is_file())

    def test_integrity(self):
        self.first()
        (self.root / self.sha / p.BINARY).write_bytes(b"changed")
        with self.assertRaises(ValueError):
            p.operate(self.home, "uninstall")
        self.assertTrue(self.root.exists())
        (self.bundle / "extra").symlink_to(self.binary)
        with self.assertRaises(ValueError):
            p.fingerprint(self.bundle)
        self.home.chmod(0o755)
        with self.assertRaises(ValueError):
            p.private_dir(self.home)

    def test_build_metadata(self):
        info = "fixture: go1.27.5\npath\tpocket-console/cmd/pocket-console\nbuild\tGOARCH=arm64\nbuild\tGOOS=linux\nbuild\tCGO_ENABLED=0\nbuild\t-trimpath=true"
        p.verify_build(info)
        for invalid in (
            "",
            info.replace("arm64", "amd64"),
            info.replace("1.27.5", "1.27.3"),
            info.replace("1.27.5", "1.28.0rc1"),
            info.replace("CGO_ENABLED=0", "CGO_ENABLED=1"),
        ):
            with self.assertRaises(ValueError):
                p.verify_build(invalid)

    def test_archive_tampering(self):
        with patch.object(p, "BUNDLED", self.binary), self.assertRaisesRegex(
            ValueError, "archive mismatch"
        ):
            p.bundled_renderer(self.home / "output")
        self.assertFalse(list(self.home.iterdir()))

    @unittest.skipUnless(p.BUNDLED.is_file(), "source-only edition")
    def test_bundled_interface(self):
        p.bundled_renderer(self.home / "renderer")
        self.assertEqual(len(list((self.home / "renderer/assets").iterdir())), 375)
        self.assertFalse(list(self.home.rglob("._*")))
        for name in ("desktop.js", "index.html"):
            self.assertTrue((self.home / "renderer" / name).is_file())

    def test_isolated_observation(self):
        home = Path("/data/owner/console")
        with patch.object(p.os, "geteuid", return_value=1000), patch.object(
            p.platform, "machine", return_value="aarch64"
        ), patch.object(p.os.path, "ismount", return_value=True), patch.object(
            p.shutil, "disk_usage", return_value=p.shutil.disk_usage("/")
        ), patch.object(
            p.os, "stat"
        ) as stat, patch.object(
            Path, "lstat", side_effect=PermissionError()
        ) as inventory, patch.object(
            p.socket, "socket"
        ) as socket:
            stat.return_value.st_dev = 1
            sock = socket.return_value.__enter__.return_value
            p.host_check(home)
            sock.bind.assert_called_once_with(("127.0.0.1", 18431))
            inventory.assert_not_called()
            with self.assertRaisesRegex(ValueError, "Cannot verify"):
                p.host_check(home, manage=True)
            inventory.side_effect = None
            with self.assertRaisesRegex(ValueError, "Existing console"):
                p.host_check(home, manage=True)
            with self.assertRaisesRegex(ValueError, "dedicated owner"):
                p.host_check(Path("/data/backend/pocket-console"))
            sock.bind.side_effect = OSError()
            with self.assertRaisesRegex(ValueError, "18431 unavailable"):
                p.host_check(home)
            p.host_check(home, retiring=True)
            inventory.side_effect = FileNotFoundError()
            with self.assertRaisesRegex(ValueError, "8431 unavailable"):
                p.host_check(home, manage=True)

    def test_architecture_guard(self):
        with self.assertRaises(ValueError):
            p.package(self.binary, self.home / "bundle", None)
        self.assertFalse(list(self.home.iterdir()))
        with patch.object(p.platform, "machine", return_value="x86_64"):
            with self.assertRaises(ValueError):
                p.host_check(self.home)


class ModelRestore(unittest.TestCase):
    def setUp(self):
        import importlib.util
        src = Path(__file__).with_name("residency") / "pocket-model-residency.py"
        spec = importlib.util.spec_from_file_location("worker", src)
        w = self.worker = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(w)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        w.CONTROL = Path(tmp.name)
        w.STATE = w.CONTROL / "residency.json"
        w.STANDALONE = True
        w.BOOT = "first"
        (w.CONTROL / "device.lock").touch()
        (w.CONTROL / "enabled").touch()
        for obj, name in [(w.os.path, "ismount"), (w.time, "sleep")]:
            mock = patch.object(obj, name, return_value=True)
            mock.start()
            self.addCleanup(mock.stop)

    def test_reboot_and_unlock(self):
        w = self.worker
        with patch.object(w, "api") as api, patch.object(w, "observe") as observe:
            observe.return_value = (["a/b", "c"], False)
            w.tick()
            w.BOOT = "second"
            with patch.object(w.os.path, "ismount", return_value=False):
                w.tick()
            observe.return_value = ([], True)
            w.tick()
            api.assert_not_called()
            observe.side_effect = [([], False), (["a/b"], False)]
            w.tick()
            api.assert_called_once_with("a%2Fb/start", "POST")
            observe.side_effect = [(["a/b"], False), (["a/b", "c"], False)]
            w.tick()
            api.assert_called_with("c/start", "POST")
            observe.side_effect = None
            observe.return_value = (["c", "a/b"], False)
            w.tick()
            observe.return_value = ([], False)
            w.tick()
            self.assertEqual(api.call_count, 2)
            self.assertEqual(w.json.loads(w.STATE.read_text()), {"models": [], "boot": "second"})

    def test_timeout_and_lock_exclusion(self):
        w = self.worker
        w.save({"boot": "old", "models": ["a/b"]})
        with patch.object(w, "observe", return_value=([], False)) as observe, patch.object(
            w, "api", side_effect=TimeoutError
        ) as api:
            with (w.CONTROL / "device.lock").open("r+") as lock:
                w.fcntl.flock(lock, w.fcntl.LOCK_EX)
                w.tick()
            for name in ["maintenance.json", "control.json", "interrupt.json"]:
                path = w.CONTROL / name
                path.touch()
                w.tick()
                path.unlink()
            observe.assert_not_called()
            with self.assertRaises(TimeoutError):
                w.tick()
            w.tick()
            w.BOOT = "another"
            w.tick()
            api.assert_called_once()
            (w.CONTROL / "enabled").unlink()
            observe.reset_mock()
            w.tick()
            observe.assert_not_called()


if __name__ == "__main__":
    unittest.main()
