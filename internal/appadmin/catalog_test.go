package appadmin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The credential values used here are the shapes of real ones, not real
// ones. No device key ever appears in this file.
var (
	openWebUICredentials = map[string]string{
		CredentialOpenAIKey:   "sk-live-abcdef",
		CredentialWebUISecret: "webui-secret-value",
	}
	tailscaleCredentials = map[string]string{
		CredentialTailscaleAuthKey: "tskey-auth-0123456789",
	}
)

func TestTheCatalogDescribesEveryApp(t *testing.T) {
	apps := Catalog()
	if len(apps) == 0 {
		t.Fatal("the catalog must not be empty")
	}
	byID := map[string]App{}
	for _, app := range apps {
		byID[app.ID] = app
	}
	for _, want := range []string{"open-webui", "tailscale"} {
		if _, ok := byID[want]; !ok {
			t.Errorf("the catalog must offer %q", want)
		}
	}
	for _, app := range apps {
		if app.Name == "" {
			t.Errorf("the app %q has no name", app.ID)
		}
		if app.Summary == "" {
			t.Errorf("the app %q has no summary", app.ID)
		}
		if app.Image == "" {
			t.Errorf("the app %q has no image", app.ID)
		}
		if app.MemoryLimitBytes <= 0 {
			t.Errorf("the app %q has no memory limit", app.ID)
		}
		if app.CPULimit <= 0 {
			t.Errorf("the app %q has no cpu limit", app.ID)
		}
	}
}

func TestTheCatalogNamesTheCredentialsTheCallerMustSupply(t *testing.T) {
	byID := map[string]App{}
	for _, app := range Catalog() {
		byID[app.ID] = app
	}
	got := byID["open-webui"].Credentials
	if len(got) != 2 || got[0] != CredentialOpenAIKey || got[1] != CredentialWebUISecret {
		t.Errorf("open-webui asks for %v, want the gateway key and the session secret", got)
	}
	got = byID["tailscale"].Credentials
	if len(got) != 1 || got[0] != CredentialTailscaleAuthKey {
		t.Errorf("tailscale asks for %v, want the auth key", got)
	}
}

func TestTheCatalogNeverEchoesACredentialValue(t *testing.T) {
	// Build both apps first, so that a value that leaked into the catalog
	// would have had the chance to.
	if _, err := BuildCompose("open-webui", BuildOptions{Credentials: openWebUICredentials}); err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	if _, err := BuildCompose("tailscale", BuildOptions{Credentials: tailscaleCredentials}); err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	listing, err := json.Marshal(Catalog())
	if err != nil {
		t.Fatalf("encoding the catalog: %v", err)
	}
	for _, secret := range []string{"sk-live-abcdef", "webui-secret-value", "tskey-auth-0123456789"} {
		if strings.Contains(string(listing), secret) {
			t.Errorf("the catalog carries the credential value %q", secret)
		}
	}
}

func TestOpenWebUIProducesAValidComposeFile(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{Credentials: openWebUICredentials})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	spec := parseServices(t, text)["open-webui"]

	if got := spec["image"]; got != OpenWebUIImage {
		t.Errorf("the image is %v, want %q", got, OpenWebUIImage)
	}
	if got := spec["network_mode"]; got != "host" {
		t.Errorf("the network mode is %v, want host", got)
	}
	if got := spec["restart"]; got != "unless-stopped" {
		t.Errorf("the restart policy is %v, want unless-stopped", got)
	}
	if got := spec["container_name"]; got != "wa-open-webui" {
		t.Errorf("the container is named %v, want wa-open-webui", got)
	}
	if _, ok := spec["ports"]; ok {
		t.Error("a host network container must not publish a port")
	}
}

func TestOpenWebUIPointsAtTheConsoleGatewayOnLoopback(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{Credentials: openWebUICredentials})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	environment := parseServices(t, text)["open-webui"]["environment"].(map[string]any)

	if environment["OPENAI_API_BASE_URL"] != DefaultGatewayBaseURL {
		t.Errorf("the gateway is %v, want %q", environment["OPENAI_API_BASE_URL"], DefaultGatewayBaseURL)
	}
	if environment["OPENAI_API_KEY"] != openWebUICredentials[CredentialOpenAIKey] {
		t.Error("the gateway key was not handed to the app")
	}
	if environment["WEBUI_SECRET_KEY"] != openWebUICredentials[CredentialWebUISecret] {
		t.Error("the session secret was not handed to the app")
	}
	if environment["ENABLE_OLLAMA_API"] != "false" {
		t.Error("the app must not reach for an ollama endpoint")
	}
	if environment["PORT"] != "8080" {
		t.Errorf("the port is %v, want 8080", environment["PORT"])
	}
}

