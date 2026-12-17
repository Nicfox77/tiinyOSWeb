package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pocket-console/internal/adminauth"
)

// appsProvider is a Provider with a fixed set of installed apps. It lets the
// tests check the app list and the gallery below it without a device.
type appsProvider struct {
	snapshot Snapshot
}

func (appsProvider) Describe() string { return "Test device" }

func (p appsProvider) Snapshot(context.Context) (Snapshot, error) { return p.snapshot, nil }

// appsSnapshot is a small device with two installed apps.
func appsSnapshot() Snapshot {
	return Snapshot{
		Source: "live",
		Device: DeviceInfo{Name: "Test device", Status: "online"},
		Apps: []AppInfo{
			{ID: "open-webui", Name: "Open WebUI", Status: "running", Ports: "3000", CPU: "12 %", Memory: "210 MiB"},
			{ID: "comfyui", Name: "ComfyUI", Status: "stopped", Ports: "8188", CPU: "—", Memory: "—"},
		},
	}
}

// galleryFake is an AppManager whose catalogue covers an installed app, a
// stopped app and an app that is ready to install.
type galleryFake struct{}

func (galleryFake) Catalog() []GalleryApp {
	return []GalleryApp{
		{ID: "open-webui", ServiceID: "open-webui", Name: "Open WebUI", Summary: "Chat interface."},
		{ID: "comfyui", ServiceID: "comfyui", Name: "ComfyUI", Summary: "Image generation."},
		{ID: "tailscale", ServiceID: "tailscale", Name: "Tailscale", Summary: "Private network.", InstallReady: true},
	}
}

func (galleryFake) Action(context.Context, string, string) (AppResult, error) {
	return AppResult{Message: "Operation accepted."}, nil
}

