package webui

import (
	"context"
	"strings"
	"testing"

	"pocket-console/web"
)

func TestSampleProviderMarksItsData(t *testing.T) {
	provider := NewSampleProvider()
	if got := provider.Describe(); !strings.Contains(strings.ToLower(got), "sample") {
		t.Errorf("Describe() = %q, want it to mention sample data", got)
	}

	snapshot, err := provider.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if snapshot.Source != SourceSample {
		t.Errorf("Source = %q, want %q", snapshot.Source, SourceSample)
	}
	if snapshot.Device.Name == "" || snapshot.Device.IPAddress == "" {
		t.Error("the sample snapshot has no device identity")
	}
	if len(snapshot.Models) == 0 {
		t.Error("the sample snapshot has no models")
	}
	if len(snapshot.Apps) == 0 {
		t.Error("the sample snapshot has no apps")
	}
	if len(snapshot.Interfaces) == 0 {
		t.Error("the sample snapshot has no interfaces")
	}
}

func TestSampleSnapshotIsIndependent(t *testing.T) {
	first := SampleSnapshot()
	first.Models[0].Name = "changed"

	second := SampleSnapshot()
	if second.Models[0].Name == "changed" {
		t.Error("the sample snapshot shares state between calls")
	}
}

func TestSampleValuesLookLikeSamples(t *testing.T) {
	snapshot := SampleSnapshot()
	if !strings.HasPrefix(snapshot.Device.Serial, "SAMPLE-") {
		t.Errorf("serial %q should be marked as a sample", snapshot.Device.Serial)
	}
	if !strings.Contains(snapshot.Device.OS, "sample") {
		t.Errorf("operating system %q should be marked as a sample", snapshot.Device.OS)
	}
}

// TestSampleSnapshotHasNoEthernetInterface checks that the sample does not
// invent a physical Ethernet port. The Tiiny Pocket has none: the wired
// looking interface is a virtual USB network gadget.
func TestSampleSnapshotHasNoEthernetInterface(t *testing.T) {
	snapshot := SampleSnapshot()
	for _, iface := range snapshot.Interfaces {
		if iface.Name == "eth0" {
			t.Errorf("the sample snapshot still has the fictional %q interface", iface.Name)
		}
		if strings.Contains(strings.ToLower(iface.Kind), "ethernet") {
			t.Errorf("interface %q is labelled %q, which implies an Ethernet port", iface.Name, iface.Kind)
		}
	}
}

// TestSampleSnapshotHasTheDeviceInterfaces checks the interfaces the device
// really has: the USB network gadget, Wi-Fi and the loopback.
func TestSampleSnapshotHasTheDeviceInterfaces(t *testing.T) {
	snapshot := SampleSnapshot()

	addresses := map[string]string{}
	for _, iface := range snapshot.Interfaces {
		addresses[iface.Name] = iface.Address
	}

	want := map[string]string{
		"usb0":  "192.0.2.1/30",
		"wlan0": "198.51.100.7/24",
	}
	for name, address := range want {
		if got := addresses[name]; got != address {
			t.Errorf("interface %q address = %q, want %q", name, got, address)
		}
	}
	if _, ok := addresses["lo"]; !ok {
		t.Error("the sample snapshot has no loopback interface")
	}
}

// TestSampleDeviceAddressMatchesTheWiFiInterface checks that the address shown
// for the device is the address the Wi-Fi interface carries. Otherwise the
// console would show two different Wi-Fi addresses for the same device.
func TestSampleDeviceAddressMatchesTheWiFiInterface(t *testing.T) {
	snapshot := SampleSnapshot()
	for _, iface := range snapshot.Interfaces {
		if iface.Name != "wlan0" {
			continue
		}
		address, _, _ := strings.Cut(iface.Address, "/")
		if snapshot.Device.IPAddress != address {
			t.Errorf("device address = %q, want the Wi-Fi address %q", snapshot.Device.IPAddress, address)
		}
		return
	}
	t.Fatal("the sample snapshot has no wlan0 interface")
}

// TestSampleLinksDescribeHowTheDeviceIsReached checks that the links explain
// what they are: the USB link is a direct computer to device link and not an
// Ethernet port, and the Wi-Fi link is how the device is administered once
// the console is installed on the Pocket.
func TestSampleLinksDescribeHowTheDeviceIsReached(t *testing.T) {
	snapshot := SampleSnapshot()
	if len(snapshot.Links) != 2 {
		t.Fatalf("link count = %d, want 2", len(snapshot.Links))
	}

	usb, wifi := snapshot.Links[0], snapshot.Links[1]

	if !strings.Contains(strings.ToLower(usb.Name), "usb") {
		t.Errorf("the first link is named %q, want the USB link", usb.Name)
	}
	for _, want := range []string{"usb cable", "no ethernet port", "computer"} {
		if !strings.Contains(strings.ToLower(usb.Summary), want) {
			t.Errorf("the USB link summary does not mention %q: %q", want, usb.Summary)
		}
	}

	if !strings.Contains(strings.ToLower(wifi.Name), "wi-fi") {
		t.Errorf("the second link is named %q, want the Wi-Fi link", wifi.Name)
	}
	for _, want := range []string{"installed on the pocket", "browser"} {
		if !strings.Contains(strings.ToLower(wifi.Summary), want) {
			t.Errorf("the Wi-Fi link summary does not mention %q: %q", want, wifi.Summary)
		}
	}
}

