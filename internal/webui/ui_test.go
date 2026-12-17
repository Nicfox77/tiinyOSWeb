package webui

import (
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// overviewBody returns the rendered overview page.
func overviewBody(t *testing.T) string {
	t.Helper()
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

// staticCSS returns the served stylesheet.
func staticCSS(t *testing.T) string {
	t.Helper()
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/static/css/app.css", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

// TestHtmxDoesNotInjectInlineStyles guards the content security policy.
//
// HTMX can inject its own indicator stylesheet into the document. That
// injection is an inline <style> element, which the strict policy blocks,
// and the browser would report a policy violation on every page. The page
// therefore turns the injection off before the library starts and serves the
// same rules from the stylesheet.
func TestHtmxDoesNotInjectInlineStyles(t *testing.T) {
	body := overviewBody(t)

	if !strings.Contains(body, `<meta name="htmx-config"`) {
		t.Fatal("the page has no htmx-config element")
	}
	if !strings.Contains(body, `"includeIndicatorStyles":false`) {
		t.Error("the htmx-config element does not disable the injected indicator styles")
	}

	// The configuration has to arrive before the library is loaded.
	configIndex := strings.Index(body, `<meta name="htmx-config"`)
	scriptIndex := strings.Index(body, "/static/js/htmx.min.js")
	if configIndex < 0 || scriptIndex < 0 {
		t.Fatalf("the page is missing the htmx config (%d) or the htmx script (%d)", configIndex, scriptIndex)
	}
	if configIndex > scriptIndex {
		t.Error("the htmx configuration is not in the document before the htmx script")
	}
}

// TestIndicatorStylesComeFromTheStylesheet checks that the indicator rules
// htmx would have injected are present in the served stylesheet instead.
func TestIndicatorStylesComeFromTheStylesheet(t *testing.T) {
	css := staticCSS(t)
	for _, want := range []string{
		".htmx-indicator",
		".htmx-request .htmx-indicator",
		".htmx-request.htmx-indicator",
		"opacity: 0",
		"opacity: 1",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet does not contain %q", want)
		}
	}
}

// TestSecurityPolicyStaysStrict makes sure the indicator fix did not relax
// the policy. The inline theme script keeps its nonce and no other inline
// script is allowed.
func TestSecurityPolicyStaysStrict(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/", "")
	csp := rec.Header().Get("Content-Security-Policy")

	if strings.Contains(csp, "'unsafe-inline'") || strings.Contains(csp, "'unsafe-eval'") {
		t.Errorf("the content security policy was relaxed: %q", csp)
	}
	if !strings.Contains(csp, "style-src 'self'") {
		t.Errorf("the content security policy no longer restricts styles to the origin: %q", csp)
	}
	if strings.Contains(csp, "style-src 'self' 'unsafe-inline'") {
		t.Error("the content security policy allows inline styles")
	}
}

// TestNonceIsStableInHeaderAndDocument guards the nonce against characters
// that the HTML template would escape. The header and the document must
// carry the same nonce, or the browser would refuse the inline script.
func TestNonceIsStableInHeaderAndDocument(t *testing.T) {
	handler := newTestServer(t)
	for i := 0; i < 20; i++ {
		rec := request(t, handler, http.MethodGet, "/", "")
		csp := rec.Header().Get("Content-Security-Policy")
		nonce := nonceFromCSP(t, csp)
		if !strings.Contains(rec.Body.String(), `nonce="`+nonce+`"`) {
			t.Fatalf("the document does not carry the nonce %q from the header", nonce)
		}
	}
}

// nonceFromCSP extracts the script nonce from a content security policy.
func nonceFromCSP(t *testing.T, csp string) string {
	t.Helper()
	for _, field := range strings.Split(csp, ";") {
		field = strings.TrimSpace(field)
		if !strings.HasPrefix(field, "script-src") {
			continue
		}
		for _, part := range strings.Fields(field) {
			if strings.HasPrefix(part, "'nonce-") {
				return strings.Trim(strings.TrimPrefix(part, "'nonce-"), "'")
			}
		}
	}
	t.Fatalf("no nonce in the content security policy %q", csp)
	return ""
}

// TestOverviewDeviceInfoSitsBesideTheDevice checks the overview order: the
// device information belongs with the device, and the quick actions and the
// model and app lists follow it.
func TestOverviewDeviceInfoSitsBesideTheDevice(t *testing.T) {
	body := overviewBody(t)

	positions := map[string]int{
		"hero":        strings.Index(body, `class="hero card"`),
		"device info": strings.Index(body, `id="device-info-heading"`),
		"stats":       strings.Index(body, `id="summary-heading"`),
		"actions":     strings.Index(body, `id="actions-heading"`),
		"lists":       strings.Index(body, `id="recent-models-heading"`),
	}
	previous := ""
	for _, name := range []string{"hero", "device info", "stats", "actions", "lists"} {
		at := positions[name]
		if at < 0 {
			t.Fatalf("the overview is missing the %s section", name)
		}
		if previous != "" && at < positions[previous] {
			t.Errorf("the %s section comes before the %s section", name, previous)
		}
		previous = name
	}

	// The device information is a disclosure that lives in the same block as
	// the device, not a full width panel of its own.
	if !strings.Contains(body, `<details class="card device-panel"`) {
		t.Error("the device information is not a disclosure next to the device")
	}
	if !strings.Contains(body, `<summary class="panel-head device-panel-head">`) {
		t.Error("the device disclosure has no summary")
	}
	if !strings.Contains(body, `class="overview-top"`) {
		t.Error("the device and the device information are not grouped")
	}
}

// TestOverviewDoesNotRepeatTheSameValue checks that a value appears once on
// the overview. The address, the uptime and the hostname belong to the
// device block, and the storage figure belongs to the summary statistics.
func TestOverviewDoesNotRepeatTheSameValue(t *testing.T) {
	body := overviewBody(t)
	for _, value := range []string{"198.51.100.7", "6 days, 4 h 12 min", "tiiny-pocket", "3.4 GiB"} {
		if got := strings.Count(body, value); got != 1 {
			t.Errorf("the overview shows %q %d times, want once", value, got)
		}
	}
}

// TestDeviceDrawingIsHorizontalAndFlat checks the device artwork: it is a
// wide, flat drawing with ports and one small indicator, not a tall phone
// shape, and it carries no vendor artwork.
func TestDeviceDrawingIsHorizontalAndFlat(t *testing.T) {
	body := overviewBody(t)

	start := strings.Index(body, `class="device-art"`)
	if start < 0 {
		t.Fatal("the overview has no device drawing")
	}
	end := strings.Index(body[start:], "</svg>")
	if end < 0 {
		t.Fatal("the device drawing is not closed")
	}
	art := body[start : start+end]

	viewBox := regexp.MustCompile(`viewBox="0 0 ([0-9]+) ([0-9]+)"`).FindStringSubmatch(art)
	if viewBox == nil {
		t.Fatal("the device drawing has no view box")
	}
	width, err := strconv.Atoi(viewBox[1])
	if err != nil {
		t.Fatalf("the device drawing has an unreadable width %q", viewBox[1])
	}
	height, err := strconv.Atoi(viewBox[2])
	if err != nil {
		t.Fatalf("the device drawing has an unreadable height %q", viewBox[2])
	}
	if width <= height {
		t.Errorf("the device drawing is %d by %d, want a shape that is wider than it is tall", width, height)
	}
	if height > 120 {
		t.Errorf("the device drawing is %d units tall, want a flat drawing", height)
	}

	for _, want := range []string{"art-case", "art-port", "art-led"} {
		if !strings.Contains(art, want) {
			t.Errorf("the device drawing has no %q part", want)
		}
	}
	// The old drawing was a phone with a screen and a lens.
	for _, gone := range []string{"art-screen", "art-lens"} {
		if strings.Contains(art, gone) {
			t.Errorf("the device drawing still uses the phone part %q", gone)
		}
	}
}

// TestOverviewMarkupHasNoDuplicatedHeadings keeps the overview headings
// unique, so a screen reader can navigate them.
func TestOverviewMarkupHasNoDuplicatedHeadings(t *testing.T) {
	body := overviewBody(t)
	ids := regexp.MustCompile(`id="([a-z-]+)"`).FindAllStringSubmatch(body, -1)
	seen := map[string]int{}
	for _, match := range ids {
		seen[match[1]]++
	}
	for id, count := range seen {
		if count > 1 {
			t.Errorf("the id %q appears %d times", id, count)
		}
	}
}

// TestMobileStylesKeepTheOverviewCompact checks the stylesheet keeps the
// phone layout short: the statistics pair up, the quick actions pair up and
// the device drawing stays beside the heading.
func TestMobileStylesKeepTheOverviewCompact(t *testing.T) {
	css := staticCSS(t)

	// The narrow screen rules live in their own media query.
	idx := strings.Index(css, "@media (max-width: 680px)")
	if idx < 0 {
		t.Fatal("the stylesheet has no narrow screen rules")
	}
	mobile := css[idx:]

	for _, want := range []string{
		".stat-grid",
		"grid-template-columns: repeat(2, minmax(0, 1fr))",
		".action-grid",
		".hero-facts",
	} {
		if !strings.Contains(mobile, want) {
			t.Errorf("the narrow screen rules do not mention %q", want)
		}
	}

	// The wide layout keeps the device information in a right hand column.
	wide := strings.Index(css, ".overview-top")
	if wide < 0 {
		t.Fatal("the stylesheet has no overview layout")
	}
	if !strings.Contains(css[wide:], `grid-template-areas`) {
		t.Error("the overview layout does not place the device information in a column")
	}
}

// TestStaticAssetsStayOffline makes sure the refinement did not add a
// reference to a font, a script or a style from anywhere but the console
// itself.
func TestStaticAssetsStayOffline(t *testing.T) {
	for _, path := range []string{"/static/css/app.css", "/static/js/app.js"} {
		handler := newTestServer(t)
		rec := request(t, handler, http.MethodGet, path, "")
		body := strings.ReplaceAll(rec.Body.String(), "http://www.w3.org/2000/svg", "")
		for _, marker := range []string{"http://", "https://", "//cdn.", "//unpkg.com"} {
			if strings.Contains(body, marker) {
				t.Errorf("%s references the external marker %q", path, marker)
			}
		}
	}
}

// TestNoFileAccessOutsideTheProject keeps the package free of hidden file
// access, which matters because the console only ever reads sample data.
func TestNoFileAccessOutsideTheProject(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		source, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("ReadFile(%q) error = %v", entry.Name(), err)
		}
		if strings.Contains(string(source), "os.ReadFile(\"/") {
			t.Errorf("%s reads a file from an absolute path", entry.Name())
		}
	}
}

