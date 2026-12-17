package appadmin

import (
	"strings"
	"testing"
)

func TestPrivateCredentialFilePreservesDataAndContainsNoSecrets(t *testing.T) {
	raw, e := BuildCompose("open-webui", BuildOptions{CredentialFile: "/data/backend/pocket-console/private/open-webui.json"})
	if e != nil {
		t.Fatal(e)
	}
	doc, e := parseComposeYAML(raw)
	if e != nil {
		t.Fatal(e)
	}
	sv, _ := doc.get("services")
	sp, _ := sv.(*composeMapping).get("open-webui")
	ev, _ := sp.(*composeMapping).get("environment")
	env := ev.(*composeMapping)
	for _, key := range []string{"OPENAI_API_KEY", "WEBUI_SECRET_KEY"} {
		if _, ok := env.get(key); ok {
			t.Fatalf("secret environment entry retained: %s", key)
		}
	}
	for _, value := range []string{"/data/backend/ainode-apps/open-webui:/app/backend/data", "/data/backend/pocket-console/private/open-webui.json:/run/pocket-console/open-webui.json:ro", "python3", "start.sh"} {
		if !strings.Contains(raw, value) {
			t.Fatalf("missing safe runtime configuration %s", value)
		}
	}
	for _, bad := range []BuildOptions{{CredentialFile: "/etc/passwd"}, {CredentialFile: "/data/backend/pocket-console/private/../device-key"}, {CredentialFile: "/data/backend/pocket-console/private/open-webui.json", Credentials: map[string]string{CredentialOpenAIKey: "secret-never-copy"}}} {
		if _, e := BuildCompose("open-webui", bad); e == nil {
			t.Fatal("unsafe file or mixed credentials accepted")
		}
	}
}

func TestVerificationPortCannotUseDashboardOrConsolePorts(t *testing.T) {
	for _, port := range []int{8430, 8431, 80, -1} {
		if _, e := BuildCompose("open-webui", BuildOptions{CredentialFile: "/data/backend/pocket-console/private/open-webui.json", Port: port}); e == nil {
			t.Errorf("unsafe app port accepted %d", port)
		}
	}
	raw, e := BuildCompose("open-webui", BuildOptions{ServiceID: "pocket-console-webui-check", DataRoot: "/data/backend/pocket-console/app-tests", CredentialFile: "/data/backend/pocket-console/private/open-webui.json", Port: 8081})
	if e != nil || !strings.Contains(raw, "8081") || !strings.Contains(raw, "/app-tests/pocket-console-webui-check:/app/backend/data") {
		t.Fatal("verification instance not independent", e)
	}
}