// TestSampleLinkAddressesMatchTheInterfaces checks that every link uses the
// address of the interface that carries it, so the page cannot show the USB
// link with a Wi-Fi address.
func TestSampleLinkAddressesMatchTheInterfaces(t *testing.T) {
	snapshot := SampleSnapshot()
	for _, link := range snapshot.Links {
		carried := false
		for _, iface := range snapshot.Interfaces {
			address, _, _ := strings.Cut(iface.Address, "/")
			if address == link.Address {
				carried = true
				break
			}
		}
		if !carried {
			t.Errorf("link %q uses address %q, which no interface carries", link.Name, link.Address)
		}
	}
}

func TestFilterModels(t *testing.T) {
	models := SampleSnapshot().Models

	if got := len(filterModels(models, "")); got != len(models) {
		t.Errorf("empty filter returned %d models, want %d", got, len(models))
	}
	if got := len(filterModels(models, "  ")); got != len(models) {
		t.Errorf("blank filter returned %d models, want %d", got, len(models))
	}
	if got := len(filterModels(models, "GGUF")); got != len(models) {
		t.Errorf("format filter returned %d models, want %d", got, len(models))
	}
	if got := len(filterModels(models, "whisper")); got != 1 {
		t.Errorf("name filter returned %d models, want 1", got)
	}
	if got := len(filterModels(models, "nothing-matches")); got != 0 {
		t.Errorf("unmatched filter returned %d models, want 0", got)
	}
}

func TestSummaryStats(t *testing.T) {
	snapshot := SampleSnapshot()
	stats := summaryStats(snapshot)
	if len(stats) != 3 {
		t.Fatalf("stats count = %d, want 3", len(stats))
	}
	labels := []string{stats[0].Label, stats[1].Label, stats[2].Label}
	want := []string{"Models loaded", "Apps running", "Storage used"}
	for i, label := range labels {
		if label != want[i] {
			t.Errorf("stat %d label = %q, want %q", i, label, want[i])
		}
	}
	if stats[0].Value != "1" {
		t.Errorf("loaded models = %q, want 1", stats[0].Value)
	}
	if stats[1].Value != "3" {
		t.Errorf("running apps = %q, want 3", stats[1].Value)
	}
	if stats[2].Value != snapshot.Device.StorageUsed {
		t.Errorf("storage used = %q, want %q", stats[2].Value, snapshot.Device.StorageUsed)
	}
}

func TestQuickActionsAreCompleteAndHonest(t *testing.T) {
	actions := quickActions()
	if len(actions) != 4 {
		t.Fatalf("quick action count = %d, want 4", len(actions))
	}
	want := []string{"open-chat", "upload-model", "install-app", "check-updates"}
	for i, action := range actions {
		if action.ID != want[i] {
			t.Errorf("quick action %d id = %q, want %q", i, action.ID, want[i])
		}
		if action.Outcome.Body == "" {
			t.Errorf("quick action %q has no outcome text", action.ID)
		}
		if !strings.Contains(action.Outcome.Body, "no device connection") {
			t.Errorf("quick action %q does not state that no device is connected", action.ID)
		}
		if action.Outcome.Link == "" {
			t.Errorf("quick action %q has no follow-up link", action.ID)
		}
	}
}

func TestFirstModelsAndAppsAreLimited(t *testing.T) {
	snapshot := SampleSnapshot()
	if got := len(firstModels(snapshot.Models, 2)); got != 2 {
		t.Errorf("recent models = %d, want 2", got)
	}
	if got := len(firstApps(snapshot.Apps, 3)); got != 3 {
		t.Errorf("installed apps = %d, want 3", got)
	}
	if got := len(firstModels(snapshot.Models[:1], 2)); got != 1 {
		t.Errorf("recent models = %d, want 1", got)
	}
}

func TestThemeOptions(t *testing.T) {
	options := themeOptions()
	if len(options) != 3 {
		t.Fatalf("theme option count = %d, want 3", len(options))
	}
	ids := map[string]bool{}
	for _, option := range options {
		ids[option.ID] = true
	}
	for _, want := range []string{"system", "light", "dark"} {
		if !ids[want] {
			t.Errorf("theme options are missing %q", want)
		}
	}
}

// TestStylesheetDefinesBothThemes checks that one stylesheet drives both
// palettes, which is what keeps the light and dark layouts identical.
func TestStylesheetDefinesBothThemes(t *testing.T) {
	css, err := web.Static.ReadFile("static/css/app.css")
	if err != nil {
		t.Fatalf("read stylesheet: %v", err)
	}
	body := string(css)
	for _, want := range []string{
		`html[data-theme="light"]`,
		`html[data-theme="dark"]`,
		"light-dark(",
		"color-scheme: light dark",
		"prefers-reduced-motion",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the stylesheet does not contain %q", want)
		}
	}
}

// TestScriptHandlesTheThemePreference checks that the browser code keeps the
// preference in localStorage and falls back to the operating system.
func TestScriptHandlesTheThemePreference(t *testing.T) {
	script, err := web.Static.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read script: %v", err)
	}
	body := string(script)
	for _, want := range []string{
		"pocket-console.theme",
		"localStorage",
		"prefers-color-scheme: dark",
		"data-theme",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the script does not contain %q", want)
		}
	}
}

// TestHtmxIsBundledLocally checks that the partial navigation script is
// served from this project instead of a CDN.
func TestHtmxIsBundledLocally(t *testing.T) {
	if _, err := web.Static.ReadFile("static/js/htmx.min.js"); err != nil {
		t.Fatalf("the local htmx bundle is missing: %v", err)
	}
	if _, err := web.Static.ReadFile("static/js/HTMX-LICENSE.txt"); err != nil {
		t.Fatalf("the htmx license notice is missing: %v", err)
	}
}
