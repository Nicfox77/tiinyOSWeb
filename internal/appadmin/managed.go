package appadmin

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
)

// CustomApp describes one unprivileged, bridged container. No caller-selected
// host paths, capabilities, devices, entrypoints or host networking are accepted.
type CustomApp struct {
	ID, Image, DataPath     string
	HostPort, ContainerPort int
	OwnerUID, OwnerGID      int
	Environment             map[string]string
}

var imagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*(?::[a-zA-Z0-9_][a-zA-Z0-9_.-]*|@sha256:[a-f0-9]{64})$`)

func ValidPinnedImage(image string) bool {
	return len(image) < 240 && imagePattern.MatchString(image) && !strings.HasSuffix(image, ":latest")
}
func ValidateCustom(a CustomApp) error {
	if a.OwnerUID < 0 || a.OwnerGID < 0 || a.OwnerUID > 2147483647 || a.OwnerGID > 2147483647 {
		return fmt.Errorf("Use valid numeric data owner UID/GID values")
	}
	if ValidateServiceID(a.ID) != nil || !strings.HasPrefix(a.ID, "community-") || !ValidPinnedImage(a.Image) {
		return fmt.Errorf("Use a community- service ID and a tagged or digest-pinned container image")
	}
	if a.HostPort < 1024 || a.HostPort > 65535 || a.ContainerPort < 1 || a.ContainerPort > 65535 {
		return fmt.Errorf("Enter valid container and host ports")
	}
	for _, p := range []int{3588, 5555, 6666, 8080, 8090, 8430, 8431, 8443, 8800, 18433, 18497, 18498, 39218} {
		if a.HostPort == p {
			return fmt.Errorf("This host port is reserved for device services")
		}
	}
	if !strings.HasPrefix(a.DataPath, "/") || a.DataPath == "/" || path.Clean(a.DataPath) != a.DataPath || !regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`).MatchString(a.DataPath) {
		return fmt.Errorf("Use an absolute container data directory")
	}
	for _, p := range []string{"/dev", "/proc", "/sys", "/run", "/etc"} {
		if a.DataPath == p || strings.HasPrefix(a.DataPath, p+"/") {
			return fmt.Errorf("Choose an application data directory")
		}
	}
	if len(a.Environment) > 32 {
		return fmt.Errorf("At most 32 environment variables are supported")
	}
	name := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	for k, v := range a.Environment {
		if !name.MatchString(k) || len(k) > 128 || len(v) > 2048 || strings.ContainsRune(v, 0) {
			return fmt.Errorf("Invalid environment variable")
		}
	}
	return nil
}
func CustomCompose(a CustomApp) (string, error) {
	if e := ValidateCustom(a); e != nil {
		return "", e
	}
	spec := newComposeMapping()
	spec.set("image", a.Image)
	spec.set("container_name", "wa-"+a.ID)
	spec.set("restart", "unless-stopped")
	spec.set("ports", []string{fmt.Sprintf("%d:%d", a.HostPort, a.ContainerPort)})
	spec.set("volumes", []string{"/data/backend/pocket-apps/" + a.ID + ":" + a.DataPath})
	spec.set("cap_drop", []string{"ALL"})
	spec.set("security_opt", []string{"no-new-privileges:true"})
	spec.set("mem_limit", "1g")
	spec.set("cpus", "2.0")
	spec.set("pids_limit", int64(256))
	if len(a.Environment) > 0 {
		env := newComposeMapping()
		keys := []string{}
		for k := range a.Environment {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env.set(k, strings.ReplaceAll(a.Environment[k], "$", "$$"))
		}
		spec.set("environment", env)
	}
	services := newComposeMapping()
	services.set(a.ID, spec)
	doc := newComposeMapping()
	doc.set("services", services)
	return composeYAML(doc)
}
func ImageFromRecord(record ServiceDetail) (string, error) {
	compose, id := record.ComposeFile, record.ID
	doc, e := parseComposeYAML(compose)
	if e != nil {
		return "", e
	}
	spec, e := serviceSpec(doc, id)
	if e != nil {
		return "", e
	}
	v, _ := spec.get("image")
	image, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("Image not reported")
	}
	return image, nil
}
func serviceSpec(doc *composeMapping, id string) (*composeMapping, error) {
	v, ok := doc.get("services")
	services, valid := v.(*composeMapping)
	if !ok || !valid {
		return nil, fmt.Errorf("Invalid services")
	}
	v, ok = services.get(id)
	spec, valid := v.(*composeMapping)
	if !ok || !valid {
		return nil, fmt.Errorf("Selected service not found")
	}
	return spec, nil
}
func withImage(compose, id, image string) (string, error) {
	if !ValidPinnedImage(image) {
		return "", fmt.Errorf("Enter an explicit image tag or SHA-256 digest")
	}
	if id == "open-webui" && !strings.HasPrefix(image, "ghcr.io/open-webui/open-webui:") && !strings.HasPrefix(image, "ghcr.io/open-webui/open-webui@sha256:") {
		return "", fmt.Errorf("Use the official Open WebUI image repository")
	}
	doc, e := parseComposeYAML(compose)
	if e != nil {
		return "", e
	}
	spec, e := serviceSpec(doc, id)
	if e != nil {
		return "", e
	}
	spec.set("image", image)
	return composeYAML(doc)
}

// CreateRecord is used only with a server-built spec or private rollback record.
// HTTP forms never supply raw compose. Creation never stops an existing service.
func (c *Client) CreateRecord(ctx context.Context, d ServiceDetail) error {
	if e := ValidateServiceID(d.ID); e != nil {
		return e
	}
	if e := c.checkDestructive("CreateRecord", "replaced", d.ID); e != nil {
		return e
	}
	if d.ID != "open-webui" && !strings.HasPrefix(d.ID, "community-") {
		return invalidError("CreateRecord", "Service is outside the managed app scope")
	}
	body := map[string]string{"id": d.ID, "name": d.Name, "description": d.Description, "compose_file": d.ComposeFile}
	if d.EnvFile != "" {
		body["env_file"] = d.EnvFile
	}
	_, e := c.do(ctx, "CreateRecord", http.MethodPost, "", body, c.mutationTimeout, true)
	return e
}

func RecordWithImage(record ServiceDetail, image string) (ServiceDetail, error) {
	text, e := withImage(record.ComposeFile, record.ID, image)
	if e != nil {
		return ServiceDetail{}, fmt.Errorf("The service configuration or image cannot be updated safely")
	}
	record.ComposeFile = text
	return record, nil
}
