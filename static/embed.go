// Package static embeds compiled and vendored web assets into the binary.
package static

import "embed"

// FS exposes static assets mounted under /static/.
//
//go:embed fonts/* favicon.svg icons.svg htmx.min.js site.css
var FS embed.FS
