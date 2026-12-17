package webui

import (
	"fmt"
	"html/template"
	"pocket-console/internal/adminauth"
	"pocket-console/internal/benchmark"
	"strings"
)

// Field is a single label/value pair, used by the compact info panels.
type Field struct {
	Label string
	Value string
	// Wide lets a field span the full width of a two column grid.
	Wide bool
}

// Stat is one of the three small summary cards on the overview.
type Stat struct {
	Label  string
	Value  string
	Detail string
	Icon   string
	Tone   string
}

// ActionOutcome is the honest result of a quick action. In this prototype no
// action reaches a device, so every outcome says so plainly.
type ActionOutcome struct {
	Title    string
	Body     string
	Link     string
	LinkText string
}

// QuickAction is one of the four overview quick actions.
type QuickAction struct {
	ID          string
	Href        string
	Title       string
	Description string
	Icon        string
	Outcome     ActionOutcome
}

// ThemeOption is one choice in the appearance settings.
type ThemeOption struct {
	ID          string
	Label       string
	Description string
	Icon        string
}

// Build describes the running binary, shown in the footer and settings page.
type Build struct {
	Version string
	Mode    string
}

// view is the data handed to every page template.
type view struct {
	BenchmarkEnabled                           bool
	BenchmarkActive                            string
	BenchmarkModels                            []benchmark.Model
	BenchmarkHistory, BenchmarkRuns            []benchmark.Run
	BenchmarkTickets                           map[string]string
	ImportEnabled                              bool
	Administration                             *Administration
	Sessions                                   []adminauth.SessionInfo
	APIBase, APIKey                            string
	AdminTickets                               map[string]string
	ModelTargets                               []string
	ModelState                                 string
	ModelCatalog                               *ModelCatalog
	Observe, ModelStoreEnabled, DesktopEnabled bool
	DeviceSettings                             *DeviceSettings
	ControlID, ControlArea, Confirmation       string
	Title                                      string
	ActiveNav                                  string
	Snapshot                                   Snapshot

	// SourceLabel states where the rendered numbers come from. The prototype
	// always renders the sample marker.
	SourceLabel string
	// Sample is true when the snapshot is simulated rather than read from a
	// device. Templates use it to render the visible "sample" marker.
	Sample bool

	Nonce         string
	CSRF          string
	Authenticated bool
	AppID         string
	AppTarget     string
	Gallery       []GalleryApp
	AppResult     *AppResult
	Build         Build

	Stats        []Stat
	Actions      []QuickAction
	DeviceFields []Field

	RecentModels  []ModelInfo
	InstalledApps []AppInfo
	Models        []ModelInfo
	Apps          []AppInfo
	Interfaces    []InterfaceInfo
	DNS           []string
	Gateway       string

	Query   string
	Outcome *ActionOutcome
	Action  string

	ThemeOptions []ThemeOption

	// ThemePref is the stored appearance preference: system, light or dark.
	ThemePref string
	// ThemeAttr is the resolved theme rendered on the document element. It is
	// empty when the operating system preference should decide.
	ThemeAttr string
	// Path is the requested path, used by the not found page.
	Path string

	// ErrorMessage is set on the error page only.
	ErrorMessage string
}

// actionOutcomes describes what each quick action does in this prototype.
//
// The prototype has no device connection, so an action must never look like it
// changed device state. Each outcome names the operation, states plainly that
// nothing happened, and points at the page where the real work would live.
var actionOutcomes = map[string]ActionOutcome{
	"open-chat": {
		Title:    "Open Chat",
		Body:     "Chat is served by the device's own inference endpoint. This preview build has no device connection, so no chat session was opened and no model was loaded.",
		Link:     "/models",
		LinkText: "See the models a chat would use",
	},
	"upload-model": {
		Title:    "Upload Model",
		Body:     "A model upload writes to the device's model store. This preview build has no device connection and does not accept uploads, so nothing was uploaded and the model list is sample data.",
		Link:     "/models",
		LinkText: "Browse the model list",
	},
	"install-app": {
		Title:    "Install App",
		Body:     "Installing an app changes device state. Nothing was installed: this preview build has no device connection and the catalogue below is sample data.",
		Link:     "/apps",
		LinkText: "Browse installed apps",
	},
	"check-updates": {
		Title:    "Check Updates",
		Body:     "An update check queries the device's package feeds. No check was performed and nothing was changed: this preview build has no device connection.",
		Link:     "/settings",
		LinkText: "Open settings",
	},
}

