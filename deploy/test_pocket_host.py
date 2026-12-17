import json
import importlib.util
import unittest
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("broker", Path(__file__).with_name("pocket-host.py"))
host = importlib.util.module_from_spec(spec)
spec.loader.exec_module(host)


class HostTest(unittest.TestCase):
    def test_zero_docker(self):
        cid = "c" * 64
        info = dict(Name="/pocket-zeroclaw", Config=dict(Image=host.ZERO_IMAGE, Labels={"pocket.app":"zeroclaw"}),
                    HostConfig=dict(Privileged=False, NetworkMode="bridge", PortBindings=host.ZERO_PORT),
                    Mounts=[dict(Type="volume", Destination="/zeroclaw-data")], State=dict(Status="created"))
        with patch.object(host,"run") as run:
            for args in (("zero-start","other",""),("zero-install","pocket-zeroclaw","--privileged")):
                with self.assertRaises(ValueError):
                    host.dispatch(*args)
            run.assert_not_called()
            run.side_effect=["","","",cid,json.dumps([info]),""]
            self.assertTrue(host.dispatch("zero-install","pocket-zeroclaw",""))
            create=run.call_args_list[2].args
            self.assertEqual(create[-1],host.ZERO_IMAGE)
            for expected in ("127.0.0.1:42617:42617","type=volume,dst=/zeroclaw-data","no-new-privileges","ALL"):
                self.assertIn(expected,create)
            run.assert_called_with(host.DOCKER,"start",cid,timeout=8)
            for state,op in (("running","zero-stop"),("exited","zero-start")):
                info["State"]["Status"]=state
                run.side_effect=[cid,json.dumps([info]),""]
                self.assertTrue(host.dispatch(op,host.ZERO_APP,""))
                self.assertEqual(run.call_args.args[-1],cid)
            info["HostConfig"]["Privileged"]=True
            run.side_effect=[cid,json.dumps([info])]
            self.assertEqual(host.dispatch("zero-docker","","")["state"],"conflict")
            run.side_effect=[cid,json.dumps([info])]
            with self.assertRaises(ValueError):
                host.dispatch("zero-start",host.ZERO_APP,"")

    def test_zero_guest_recheck(self):
        row=dict(name="studio",status="Running")
        with patch.object(host,"inventory",return_value=[row]), patch.object(host,"managed",return_value=True), patch.object(host,"describe") as describe, patch.object(host,"install_zero") as install:
            for can,tools in [(False,""),(True,"installing")]:
                describe.return_value=dict(canInstall=can,tools=tools)
                with self.assertRaises(ValueError):
                    host.dispatch("zeroclaw","studio","")
            install.assert_not_called()
            describe.return_value=dict(canInstall=True,tools="")
            host.dispatch("zeroclaw","studio","")
            install.assert_called_once_with("studio")

    def test_named_snapshots(self):
        row=dict(name="sandbox", status="Stopped", snapshots=[dict(name="clean")])
        with patch.object(host, "inventory", return_value=[row]), patch.object(host, "managed", return_value=True), patch.object(host,"inc") as inc, patch.object(host.shutil,"disk_usage") as disk:
            disk.return_value.free=24*2**30
            for op,label in (("snapshot-create","clean"),("snapshot-restore","unknown"),("snapshot-create","--select"),("snapshot-create","a/b")):
                with self.assertRaises(ValueError):
                    host.dispatch(op,"sandbox",label)
            for op,label in [("restore","clean"),("snapshot","named"),("snapshot-delete",""),("snapshot-delete","unknown")]:
                with self.assertRaises(ValueError):
                    host.dispatch(op,"sandbox",label)
            inc.assert_not_called()
            host.dispatch("snapshot-create","sandbox","another")
            inc.assert_called_once_with("snapshot","create","sandbox","another",timeout=75)
            host.dispatch("snapshot-restore","sandbox","clean")
            inc.assert_called_with("config","set","sandbox",host.ACCESS+"=0","security.nesting=false")
            host.dispatch("snapshot-delete","sandbox","clean")
            inc.assert_called_with("snapshot","delete","sandbox","clean",timeout=75)
            row["snapshots"]*=8
            with self.assertRaises(ValueError):
                host.dispatch("snapshot-create","sandbox","ninth")

    def test_usage_projection(self):
        row=dict(name="sandbox", status="Running", state=dict(memory=dict(usage=123), processes=42), config={"private":"excluded"})
        with patch.object(host,"inventory",return_value=[row]), patch.object(host,"managed",return_value=True), patch.object(host.shutil,"disk_usage",return_value=host.shutil.disk_usage("/")),patch.object(host,"run",return_value="service|2%|1GiB / 2GiB|12") as run:
            u=host.dispatch("usage","","")
            self.assertEqual(u["guests"],[dict(name="sandbox",status="Running",memory=123,tasks=42)])
            self.assertEqual(u["docker"][0]["cpu"],"2%")
            run.side_effect=OSError()
            self.assertIsNone(host.usage()["docker"])

    def test_mesh_origins(self):
        standard = host.STANDARD
        auth = "https://login.tailscale.com/a/abc"
        self.assertEqual(host.sign_in_url(auth, standard), auth)
        server = host.control_origin("https://Mesh.example.org:443/")
        self.assertEqual(server, "https://mesh.example.org")
        for bad in (auth, server+".evil.org/a", server+"@other.org/a", "http://mesh.example.org/a"):
            self.assertFalse(host.sign_in_url(bad, server))
        for bad in ("http://example.org", "https://a.localhost", server+"/a", server+":65536", server+"?key"):
            with self.assertRaises(ValueError):
                host.control_origin(bad)

    def test_mesh_actions(self):
        active = dict(state="Running", profiles=[dict(id="abcd", selected=True)])
        stopped = dict(active, state="Stopped")
        with patch.object(host, "mesh", side_effect=[active, stopped, stopped, active]), patch.object(host, "run") as run:
            host.dispatch("mesh-down", "pocket", "")
            run.assert_called_once_with(host.TS, host.TS_SOCKET, "down", timeout=8)
            host.dispatch("tailscale", "pocket", "")
            run.assert_called_with(host.TS, host.TS_SOCKET, "up", timeout=8)
        with patch.object(host, "mesh", return_value=active), patch.object(host, "run") as run:
            for option in ("abcd", "badc", "--list"):
                with self.assertRaises(ValueError):
                    host.dispatch("mesh-switch", "pocket", option)
            run.assert_not_called()
        pending = dict(state="NeedsLogin", server=host.STANDARD, url="https://login.tailscale.com/a/test")
        with patch.object(host, "mesh", side_effect=[active, pending]), patch.object(host, "run",
                side_effect=host.subprocess.TimeoutExpired("login", 9)) as run:
            self.assertEqual(host.dispatch("mesh-login", "pocket", host.STANDARD), pending)
            self.assertIn("--accept-dns=false", run.call_args.args)
            self.assertIn("--login-server="+host.STANDARD, run.call_args.args)

    def test_foreign_guests(self):
        with patch.object(host, "inventory", return_value=[]), patch.object(host, "inc") as inc:
            for name in ("pocket-dev", "lab-missing", "../../other", "--project"):
                for op in ("remove", "restore", "halt", "zeroclaw", "files", "boot"):
                    with self.assertRaises(ValueError):
                        host.dispatch(op, name, "")
            inc.assert_not_called()

    def test_environment_names(self):
        for name in ("a", "rin", "kubernetes-test", "lab-existing", "x" * 28):
            self.assertTrue(host.NAME.fullmatch(name))
        for name in ("", "-x", "3d", "bad/", "trailing-", "pocket-dev", "Rin", "x" * 29):
            self.assertFalse(host.NAME.fullmatch(name))
        row = dict(name="rin", type="container", profiles=[], status="Stopped",
                   expanded_config={"security.privileged":"false"},
                   expanded_devices={"root":{"pool":"development"}, "eth0":{"network":"pocketbr0"}})
        with patch.object(host,"inventory",return_value=[row]), patch.object(host,"inc") as inc:
            with self.assertRaises(ValueError):
                host.dispatch("remove", "rin", "")
            inc.assert_not_called()
        row["expanded_config"][host.TAG] = "1"
        self.assertTrue(host.managed(row))

    def test_guest_permissions(self):
        args = dict(action="open", token="a"*64, rows=24, cols=80)

        with patch.object(host, "Terminal") as term, patch.object(host, "inventory") as inventory:
            term.return_value.name = "lab-check"
            with self.assertRaises(ValueError):
                host.guest("pocket-dev", args)
            row = dict(name="lab-check", type="container", profiles=[], status="Running",
                       expanded_config={host.TAG:"1", "security.privileged":"false"},
                       expanded_devices={"root":{"pool":"development"}, "eth0":{"network":"pocketbr0"}})
            inventory.return_value = [row]
            with self.assertRaises(ValueError):
                host.guest("lab-check", args)
            term.assert_not_called()
            row["expanded_config"][host.ACCESS] = "1"
            self.assertTrue(host.guest("lab-check", args))
            with self.assertRaises(ValueError):
                host.guest("lab-other", dict(args, action="close"))
            with patch.object(host, "inc"):
                host.dispatch("disable-browser", "lab-check", "")
            self.assertFalse(host.sessions)
            term.return_value.close.assert_called_once()

    def test_unsafe_transfer(self):
        for name in ("relative", "/../etc", "/foo/./x", "//invalid", "/"):
            with self.assertRaises(ValueError):
                host.transfer("lab-check", "upload", dict(path=name))

    def test_mesh_running(self):
        with patch.object(host, "mesh", return_value={"state": "Running"}), patch.object(host, "run") as run:
            for op in ("install-mesh", "tailscale"):
                with self.assertRaises(ValueError):
                    host.dispatch(op, "pocket", "")
            run.assert_not_called()

    def test_development_workspace(self):
        host.subprocess.run(["/bin/sh", "-n", "-c", host.DEV_INSTALL], check=True)
        name = "lab-dev"
        row = dict(name=name, type="container", profiles=[], status="Running",
                   expanded_config={host.TAG:"1", "security.privileged":"false"},
                   expanded_devices={"root":{"pool":"development"}, "eth0":{"network":"pocketbr0"}})
        with patch.object(host, "inventory", return_value=[row]), patch.object(host, "inc") as inc, patch.object(host, "dev_status", return_value="available") as status:
            for op in ("enable-dev", "disable-dev", "dev-tools"):
                with self.assertRaises(ValueError):
                    host.dispatch(op, name, "")
            inc.assert_not_called()
            row["status"] = "Stopped"
            host.dispatch("enable-dev", name, "")
            inc.assert_called_with("config", "set", name, "security.nesting=true")
            row["expanded_config"]["security.nesting"] = "true"
            row["status"] = "Running"
            host.dispatch("dev-tools", name, "")
            self.assertEqual(inc.call_args.args[:5], ("exec", name, "-T", "--", "/usr/bin/systemd-run"))
            for state in ("existing", "ready", "installing", "unknown"):
                status.return_value = state
                with self.assertRaises(ValueError):
                    host.dispatch("dev-tools", name, "")
            status.return_value = "installing"
            with self.assertRaises(ValueError):
                host.dispatch("halt", name, "")
            row["status"] = "Stopped"
            host.dispatch("disable-dev", name, "")
            inc.assert_called_with("config", "set", name, "security.nesting=false")

    def test_comfy_actions(self):
        with patch.object(host, "comfy_status", return_value={"state":"healthy","cid":"fixed"}), patch.object(host,"run") as run:
            for op, name, option in (("comfy-install","pocket-comfyui",""), ("comfy-start","pocket-comfyui",""),
                                      ("comfy-stop","pocket-console",""), ("comfy-stop","pocket-comfyui","extra")):
                with self.assertRaises(ValueError):
                    host.dispatch(op, name, option)
            run.assert_not_called()
            host.dispatch("comfy-stop", "pocket-comfyui", "")
            run.assert_called_once_with(host.DOCKER, "stop", "-t", "20", "fixed", timeout=30)

    def test_limits_and_files(self):
        for bad in ("8GB;unsafe", "11-4-512", "1-21-512", "2-4-9999", "0-1-512", "2-4-512-browser"):
            with self.assertRaises(ValueError):
                host.limits(bad)
        self.assertEqual(host.limits("small"), host.limits("1-2-512"))
        self.assertEqual(host.limits("10-20-4096"),
                         ["limits.cpu=10", "limits.memory=20GiB", "limits.processes=4096"])
        with patch.object(host, "inc") as inc:
            with self.assertRaises(ValueError):
                host.files("lab-demo", "/etc/../root")
            inc.assert_not_called()
            inc.return_value = "d 4096 folder\0f 3 abc\0"
            self.assertEqual("folder", host.files("lab-demo", "/usr")[0]["name"])
            self.assertIn("65534", inc.call_args.args)

    def test_install_only_in_selected_guest(self):
        host.subprocess.run(["/bin/sh", "-n", "-c", host.ZERO_INSTALL], check=True)
        with patch.object(host.subprocess, "run") as run:
            self.assertTrue(host.install_zero("lab-demo"))
            run.assert_called_once()
            args = run.call_args.args[0]
            self.assertEqual(args[:5], [host.INCUS, "exec", "lab-demo", "-T", "--"])
            self.assertNotIn("pocket-dev", " ".join(args))
            self.assertIn("zeroclaw-labs/zeroclaw/master/install.sh", args[-1])
            self.assertIn("--prebuilt", args[-1])
            self.assertIn("--skip-quickstart", args[-1])
            self.assertIn("ln -T ", args[-1])
            self.assertTrue(run.call_args.kwargs["check"])
            run.side_effect = host.subprocess.CalledProcessError(1, args)
            with self.assertRaises(host.subprocess.CalledProcessError):
                host.install_zero("lab-demo")


    def test_service_boundaries(self):
        with patch.object(host, "run") as run:
            for target in ("gdm", "ssh", "kb_service", "pocket-dev", "docker", "--all"):
                with self.assertRaises(ValueError):
                    host.dispatch("service-stop", target, "")
            run.assert_not_called()
        active = {name: (name, "running") for name in host.VAULT}
        stopped = {name: (name, "exited") for name in host.VAULT}
        with patch.object(host, "service_containers", side_effect=[active, stopped, stopped, active]), patch.object(host, "run") as run:
            self.assertTrue(host.dispatch("service-stop", "vault", ""))
            run.assert_called_once_with(host.DOCKER, "stop", "-t", "30", *reversed(host.VAULT), timeout=81)
            run.reset_mock()
            self.assertTrue(host.dispatch("service-start", "vault", ""))
            run.assert_called_once_with(host.DOCKER, "start", *host.VAULT, timeout=55)
        with patch.object(host, "service_containers", return_value={}), patch.object(host, "run") as run:
            with self.assertRaises(ValueError):
                host.dispatch("service-stop", "vault", "")
            run.assert_not_called()

    def test_usb_gate(self):
        info = {"Name": "/" + host.UPLOAD, "Id": "a"*64,
                "Config": {"Env": ["BIND_ADDRESS="+"172.22.4.1", "PORT=18433"]},
                "State": {"Status": "exited"},
                "HostConfig": {"NetworkMode": "host", "RestartPolicy": {"Name": "no"}}}
        with patch.object(host.os.path, "ismount", return_value=True), patch.object(host.Path, "is_socket", return_value=True), patch.object(host,"usb_address",return_value="172.22.4.1"), patch.object(host, "usb_ready", autospec=True) as ready, patch.object(host, "run") as run:
            for connected, state, command in [(False, "exited", None), (False, "running", "stop"),
                                              (True, "exited", "start"), (True, "running", None)]:
                info["State"]["Status"] = state
                ready.return_value = connected
                run.reset_mock()
                run.side_effect = [host.UPLOAD, host.json.dumps([info]), ""]
                host.uploader_gate()
                self.assertEqual(run.call_count, 3 if command else 2)
                if command:
                    self.assertEqual(run.call_args.args[1], command)
                    self.assertEqual(run.call_args.args[-1], info["Id"])
            info["Config"]["Env"][0] = "BIND_ADDRESS=0.0.0.0"
            run.side_effect = [host.UPLOAD, host.json.dumps([info])]
            with self.assertRaises(ValueError):
                host.uploader_gate()

    def test_usb_configuration(self):
        for value in ["0.0.0.0", "172.22.4.2", "127.0.0.1", "8.8.8.1", "172.22.4.1"]:
            with patch.object(Path,"read_text",return_value=host.json.dumps(dict(usb_address=value))):
                self.assertEqual(host.usb_address(), value if value=="172.22.4.1" else "")

    def test_usb_address_and_link_required(self):
        for name, flags, address, result in [
                ("usb0", ["LOWER_UP"], "172.22.4.1", True),
                ("usb0", [], "172.22.4.1", False),
                ("wlan0", ["LOWER_UP"], "172.22.4.1", False),
                ("usb0", ["LOWER_UP"], "192.168.1.1", False)]:
            item = dict(ifname=name, flags=flags, addr_info=[{"local": address}])
            with patch.object(host, "run", return_value=host.json.dumps([item])):
                self.assertEqual(host.usb_ready("172.22.4.1"), result)


if __name__ == "__main__":
    unittest.main()