func TestOpenWebUIKeepsItsDataUnderTheDataRoot(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{Credentials: openWebUICredentials})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	volumes := parseServices(t, text)["open-webui"]["volumes"].([]string)
	if len(volumes) != 1 {
		t.Fatalf("the app has %d volumes, want 1", len(volumes))
	}
	if volumes[0] != "/data/backend/ainode-apps/open-webui:/app/backend/data" {
		t.Errorf("the volume is %q, want the app's own directory under the data root", volumes[0])
	}
}

func TestTailscaleProducesAValidComposeFile(t *testing.T) {
	text, err := BuildCompose("tailscale", BuildOptions{Credentials: tailscaleCredentials})
	if err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	spec := parseServices(t, text)["tailscale"]

	if spec["image"] != TailscaleImage {
		t.Errorf("the image is %v, want %q", spec["image"], TailscaleImage)
	}
	if spec["network_mode"] != "host" {
		t.Errorf("the network mode is %v, want host", spec["network_mode"])
	}
	if spec["container_name"] != "wa-tailscale" {
		t.Errorf("the container is named %v, want wa-tailscale", spec["container_name"])
	}
	caps := spec["cap_add"].([]string)
	if len(caps) != 2 || caps[0] != "NET_ADMIN" || caps[1] != "SYS_ADMIN" {
		t.Errorf("the added capabilities are %v, want NET_ADMIN and SYS_ADMIN", caps)
	}
	opts := spec["security_opt"].([]string)
	if len(opts) != 1 || opts[0] != "no-new-privileges:true" {
		t.Errorf("the security options are %v, want no-new-privileges", opts)
	}
	if _, ok := spec["ports"]; ok {
		t.Error("a host network container must not publish a port")
	}
}

func TestTailscaleKeepsItsStateUnderTheDataRoot(t *testing.T) {
	text, err := BuildCompose("tailscale", BuildOptions{Credentials: tailscaleCredentials})
	if err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	spec := parseServices(t, text)["tailscale"]
	environment := spec["environment"].(map[string]any)
	volumes := spec["volumes"].([]string)

	if environment["TS_AUTHKEY"] != tailscaleCredentials[CredentialTailscaleAuthKey] {
		t.Error("the auth key was not handed to the app")
	}
	if environment["TS_STATE"] != TailscaleStateDir {
		t.Errorf("the state directory is %v, want %q", environment["TS_STATE"], TailscaleStateDir)
	}
	if !strings.Contains(environment["TS_EXTRA_ARGS"].(string), "--accept-dns=false") {
		t.Errorf("the extra arguments are %v, want the dns default", environment["TS_EXTRA_ARGS"])
	}
	if len(volumes) != 1 || volumes[0] != "/data/backend/ainode-apps/tailscale:/var/lib/tailscale" {
		t.Errorf("the volumes are %v, want the app's own state directory", volumes)
	}
}

func TestAMissingCredentialIsRefused(t *testing.T) {
	if _, err := BuildCompose("open-webui", BuildOptions{Credentials: map[string]string{
		CredentialOpenAIKey: "sk-live-abcdef",
	}}); err == nil {
		t.Error("open-webui without its session secret must be refused")
	}
	if _, err := BuildCompose("open-webui", BuildOptions{}); err == nil {
		t.Error("open-webui without any credential must be refused")
	}
	if _, err := BuildCompose("tailscale", BuildOptions{}); err == nil {
		t.Error("tailscale without its auth key must be refused")
	}
}

func TestAnUnknownAppIsRefused(t *testing.T) {
	_, err := BuildCompose("something-else", BuildOptions{Credentials: openWebUICredentials})
	if err == nil {
		t.Fatal("an unknown app must be refused")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("the error is %v, want an invalid request error", err)
	}
}

func TestARelativeDataRootIsRefused(t *testing.T) {
	_, err := BuildCompose("open-webui", BuildOptions{
		Credentials: openWebUICredentials,
		DataRoot:    "apps",
	})
	if err == nil {
		t.Fatal("a relative data root must be refused")
	}
}

func TestTheDataRootLandsInTheVolume(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{
		Credentials: openWebUICredentials,
		DataRoot:    "/data/backend/ainode-apps/extra",
	})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	if !strings.Contains(text, "/data/backend/ainode-apps/extra/open-webui:/app/backend/data") {
		t.Errorf("the data root did not land in the volume:\n%s", text)
	}
}

func TestADataRootOutsideTheAppStateAreaIsRefused(t *testing.T) {
	// The volume source is a host path. A root from anywhere else on the
	// device would let a caller bind-mount an arbitrary directory into a
	// container that runs on the host network.
	for _, root := range []string{"/etc", "/data/backend", "/data/backend/other-apps", "/"} {
		if _, err := BuildCompose("open-webui", BuildOptions{
			Credentials: openWebUICredentials,
			DataRoot:    root,
		}); err == nil {
			t.Errorf("the data root %q must be refused", root)
		}
	}
}

func TestADataRootCannotClimbOutOfTheAppStateArea(t *testing.T) {
	if _, err := BuildCompose("open-webui", BuildOptions{
		Credentials: openWebUICredentials,
		DataRoot:    "/data/backend/ainode-apps/../../etc",
	}); err == nil {
		t.Fatal("a data root that climbs out must be refused")
	}
}