// quickActions returns the four overview quick actions in display order.
func quickActions() []QuickAction {
	order := []struct{ id, title, description, icon string }{
		{
			id:          "open-chat",
			title:       "Open Chat",
			description: "Start a conversation with the loaded model.",
			icon:        "icon-chat",
		},
		{
			id:          "upload-model",
			title:       "Upload Model",
			description: "Review the device model staging options.",
			icon:        "icon-upload",
		},
		{
			id:          "install-app",
			title:       "Install App",
			description: "Add a packaged service to the device.",
			icon:        "icon-grid",
		},
		{
			id:          "check-updates",
			title:       "Check Updates",
			description: "Compare installed packages with their feeds.",
			icon:        "icon-refresh",
		},
	}
	actions := make([]QuickAction, 0, len(order))
	for _, item := range order {
		actions = append(actions, QuickAction{
			ID:          item.id,
			Title:       item.title,
			Description: item.description,
			Icon:        item.icon,
			Outcome:     actionOutcomes[item.id],
		})
	}
	return actions
}

// themeOptions returns the appearance choices offered on the settings page.
func themeOptions() []ThemeOption {
	return []ThemeOption{
		{
			ID:          "system",
			Label:       "System",
			Description: "Follow the operating system light or dark preference.",
			Icon:        "icon-monitor",
		},
		{
			ID:          "light",
			Label:       "Light",
			Description: "Always use the light Concept D palette.",
			Icon:        "icon-sun",
		},
		{
			ID:          "dark",
			Label:       "Dark",
			Description: "Always use the dark Concept D palette.",
			Icon:        "icon-moon",
		},
	}
}

// summaryStats returns the three small summary cards on the overview.
func summaryStats(s Snapshot) []Stat {
	loaded := 0
	for _, m := range s.Models {
		if m.Status == "loaded" {
			loaded++
		}
	}
	running := 0
	for _, a := range s.Apps {
		if a.Status == "running" {
			running++
		}
	}
	return []Stat{
		{
			Label:  "Models loaded",
			Value:  fmt.Sprintf("%d", loaded),
			Detail: fmt.Sprintf("of %d available", len(s.Models)),
			Icon:   "icon-cube",
			Tone:   "accent",
		},
		{
			Label:  "Apps running",
			Value:  fmt.Sprintf("%d", running),
			Detail: fmt.Sprintf("of %d installed", len(s.Apps)),
			Icon:   "icon-grid",
			Tone:   "ok",
		},
		{
			Label:  "Storage used",
			Value:  s.Device.StorageUsed,
			Detail: fmt.Sprintf("of %s total", s.Device.StorageTotal),
			Icon:   "icon-drive",
			Tone:   "muted",
		},
	}
}

// deviceFields returns the compact device information panel contents.
//
// The panel sits beside the device on wide screens and folds away on a
// phone, so it holds the secondary values only. The address, the uptime and
// the hostname already appear in the hero beside it, and the storage figure
// is already one of the summary statistics, so repeating any of them here
// would say the same thing twice on one screen. The identity of the device
// lives on the settings page.
func deviceFields(s Snapshot) []Field {
	d := s.Device
	return []Field{
		{Label: "Operating system", Value: d.OS},
		{Label: "Architecture", Value: d.Architecture},
		{Label: "Firmware", Value: d.Firmware},
		{Label: "Temperature", Value: d.Temperature},
		{Label: "Memory", Value: fmt.Sprintf("%s used of %s", d.MemoryUsed, d.MemoryTotal)},
		{Label: "CPU", Value: d.CPU},
	}
}

// filterModels returns the models whose name, format or quantisation match the
// query. An empty query returns the full list.
func filterModels(models []ModelInfo, query string) []ModelInfo {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return models
	}
	filtered := make([]ModelInfo, 0, len(models))
	for _, m := range models {
		haystack := strings.ToLower(strings.Join([]string{m.Name, m.Format, m.Quant, m.Runtime}, " "))
		if strings.Contains(haystack, query) {
			filtered = append(filtered, m)
		}
	}
	return filtered
}

// templateFuncs are the helpers available to every template.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"benchmarkNumber": benchmarkNumber,
		"progressPercent": func(value *float64) string {
			if value == nil {
				return ""
			}
			return fmt.Sprintf("%.0f", *value)
		},
		"icon":  icon,
		"join":  strings.Join,
		"lower": strings.ToLower,
		"plural": func(n int, one, many string) string {
			if n == 1 {
				return one
			}
			return many
		},
	}
}
