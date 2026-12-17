// Package web holds the static assets of the Pocket Console prototype.
//
// The assets are embedded into the binary so the console is a single,
// self-contained file that works without a network connection and without any
// third party CDN. Third-party assets include htmx and xterm.js. License notices are
// shipped beside the local bundles.
package web

import "embed"

// Static holds the embedded static asset tree. The tree is rooted at
// "static", so the served paths are /static/css/app.css,
// /static/js/app.js and so on.
//
// all: includes vendored ES module dependencies beginning with underscores.
//go:embed all:static
var Static embed.FS
