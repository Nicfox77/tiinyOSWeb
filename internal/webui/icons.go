package webui

import "html/template"

// icons holds the original SVG artwork used across the interface.
//
// Every glyph is drawn for this prototype on a 24x24 grid with a 1.6 stroke
// and round caps, so the whole set shares one visual weight. The markup is
// authored here rather than in a template because the icon choice is
// sometimes dynamic, and Go templates need a constant name to execute
// another template.
//
// The icons are decorative: they are rendered with aria-hidden and always sit
// next to a text label, so they are never the only carrier of meaning.
var icons = map[string]template.HTML{
	"icon-device":   template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="2.6" y="6.8" width="18.8" height="10.4" rx="3"/><path d="M6.3 12h4.4"/><circle cx="17.3" cy="12" r="1.1"/></svg>`),
	"icon-overview": template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="3" y="3" width="7.5" height="8.5" rx="2"/><rect x="13.5" y="3" width="7.5" height="5" rx="2"/><rect x="3" y="14.5" width="7.5" height="6.5" rx="2"/><rect x="13.5" y="10.5" width="7.5" height="10.5" rx="2"/></svg>`),
	"icon-cube":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M12 2.8 20.5 7v10L12 21.2 3.5 17V7z"/><path d="M3.5 7 12 11.4 20.5 7"/><path d="M12 11.4v9.8"/></svg>`),
	"icon-grid":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="3.5" y="3.5" width="7" height="7" rx="2"/><rect x="13.5" y="3.5" width="7" height="7" rx="2"/><rect x="3.5" y="13.5" width="7" height="7" rx="2"/><rect x="13.5" y="13.5" width="7" height="7" rx="2"/></svg>`),
	"icon-network":  template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="4.8" r="2.3"/><circle cx="4.8" cy="18" r="2.3"/><circle cx="19.2" cy="18" r="2.3"/><path d="M10.6 6.9 6.2 16.1M13.4 6.9l4.4 9.2M7.1 18h9.8"/></svg>`),
	"icon-settings": template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M4 7h9M17 7h3M4 12h3M11 12h9M4 17h7M15 17h5"/><circle cx="15" cy="7" r="2"/><circle cx="9" cy="12" r="2"/><circle cx="13" cy="17" r="2"/></svg>`),
	"icon-chat":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M20 14.5a3 3 0 0 1-3 3H8l-4 3v-6.5a3 3 0 0 1-1-2.3V7.5a3 3 0 0 1 3-3h11a3 3 0 0 1 3 3z"/><path d="M8.5 9.5h7M8.5 12.5h4.5"/></svg>`),
	"icon-upload":   template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M12 16V4"/><path d="m7.5 8.5 4.5-4.5 4.5 4.5"/><path d="M4 16v2.5A2.5 2.5 0 0 0 6.5 21h11a2.5 2.5 0 0 0 2.5-2.5V16"/></svg>`),
	"icon-refresh":  template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M20 11a8 8 0 0 0-13.7-5.3L4 8"/><path d="M4 4v4h4"/><path d="M4 13a8 8 0 0 0 13.7 5.3L20 16"/><path d="M20 20v-4h-4"/></svg>`),
	"icon-sun":      template.HTML(`<svg class="icon icon-sun" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="4.2"/><path d="M12 2.8v2.4M12 18.8v2.4M4.5 4.5 6.2 6.2M17.8 17.8l1.7 1.7M2.8 12h2.4M18.8 12h2.4M4.5 19.5l1.7-1.7M17.8 6.2l1.7-1.7"/></svg>`),
	"icon-moon":     template.HTML(`<svg class="icon icon-moon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M20 14.4A8.4 8.4 0 0 1 9.6 4 8.4 8.4 0 1 0 20 14.4z"/></svg>`),
	"icon-monitor":  template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="2.8" y="4" width="18.4" height="12" rx="2.2"/><path d="M8.5 20h7M12 16v4"/></svg>`),
	"icon-info":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="8.6"/><path d="M12 11v5.2"/><path d="M12 7.9h.01"/></svg>`),
	"icon-menu":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M4 7h16M4 12h16M4 17h16"/></svg>`),
	"icon-search":   template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="11" cy="11" r="6.4"/><path d="m16 16 4 4"/></svg>`),
	"icon-drive":    template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="3" y="5" width="18" height="6" rx="2"/><rect x="3" y="13" width="18" height="6" rx="2"/><path d="M7 8h.01M7 16h.01"/></svg>`),
	"icon-clock":    template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="8.6"/><path d="M12 7.4V12l3 1.8"/></svg>`),
	"icon-check":    template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>`),
	"icon-arrow":    template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M5 12h13"/><path d="m12.5 6 6 6-6 6"/></svg>`),
	"icon-alert":    template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M12 3.8 21 19.6H3z"/><path d="M12 9.6v4.2"/><path d="M12 17h.01"/></svg>`),
	"icon-chip":     template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><rect x="7" y="7" width="10" height="10" rx="2"/><path d="M10 3.5v3.5M14 3.5v3.5M10 17v3.5M14 17v3.5M3.5 10H7M3.5 14H7M17 10h3.5M17 14h3.5"/></svg>`),
	"icon-chevron":  template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="m7 10 5 5 5-5"/></svg>`),

	// device-art is an original drawing of the device form factor: a small,
	// flat, horizontal box in silver and grey with two ports, a vent and one
	// small indicator. It is drawn from scratch with plain shapes, it is not
	// a copy of any vendor or official artwork, and it is wider than it is
	// tall so it sits beside the device facts instead of towering over them.
	// The parts carry their own classes so the stylesheet can theme them.
	"device-art": template.HTML(`<svg class="device-art" viewBox="0 0 240 92" aria-hidden="true" focusable="false">` +
		`<rect class="art-foot" x="34" y="66" width="20" height="6" rx="3"/>` +
		`<rect class="art-foot" x="186" y="66" width="20" height="6" rx="3"/>` +
		`<rect class="art-case" x="12" y="22" width="216" height="44" rx="11"/>` +
		`<path class="art-case-top" d="M23 22h194a11 11 0 0 1 11 11H12a11 11 0 0 1 11-11z"/>` +
		`<rect class="art-panel" x="26" y="40" width="188" height="18" rx="6"/>` +
		`<rect class="art-port" x="37" y="46" width="27" height="7" rx="2"/>` +
		`<rect class="art-port" x="71" y="47" width="14" height="5" rx="2.5"/>` +
		`<path class="art-vent" d="M99 45v8M108 45v8M117 45v8M126 45v8"/>` +
		`<circle class="art-led" cx="200" cy="49" r="3.2"/>` +
		`</svg>`),
}

// icon returns the markup of a named icon. An unknown name renders nothing
// rather than breaking the page.
func icon(name string) template.HTML {
	return icons[name]
}
