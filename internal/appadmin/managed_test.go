package appadmin

import (
	"strings"
	"testing"
)

func TestCustomContainerRestrictsHostAccessAndPreservesLiteralEnvironment(t *testing.T) {
	spec := CustomApp{ID: "community-example", Image: "nginx:1.28.0-alpine", HostPort: 18081, ContainerPort: 80, DataPath: "/data", Environment: map[string]string{"SECRET": "literal$VALUE", "OTHER": "value"}}
	text, e := CustomCompose(spec)
	if e != nil {
		t.Fatal(e)
	}
	for _, expected := range []string{"/data/backend/pocket-apps/community-example:/data", "no-new-privileges:true", "ALL", "literal$$VALUE", "1g"} {
		if !strings.Contains(text, expected) {
			t.Fatal("missing isolation/property", expected)
		}
	}
	next, _ := CustomCompose(spec)
	if text != next {
		t.Fatal("non-deterministic environment order")
	}
	record := ServiceDetail{ID: spec.ID, ComposeFile: text}
	updated, e := RecordWithImage(record, "nginx:1.28.1-alpine")
	if e != nil {
		t.Fatal(e)
	}
	image, e := ImageFromRecord(updated)
	if e != nil || image != "nginx:1.28.1-alpine" || !strings.Contains(updated.ComposeFile, "literal$$VALUE") {
		t.Fatal("image replacement changed settings")
	}
	for _, id := range []string{"pocket-console", "ainode-pocket", "open-webui", "../escape"} {
		bad := spec
		bad.ID = id
		if ValidateCustom(bad) == nil {
			t.Fatal("reserved/outside scope", id)
		}
	}
	for _, port := range []int{80, 5555, 6666, 8430, 8431, 8800, 18433, 8443, 39218} {
		bad := spec
		bad.HostPort = port
		if ValidateCustom(bad) == nil {
			t.Fatal("reserved port", port)
		}
	}
	for _, image := range []string{"nginx", "nginx:latest", "nginx:test;id", "$(id):x"} {
		if ValidPinnedImage(image) {
			t.Fatal("invalid image", image)
		}
	}
}
