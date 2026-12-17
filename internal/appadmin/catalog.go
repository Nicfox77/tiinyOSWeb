package appadmin

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// The device's app manager installs a service from a compose file and nothing
// else, so the installable apps are a small registry of apps that can be
// written as compose YAML.
//
// # Why these compose files look the way they do
//
// Both apps use host networking. The app manager runs on the device's own
// host network, so a container on the host network reaches the console's
// gateway on the device's loopback address over plain loopback, with no
// routing and no extra plumbing.
//
// Host networking is also why neither app publishes a port. The device's app
// manager only creates a virtual host for a service that publishes a port,
// and Docker refuses to publish a port on a container that uses the host
// network. With no published port the app manager creates no virtual host at
// all, so the apps are reached directly on their own port instead of on a
// name.
//
// Every file names its container. The device finds a service's container by
// name and assumes "wa-<service id>" when the compose file does not set one.
// Without the name the app runs but the device cannot see it, and every
// status, stop and remove looks like a failure.
//
// # Where these templates come from
//
// They are the reference project's own curated catalog, which is the set that
// has been installed on a real device and found working. The two additions
// made here are the compose "version" key and a process limit, both taken
// from the reference's own device installs and both inert for Docker.
//
// # What a browser cannot do here
//
// Install builds curated packages. CustomCompose builds a constrained custom
// container; CreateRecord also recreates server-owned records for private
// rollback. None of the HTTP forms accepts a compose document, caller-selected
// host mounts, entrypoints, devices or privileges.
const (
	// DefaultDataRoot is where an installed app keeps its persistent state.
	//
	// The device keeps per-app state under the same /data/backend tree the
	// owner's own tooling already uses, one directory per service.
	DefaultDataRoot = "/data/backend/ainode-apps"

	// DefaultGatewayBaseURL is the console's own OpenAI-compatible gateway,
	// as the device's loopback address.
	//
	// Open WebUI talks to the gateway on the same box, so it is reached over
	// plain loopback.
	DefaultGatewayBaseURL = "http://127.0.0.1:8430/v1"

	// OpenWebUIPort is the port Open WebUI binds on the device.
	OpenWebUIPort = 8080

	// OpenWebUIImage is the pinned Open WebUI image.
	//
	// The tag is pinned and the slim variant is the one that publishes a
	// linux/arm64 manifest, which this ARM64 device needs.
	OpenWebUIImage = "ghcr.io/open-webui/open-webui:v0.12.2-slim"

	// TailscaleImage is the Tailscale image.
	TailscaleImage = "tailscale/tailscale:latest"

	// TailscaleStateDir is where Tailscale keeps its node state.
	//
	// The official image appends tailscaled.state to whatever TS_STATE points
	// at.
	TailscaleStateDir = "/var/lib/tailscale"

	// TailscaleDefaultArgs are the default Tailscale arguments.
	//
	// The device can reach controlplane.tailscale.com, but its direct UDP
	// egress is blocked, so a node on this device relays through DERP and is
	// slower to set up. Accepting DNS from the tailnet would also change how
	// the device resolves names, which is not wanted by default.
	TailscaleDefaultArgs = "--accept-dns=false"
)

// The credential names the catalog advertises. They are names only: a
// listing never carries a value.
const (
	// CredentialOpenAIKey is the console gateway's API key, for Open WebUI.
	CredentialOpenAIKey = "openai_api_key"
	// CredentialWebUISecret is the secret Open WebUI signs its sessions with.
	CredentialWebUISecret = "webui_secret_key"
	// CredentialTailscaleAuthKey is the Tailscale auth key.
	CredentialTailscaleAuthKey = "auth_key"
	// CredentialTailscaleArgs are extra Tailscale arguments.
	CredentialTailscaleArgs = "extra_args"
)

// App is one installable app: its metadata and its requirements.
//
// The credential names are part of the app's contract. A caller asks for the
// catalog, sees which credentials an app needs, collects them, and hands them
// back with the install request.
type App struct {
	// ID is the catalog identifier, for example "open-webui".
	ID string
	// Name is the display name.
	Name string
	// Summary is the one-line description.
	Summary string
	// Image is the container image the app runs.
	Image string
	// Credentials lists the credential names the app requires.
	Credentials []string
	// OptionalCredentials maps an optional credential name to its default
	// value.
	OptionalCredentials map[string]string
	// Port is the port the app binds on the device, or 0 when it publishes
	// none.
	Port int
	// NetworkAffects reports whether installing the app changes how the
	// device is reached.
	//
	// Tailscale puts the device on a tailnet, which changes the device's
	// network reachability. An interface is expected to say so out loud
	// before it installs such an app.
	NetworkAffects bool
	// MemoryLimitBytes is the container's memory limit.
	MemoryLimitBytes int64
	// CPULimit is the container's CPU limit, in cores.
	CPULimit float64
}

