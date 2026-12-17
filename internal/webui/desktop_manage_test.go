package webui

import "testing"

func TestDesktopBoundaries(t *testing.T) {
	for _, id := range []string{"pocket-dev", "lab-../../x", "lab-a/other", "--help", "lab-a\n", "lab-test;"} {
		if validChange("remove", id, "") {
			t.Fatal(id)
		}
	}
	if validChange("exec", "lab-new", "") || validChange("create", "lab-test", "host") || validChange("install", "../console", "") || !validChange("create", "lab-test", "small") {
		t.Fatal("host command validation")
	}
}

func TestHostServiceBoundaries(t *testing.T) {
	for _, op := range []string{"service-start", "service-stop"} {
		for _, id := range []string{"residency", "hindsight", "vault"} {
			if !validChange(op, id, "") || validChange(op, id, "--force") {
				t.Fatal(id)
			}
		}
		for _, id := range []string{"gdm", "ssh", "docker", "kb_service", "pocket", "vault;reboot"} {
			if validChange(op, id, "") {
				t.Fatal(id)
			}
		}
	}
}

func TestMeshBoundaries(t *testing.T) {
	for _, server := range []string{"http://example.org", "https://example.org?key", "https://a.localhost", "https://a.org:65536", "https://example.org:0", "https://me@example.org", "https://127.0.0.1"} {
		if validChange("mesh-login", "pocket", server) {
			t.Fatal(server)
		}
	}
	if !validChange("mesh-login", "pocket", "https://mesh.example.org:8443") || !validChange("mesh-switch", "pocket", "af01") || validChange("mesh-switch", "pocket", "--help") || validChange("mesh-down", "pocket", "extra") {
		t.Fatal("network controls")
	}
}

func TestEnvironmentLimits(t *testing.T) {
	for _, size := range []string{"small", "medium", "large", "1-2-512", "6-12-2048", "10-20-4096"} {
		if !validChange("create", "lab-test", size+"-browser") || !validChange("resize", "lab-test", size) || validChange("resize", "lab-test", size+"-browser") {
			t.Fatal(size)
		}
	}
	for _, bad := range []string{"11-12-512", "1-21-512", "1-2-5000", "0-2-512", "1-2-512-browser-browser", "1-2-512\n"} {
		if validChange("create", "lab-test", bad) || validChange("resize", "lab-test", bad) {
			t.Fatal(bad)
		}
	}
}

func TestDevelopmentWorkspace(t *testing.T) {
	for _, opt := range []string{"4-8-2048-dev", "4-8-2048-dev-browser"} {
		if !validChange("create", "lab-test", opt) || validChange("resize", "lab-test", opt) {
			t.Fatal(opt)
		}
	}
	for _, opt := range []string{"small-browser-dev", "small-dev-dev", "large-privileged", "large-dev-browser-dev"} {
		if validChange("create", "lab-test", opt) {
			t.Fatal(opt)
		}
	}
	for _, op := range []string{"enable-dev", "disable-dev", "dev-tools"} {
		if !validChange(op, "lab-test", "") || validChange(op, "pocket-dev", "") || validChange(op, "lab-test", "other") {
			t.Fatal(op)
		}
	}
}

func TestComfyManagement(t *testing.T) {
	for _, op := range []string{"comfy-start", "comfy-stop", "comfy-install"} {
		if !validChange(op, "pocket-comfyui", "") || validChange(op, "pocket-console", "") || validChange(op, "pocket-comfyui", "image") {
			t.Fatal(op)
		}
	}
}

func TestEnvironmentNames(t *testing.T) {
	for _, name := range []string{"a", "rin", "kubernetes-test", "lab-existing", "abcdefghijklmnopqrstuvwxyz12"} {
		if !validChange("create", name, "small") || !validChange("boot", name, "") {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"", "-x", "3d", "bad/", "trailing-", "pocket-dev", "Rin", "abcdefghijklmnopqrstuvwxyz123"} {
		if validEnvID(name) {
			t.Fatal(name)
		}
	}
}

func TestSnapshotNames(t *testing.T) {
	for _, op := range []string{"snapshot", "restore"} {
		if !validChange(op, "sandbox", "") || validChange(op, "sandbox", "before-update") {
			t.Fatal(op)
		}
	}
	for _, op := range []string{"snapshot-create", "snapshot-restore", "snapshot-delete"} {
		if !validChange(op, "sandbox", "before-update") || validChange(op, "sandbox", "") {
			t.Fatal(op)
		}
		for _, name := range []string{"--force", "a/b", "pocket-dev", "a\n", "UPPER"} {
			if validChange(op, "sandbox", name) {
				t.Fatal(name)
			}
		}
	}
}

func TestZeroClawTargets(t *testing.T) {
	for _, op := range []string{"zero-install", "zero-start", "zero-stop"} {
		if !validChange(op, "pocket-zeroclaw", "") || validChange(op, "lab-test", "") || validChange(op, "pocket-zeroclaw", "other-image") {
			t.Fatal(op)
		}
	}
	if !validChange("zeroclaw", "studio", "") || validChange("zeroclaw", "pocket-dev", "") || validChange("zeroclaw", "studio", "image") {
		t.Fatal("guest CLI scope")
	}
}