// appsBody returns the rendered apps page of a device with two apps.
func appsBody(t *testing.T) string {
	t.Helper()
	server, err := New(Options{Provider: appsProvider{snapshot: appsSnapshot()}, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	rec := request(t, handler, http.MethodGet, "/apps", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

// galleryBody returns the rendered apps page of an authenticated console that
// can administer apps.
func galleryBody(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "admin.json")
	const password = "only-a-test-password-not-a-secret"
	if err := adminauth.Provision(path, password); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://console.test"})
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(Options{Provider: appsProvider{snapshot: appsSnapshot()}, Auth: auth, AppManager: galleryFake{}, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://console.test/login", nil))
	cookie := rec.Result().Cookies()[0]
	csrf := csrfPattern.FindStringSubmatch(rec.Body.String())[1]

	form := url.Values{"password": {password}, "csrf": {csrf}}
	login := httptest.NewRequest(http.MethodPost, "http://console.test/login", strings.NewReader(form.Encode()))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login.Header.Set("Origin", "http://console.test")
	login.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, login)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "pc-session" {
			cookie = c
		}
	}

	page := httptest.NewRequest(http.MethodGet, "http://console.test/apps", nil)
	page.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, page)
	if rec.Code != http.StatusOK {
		t.Fatalf("apps page status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

// appsTable returns the installed app table of a rendered page.
func appsTable(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<table class="table apps-table"`)
	if start < 0 {
		t.Fatal("the apps page has no installed app table")
	}
	end := strings.Index(body[start:], "</table>")
	if end < 0 {
		t.Fatal("the installed app table is not closed")
	}
	return body[start : start+end]
}

// cssBlock returns the content of the block that starts at the given
// marker, up to its matching closing brace.
func cssBlock(css, marker string) string {
	start := strings.Index(css, marker)
	if start < 0 {
		return ""
	}
	open := strings.Index(css[start:], "{")
	if open < 0 {
		return ""
	}
	depth := 0
	for i := start + open; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[start+open+1 : i]
			}
		}
	}
	return ""
}

// TestAppsPageKeepsAnAccessibleTable checks that the installed apps are still
// a table on a wide screen: a caption, a column heading for every column and
// a row heading for every app.
//
// The roles are written out on purpose. The narrow screen rules change the
// display of the table, and the explicit roles keep the table structure for a
// screen reader at every width.
func TestAppsPageKeepsAnAccessibleTable(t *testing.T) {
	body := appsBody(t)
	table := appsTable(t, body)

	for _, want := range []string{
		`role="table"`,
		`<caption class="visually-hidden">Installed applications with status, ports and resource use</caption>`,
		`role="rowgroup"`,
		`role="row"`,
		`role="columnheader"`,
		`role="rowheader"`,
		`role="cell"`,
		`scope="col"`,
		`scope="row"`,
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the installed app table does not contain %q", want)
		}
	}

	for _, heading := range []string{"App", "Status", "Ports", "CPU", "Memory"} {
		if !strings.Contains(table, `scope="col" role="columnheader">`+heading+"</th>") {
			t.Errorf("the installed app table has no %q column heading", heading)
		}
	}
}

// TestAppsPageNamesEveryMeasurement checks that every app row carries the
// name, the service identifier, the status and the three measurements. The
// labels belong to the phone layout, where the column headings are gone.
func TestAppsPageNamesEveryMeasurement(t *testing.T) {
	body := appsBody(t)
	table := appsTable(t, body)

	for _, want := range []string{
		`class="row-title">Open WebUI<`,
		`class="row-meta">open-webui<`,
		`<span class="pill pill-ok">Running</span>`,
		`<span class="pill pill-muted">stopped</span>`,
		`<span class="cell-label">Ports</span>`,
		`<span class="cell-label">CPU</span>`,
		`<span class="cell-label">Memory</span>`,
		`<span class="cell-value cell-mono">3000</span>`,
		`<span class="cell-value cell-mono">12 %</span>`,
		`<span class="cell-value cell-mono">210 MiB</span>`,
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the installed app table does not contain %q", want)
		}
	}

	// The measurements are labelled once per app, and the list is not
	// duplicated for the phone: one row per app.
	if got := strings.Count(table, `<span class="cell-label">Ports</span>`); got != 2 {
		t.Errorf("the Ports label appears %d times, want one per app", got)
	}
	if got := strings.Count(table, `role="rowheader"`); got != 2 {
		t.Errorf("the table has %d app rows, want 2", got)
	}
}

// TestAppsPageSaysWhenNoAppIsInstalled checks the empty case: the page says
// so instead of showing a table with nothing in it.
func TestAppsPageSaysWhenNoAppIsInstalled(t *testing.T) {
	server, err := New(Options{Provider: appsProvider{snapshot: Snapshot{Source: "live"}}, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	rec := request(t, server.Handler(), http.MethodGet, "/apps", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "No app is installed on the device.") {
		t.Error("the apps page does not say that no app is installed")
	}
	if strings.Contains(body, "apps-table") {
		t.Error("the apps page shows an empty app table")
	}
}

// TestMobileStylesTurnTheAppTableIntoCards checks the narrow screen rules.
// The five columns of a wide screen do not fit on a phone, so every row
// becomes one readable card: the name and the service identifier, the
// status, and the ports, CPU and memory as label and value rows.
func TestMobileStylesTurnTheAppTableIntoCards(t *testing.T) {
	css := staticCSS(t)
	mobile := cssBlock(css, "@media (max-width: 680px)")
	if mobile == "" {
		t.Fatal("the stylesheet has no narrow screen rules")
	}

	for _, want := range []string{
		".apps-table",
		".cell-label",
		".cell-metric",
		"grid-template-columns: 74px minmax(0, 1fr)",
		"min-height: 44px",
	} {
		if !strings.Contains(mobile, want) {
			t.Errorf("the narrow screen rules do not mention %q", want)
		}
	}

	// The rows become blocks and the column headings step aside for the
	// label of each measurement.
	if !strings.Contains(mobile, "display: block") {
		t.Error("the narrow screen rules do not lay the app rows out as blocks")
	}
	if !strings.Contains(mobile, ".apps-table thead") {
		t.Error("the narrow screen rules do not hide the column headings")
	}

	// Nothing scrolls sideways on a phone.
	if !strings.Contains(mobile, ".apps-wrap") || !strings.Contains(mobile, "overflow: visible") {
		t.Error("the app list is still a sideways scrolling container on a phone")
	}
}

// TestAppsTableNeverCrushesItsColumns checks the wide screen rules: the
// table keeps a readable width instead of squeezing every column, and no
// value is broken letter by letter.
func TestAppsTableNeverCrushesItsColumns(t *testing.T) {
	css := staticCSS(t)

	apps := cssBlock(css, ".apps-table {")
	if apps == "" {
		t.Fatal("the stylesheet has no installed app table rules")
	}
	if !strings.Contains(apps, "min-width:") {
		t.Error("the installed app table can shrink below a readable width")
	}

	section := css
	if start := strings.Index(css, "installed app table keeps its five columns"); start > 0 {
		if end := strings.Index(css[start:], "gallery"); end > 0 {
			section = css[start : start+end]
		}
	}
	if strings.Contains(section, "overflow-wrap: anywhere") {
		t.Error("the installed app table still breaks values letter by letter")
	}
	if !strings.Contains(section, "overflow-wrap: break-word") {
		t.Error("the installed app table does not break values at a word boundary")
	}
}

// TestGalleryActionsStayBehindTheConfirmationPage checks that the gallery
// keeps every control behind the confirmation page, and that a running app
// cannot be removed.
func TestGalleryActionsStayBehindTheConfirmationPage(t *testing.T) {
	body := galleryBody(t)

	for _, want := range []string{
		`href="/apps/confirm?id=open-webui&amp;action=start"`,
		`href="/apps/confirm?id=open-webui&amp;action=stop"`,
		`href="/apps/confirm?id=comfyui&amp;action=remove"`,
		`href="/apps/confirm?id=tailscale&amp;action=install"`,
		"Stop before removing",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the app gallery does not contain %q", want)
		}
	}

	// The running app must not offer a removal.
	if strings.Contains(body, `href="/apps/confirm?id=open-webui&amp;action=remove"`) {
		t.Error("the gallery offers to remove a running app")
	}

	// No control may reach the device directly.
	for _, marker := range []string{"action=remove\" rel", "form action=\"/apps/action\""} {
		if strings.Contains(body, marker) {
			t.Errorf("the app gallery contains a direct control %q", marker)
		}
	}
}

// TestGalleryActionsAreEasyToTap checks that the gallery controls are real
// buttons and that they keep a full size touch target on a phone.
func TestGalleryActionsAreEasyToTap(t *testing.T) {
	body := galleryBody(t)
	if !strings.Contains(body, `class="gallery-actions"`) {
		t.Fatal("the app gallery has no action group")
	}
	if !strings.Contains(body, `class="btn" href="/apps/confirm?id=open-webui&amp;action=stop"`) {
		t.Error("the gallery controls are not buttons")
	}

	css := staticCSS(t)
	mobile := cssBlock(css, "@media (max-width: 680px)")
	if !strings.Contains(mobile, ".gallery-actions .btn") {
		t.Error("the narrow screen rules do not size the gallery controls")
	}
	if !strings.Contains(mobile, "min-height: 44px") {
		t.Error("the gallery controls are not a full size touch target")
	}
}