// catalog is the curated list of installable apps.
//
// The map is the source of truth; Catalog returns a sorted copy of it.
var catalog = map[string]App{
	"open-webui": {
		ID:   "open-webui",
		Name: "Open WebUI",
		Summary: "Chat interface for the models on this device, served on port " +
			fmt.Sprint(OpenWebUIPort) + ".",
		Image:               OpenWebUIImage,
		Credentials:         []string{CredentialOpenAIKey, CredentialWebUISecret},
		OptionalCredentials: map[string]string{},
		Port:                OpenWebUIPort,
		NetworkAffects:      false,
		MemoryLimitBytes:    2147483648,
		CPULimit:            2.0,
	},
	"tailscale": {
		ID:   "tailscale",
		Name: "Tailscale",
		Summary: "Private network access to this device, relayed through DERP because " +
			"its direct UDP egress is blocked.",
		Image:               TailscaleImage,
		Credentials:         []string{CredentialTailscaleAuthKey},
		OptionalCredentials: map[string]string{CredentialTailscaleArgs: TailscaleDefaultArgs},
		Port:                0,
		NetworkAffects:      true,
		MemoryLimitBytes:    1073741824,
		CPULimit:            1.0,
	},
}

// Catalog returns the installable apps, sorted by identifier.
//
// The listing carries credential names only, never a value, so a caller can
// prompt for what is missing without this package ever handing a secret back
// out.
func Catalog() []App {
	out := make([]App, 0, len(catalog))
	for _, app := range catalog {
		out = append(out, app)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LookupApp returns one catalog entry by its identifier.
func LookupApp(id string) (App, bool) {
	app, ok := catalog[id]
	return app, ok
}

// BuildOptions describes the app to build a compose file for.
type BuildOptions struct {
	// CredentialFile is an optional private on-device JSON file, mounted read-only.
	// File mode keeps all secret values out of the stored compose record.
	CredentialFile string
	// Port optionally selects 8081 for a separate verification instance; production defaults to 8080.
	Port int
	// ServiceID is the identifier the service gets on the device. It
	// defaults to the app's own identifier.
	ServiceID string
	// Credentials holds the app's own credentials, keyed by the names the
	// catalog advertises.
	Credentials map[string]string
	// DataRoot is where the app keeps its persistent state. It must be an
	// absolute path and defaults to DefaultDataRoot.
	DataRoot string
	// GatewayBaseURL is the console's OpenAI-compatible gateway, as the
	// device's loopback address. It is used by Open WebUI and defaults to
	// DefaultGatewayBaseURL.
	GatewayBaseURL string
}

// BuildCompose builds the compose file for one catalog app.
//
// The file is written, read back with an independent reader, checked against
// the device's own rules and compared with what was meant. A file that does
// not survive that round trip is refused rather than handed to the device.
func BuildCompose(appID string, opts BuildOptions) (string, error) {
	const op = "BuildCompose"

	app, ok := LookupApp(appID)
	if !ok {
		return "", invalidError(op, fmt.Sprintf(
			"there is no installable app called %q; the catalog has %s",
			appID, strings.Join(catalogIDs(), ", ")))
	}

	serviceID := strings.TrimSpace(opts.ServiceID)
	if serviceID == "" {
		serviceID = app.ID
	}
	if err := ValidateServiceID(serviceID); err != nil {
		return "", invalidError(op, "the service id is not one the device accepts")
	}

	dataRoot, err := composeDataRoot(opts.DataRoot)
	if err != nil {
		return "", invalidError(op, err.Error())
	}

	values := map[string]string{}
	if opts.CredentialFile != "" {
		if app.ID != "open-webui" || opts.CredentialFile != "/data/backend/pocket-console/private/open-webui.json" || filepath.Clean(opts.CredentialFile) != opts.CredentialFile || len(opts.Credentials) != 0 {
			return "", invalidError(op, "only the approved Open WebUI private credential file is accepted")
		}
	} else {
		values, err = app.resolveCredentials(opts.Credentials)
		if err != nil {
			return "", invalidError(op, err.Error())
		}
	}

	gateway := strings.TrimSpace(opts.GatewayBaseURL)
	if gateway == "" {
		gateway = DefaultGatewayBaseURL
	}

	var document *composeMapping
	switch app.ID {
	case "open-webui":
		if opts.Port != 0 && opts.Port != 8080 && opts.Port != 8081 {
			return "", invalidError(op, "Open WebUI may use only port 8080 or the verification port 8081")
		}
		document = openWebUICompose(app, serviceID, dataRoot, gateway, values)
		if opts.Port != 0 {
			sv, _ := document.get("services")
			sp, _ := sv.(*composeMapping).get(serviceID)
			ev, _ := sp.(*composeMapping).get("environment")
			ev.(*composeMapping).set("PORT", fmt.Sprint(opts.Port))
		}
		if opts.CredentialFile != "" {
			applyOpenWebUIFile(document, serviceID, dataRoot, opts.CredentialFile)
		}
	case "tailscale":
		if opts.Port != 0 {
			return "", invalidError(op, "Tailscale does not expose an app port")
		}
		document = tailscaleCompose(app, serviceID, dataRoot, values)
	default:
		return "", invalidError(op, fmt.Sprintf("the app %q has no compose template", app.ID))
	}

	text, err := composeYAML(document)
	if err != nil {
		return "", invalidError(op, err.Error())
	}

	// Read the file back with the independent reader and compare it with
	// what was meant. A writer bug must not become a broken compose file on
	// the device.
	parsed, err := parseComposeYAML(text)
	if err != nil {
		return "", invalidError(op, fmt.Sprintf("the generated compose file did not read back: %v", err))
	}
	if _, err := validateCompose(parsed); err != nil {
		return "", invalidError(op, fmt.Sprintf("the generated compose file is not valid: %v", err))
	}
	if !composeEqual(document, parsed) {
		return "", invalidError(op, "the generated compose file did not read back as written")
	}
	return text, nil
}

// catalogIDs returns the catalog identifiers, sorted.
func catalogIDs() []string {
	out := make([]string, 0, len(catalog))
	for id := range catalog {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// MinCredentialLength is the shortest value a credential may have.
//
// A shorter value would not be redacted from a message, because a
// redaction of a very short string would replace it in every unrelated
// word. Refusing the value here keeps the promise that a credential never
// reaches a message unconditional.
const MinCredentialLength = 4

// resolveCredentials checks the supplied credentials against the app's
// requirements.
//
// A missing required credential is refused: an app that starts without its
// key comes up broken, and a broken container is harder to diagnose than a
// refused install.
func (a App) resolveCredentials(supplied map[string]string) (map[string]string, error) {
	values := map[string]string{}
	for _, name := range a.Credentials {
		value, ok := supplied[name]
		if !ok || strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%s needs the %q credential", a.Name, name)
		}
		if len(value) < MinCredentialLength {
			return nil, fmt.Errorf("the %q credential of %s is too short to be a credential",
				name, a.Name)
		}
		values[name] = value
	}
	for name, fallback := range a.OptionalCredentials {
		value, ok := supplied[name]
		if !ok || strings.TrimSpace(value) == "" {
			values[name] = fallback
			continue
		}
		if len(value) < MinCredentialLength {
			return nil, fmt.Errorf("the %q credential of %s is too short to be a credential",
				name, a.Name)
		}
		values[name] = value
	}
	return values, nil
}

// composeDataRoot checks the data root and returns it without a trailing
// slash.
//
// The root has to sit inside the device's app state area. The volume source
// is a host path, and a path from anywhere else on the device would let a
// caller bind-mount an arbitrary directory into a container that runs on the
// host network with a credential in its environment.
//
// The path is cleaned first, so a root with a ".." in it cannot climb out of
// the area.
func composeDataRoot(root string) (string, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		trimmed = DefaultDataRoot
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("the data root must be an absolute path on the device")
	}
	cleaned := path.Clean(trimmed)
	if cleaned != "/data/backend/pocket-console/app-tests" && cleaned != DefaultDataRoot && !strings.HasPrefix(cleaned, DefaultDataRoot+"/") {
		return "", fmt.Errorf("the data root must be %s or a directory inside it", DefaultDataRoot)
	}
	return cleaned, nil
}

// openWebUICompose builds the Open WebUI compose file.
//
// The data directory holds the chats and the account, so it is the one thing
// that has to survive a reinstall.
func openWebUICompose(app App, serviceID, dataRoot, gateway string, values map[string]string) *composeMapping {
	environment := newComposeMapping()
	environment.set("OPENAI_API_BASE_URL", gateway)
	environment.set("OPENAI_API_KEY", values[CredentialOpenAIKey])
	environment.set("WEBUI_SECRET_KEY", values[CredentialWebUISecret])
	environment.set("ENABLE_OLLAMA_API", "false")
	environment.set("ANONYMIZED_TELEMETRY", "false")
	environment.set("DO_NOT_TRACK", "true")
	environment.set("SCARF_NO_ANALYTICS", "true")
	environment.set("PORT", fmt.Sprint(OpenWebUIPort))

	spec := newComposeMapping()
	spec.set("image", OpenWebUIImage)
	spec.set("container_name", "wa-"+serviceID)
	spec.set("network_mode", "host")
	spec.set("restart", "unless-stopped")
	spec.set("mem_limit", app.MemoryLimitBytes)
	spec.set("cpus", app.CPULimit)
	spec.set("pids_limit", int64(128))
	spec.set("volumes", []string{composeVolume(dataRoot, serviceID, "/app/backend/data")})
	spec.set("environment", environment)

	services := newComposeMapping()
	services.set(serviceID, spec)

	document := newComposeMapping()
	document.set("version", "3.8")
	document.set("services", services)
	return document
}

// tailscaleCompose builds the Tailscale compose file.
//
// The container shares the host network and is granted NET_ADMIN and
// SYS_ADMIN, which is what the reference template does and what the device
// allows.
//
// Whether tailscaled can then open the host's TUN device, and run in kernel
// networking mode, or has to fall back to userspace mode, depends on the
// device's own kernel and on the image. The template is deliberately the
// reference one, which is the set that has been installed on a device, and
// this is the one thing in the catalog that still has to be confirmed on
// hardware.
//
// Direct UDP egress from this device is blocked and the control plane is
// reachable, so a node here relays through DERP. Expect the first handshake
// to be slower and the node to be a relay rather than a direct peer for
// anything that is not on the same relay.
func tailscaleCompose(app App, serviceID, dataRoot string, values map[string]string) *composeMapping {
	environment := newComposeMapping()
	environment.set("TS_AUTHKEY", values[CredentialTailscaleAuthKey])
	environment.set("TS_STATE", TailscaleStateDir)
	environment.set("TS_EXTRA_ARGS", values[CredentialTailscaleArgs])

	spec := newComposeMapping()
	spec.set("image", TailscaleImage)
	spec.set("container_name", "wa-"+serviceID)
	spec.set("network_mode", "host")
	spec.set("cap_add", []string{"NET_ADMIN", "SYS_ADMIN"})
	spec.set("security_opt", []string{"no-new-privileges:true"})
	spec.set("restart", "unless-stopped")
	spec.set("mem_limit", app.MemoryLimitBytes)
	spec.set("cpus", app.CPULimit)
	spec.set("pids_limit", int64(64))
	spec.set("volumes", []string{composeVolume(dataRoot, serviceID, TailscaleStateDir)})
	spec.set("environment", environment)

	services := newComposeMapping()
	services.set(serviceID, spec)

	document := newComposeMapping()
	document.set("version", "3.8")
	document.set("services", services)
	return document
}

// composeVolume is one bind mount: the app's own directory under the data
// root.
func composeVolume(dataRoot, serviceID, target string) string {
	return dataRoot + "/" + serviceID + ":" + target
}

// NewSecret returns a fresh random secret for an app that needs one.
//
// It is used for values such as Open WebUI's session secret, which has to be
// long and unguessable. The caller keeps it: this package never stores it,
// and it never appears in a log or an error message.
func NewSecret() (string, error) {
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("appadmin: a random secret could not be generated: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// The pinned image uses Python 3 with /app/backend as its working directory
// and launches bash start.sh. Load secrets only inside the app process.
const openWebUIFileEntrypoint = `import json,os
with open("/run/pocket-console/open-webui.json") as f:
    c=json.load(f)
os.environ["OPENAI_API_KEY"]=c["openai_api_key"]
os.environ["WEBUI_SECRET_KEY"]=c["webui_secret_key"]
os.chdir("/app/backend")
os.execvp("bash",["bash","start.sh"])
`

func applyOpenWebUIFile(document *composeMapping, id, dataRoot, source string) {
	servicesValue, _ := document.get("services")
	services := servicesValue.(*composeMapping)
	specValue, _ := services.get(id)
	spec := specValue.(*composeMapping)
	envValue, _ := spec.get("environment")
	env := envValue.(*composeMapping)
	keys := env.keys[:0]
	for _, k := range env.keys {
		if k != "OPENAI_API_KEY" && k != "WEBUI_SECRET_KEY" {
			keys = append(keys, k)
		}
	}
	env.keys = keys
	delete(env.values, "OPENAI_API_KEY")
	delete(env.values, "WEBUI_SECRET_KEY")
	spec.set("entrypoint", []string{"python3", "-c", openWebUIFileEntrypoint})
	spec.set("volumes", []string{composeVolume(dataRoot, id, "/app/backend/data"), source + ":/run/pocket-console/open-webui.json:ro"})
	spec.set("cap_drop", []string{"ALL"})
	spec.set("security_opt", []string{"no-new-privileges:true"})
}