func TestACredentialThatIsTooShortToBeRedactedIsRefused(t *testing.T) {
	// A value that short would not be taken out of a message, because a
	// redaction of a very short string would replace it everywhere. The
	// value is refused instead, so the promise holds.
	if _, err := BuildCompose("tailscale", BuildOptions{
		Credentials: map[string]string{CredentialTailscaleAuthKey: "abc"},
	}); err == nil {
		t.Fatal("a credential that is too short must be refused")
	}
}

func TestACredentialValueAppearsOnlyWhereTheCallerPassedIt(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{Credentials: openWebUICredentials})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	if got := strings.Count(text, openWebUICredentials[CredentialWebUISecret]); got != 1 {
		t.Errorf("the session secret appears %d times, want once", got)
	}
	if got := strings.Count(text, openWebUICredentials[CredentialOpenAIKey]); got != 1 {
		t.Errorf("the gateway key appears %d times, want once", got)
	}
}

func TestTheComposeFileIsTheSameEveryTime(t *testing.T) {
	first, err := BuildCompose("tailscale", BuildOptions{Credentials: tailscaleCredentials})
	if err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	second, err := BuildCompose("tailscale", BuildOptions{Credentials: tailscaleCredentials})
	if err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	if first != second {
		t.Error("the same app must produce the same compose file every time")
	}
}

func TestTheServiceIDIsUsedInTheComposeFile(t *testing.T) {
	text, err := BuildCompose("tailscale", BuildOptions{
		ServiceID:   "my-tailscale",
		Credentials: tailscaleCredentials,
	})
	if err != nil {
		t.Fatalf("building tailscale: %v", err)
	}
	if !strings.Contains(text, "container_name: \"wa-my-tailscale\"") {
		t.Errorf("the container does not follow the service id:\n%s", text)
	}
	if !strings.Contains(text, "/data/backend/ainode-apps/my-tailscale:/var/lib/tailscale") {
		t.Errorf("the volume does not follow the service id:\n%s", text)
	}
}

func TestTheGatewayAddressCanBeChosen(t *testing.T) {
	text, err := BuildCompose("open-webui", BuildOptions{
		Credentials:    openWebUICredentials,
		GatewayBaseURL: "http://127.0.0.1:9000/v1",
	})
	if err != nil {
		t.Fatalf("building open-webui: %v", err)
	}
	if !strings.Contains(text, "OPENAI_API_BASE_URL: \"http://127.0.0.1:9000/v1\"") {
		t.Errorf("the gateway address did not land in the file:\n%s", text)
	}
}

func TestTheAppsThatChangeTheNetworkAreMarked(t *testing.T) {
	byID := map[string]App{}
	for _, app := range Catalog() {
		byID[app.ID] = app
	}
	if !byID["tailscale"].NetworkAffects {
		t.Error("tailscale changes how the device is reached and must be marked")
	}
	if byID["open-webui"].NetworkAffects {
		t.Error("open-webui does not change the network and must not be marked")
	}
}

func TestNewSecretIsLongAndDifferentEveryTime(t *testing.T) {
	first, err := NewSecret()
	if err != nil {
		t.Fatalf("generating a secret: %v", err)
	}
	second, err := NewSecret()
	if err != nil {
		t.Fatalf("generating a secret: %v", err)
	}
	if len(first) < 40 {
		t.Errorf("the secret is %d characters long, want at least 40", len(first))
	}
	if first == second {
		t.Error("two secrets must not be the same")
	}
}

// parseServices reads a compose file back into a plain structure, for the
// assertions above.
func parseServices(t *testing.T, text string) map[string]map[string]any {
	t.Helper()
	doc, err := parseComposeYAML(text)
	if err != nil {
		t.Fatalf("reading the compose file back: %v", err)
	}
	value, ok := doc.get("services")
	if !ok {
		t.Fatal("the compose file has no services section")
	}
	services, ok := value.(*composeMapping)
	if !ok {
		t.Fatal("the services section is not a mapping")
	}
	out := map[string]map[string]any{}
	for _, name := range services.keys {
		spec, ok := services.get(name)
		if !ok {
			continue
		}
		mapping, ok := spec.(*composeMapping)
		if !ok {
			t.Fatalf("the service %q is not a mapping", name)
		}
		plain := map[string]any{}
		for _, key := range mapping.keys {
			item, _ := mapping.get(key)
			plain[key] = plainValue(item)
		}
		out[name] = plain
	}
	return out
}

// plainValue turns a compose value into a plain Go value.
func plainValue(value any) any {
	switch typed := value.(type) {
	case *composeMapping:
		out := map[string]any{}
		for _, key := range typed.keys {
			item, _ := typed.get(key)
			out[key] = plainValue(item)
		}
		return out
	case []string:
		return typed
	default:
		return value
	}
}
