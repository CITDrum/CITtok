// Package web embeds the HTML templates and static assets into the binary.
package web

import "embed"

// Templates holds html/template files.
//
//go:embed templates/*.html
var Templates embed.FS

// Static holds CSS, JS and icons served under /static/.
//
//go:embed static
var Static embed.FS