// networkBody returns the rendered network page.
func networkBody(t *testing.T) string {
	t.Helper()
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/network", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

// networkContent returns the main region of the network page, without the
// navigation and the header chrome that every page shares.
func networkContent(t *testing.T) string {
	t.Helper()
	body := networkBody(t)
	start := strings.Index(body, "<main")
	end := strings.Index(body, "</main>")
	if start < 0 || end < 0 {
		t.Fatal("the network page has no main region")
	}
	return body[start:end]
}

// TestNetworkPageShowsTheRealInterfaces checks that the page shows the
// interfaces the device really has. The Tiiny Pocket has no Ethernet port, so
// the page must not offer one, and the interface that looks wired has to be
// labelled as the USB network gadget it is.
func TestNetworkPageShowsTheRealInterfaces(t *testing.T) {
	body := networkBody(t)

	if strings.Contains(body, "eth0") {
		t.Error("the network page still shows the fictional eth0 interface")
	}
	for _, want := range []string{
		"usb0",
		"wlan0",
		"USB network (RNDIS/ECM gadget)",
		"Wi-Fi",
		"192.0.2.1/30",
		"198.51.100.7/24",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the network page does not show %q", want)
		}
	}
}

// TestNetworkPageExplainsHowTheDeviceIsReached checks that the page says what
// the USB link is, that it is not an Ethernet port, and that the device is
// administered over Wi-Fi once the console is installed on the Pocket.
func TestNetworkPageExplainsHowTheDeviceIsReached(t *testing.T) {
	body := networkBody(t)

	for _, want := range []string{
		"Reaching the device",
		"no Ethernet port",
		"USB cable",
		"installed on the Pocket",
		"192.0.2.1",
		"198.51.100.7",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the network page does not explain %q", want)
		}
	}
}

// TestNetworkPageStaysReadOnly checks that the network page offers no
// controls at all. There is no Ethernet port on the device, and no approved
// write path for an address, a route or a DNS setting.
func TestNetworkPageStaysReadOnly(t *testing.T) {
	content := networkContent(t)

	for _, marker := range []string{"<button", "<input", "<select", "<form"} {
		if strings.Contains(content, marker) {
			t.Errorf("the network page contains a control: %q", marker)
		}
	}
}
