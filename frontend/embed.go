// Package frontend embeds the static web assets (plain HTML, CSS and ES
// modules; no frontend framework or Node.js runtime required) into the
// desktop binary.
package frontend

import (
	"embed"
	"io/fs"
)

// distFS holds the static frontend. "all:" also embeds files whose names start
// with "." or "_" so the build is not surprised by such assets.
//
//go:embed all:dist
var distFS embed.FS

// FS returns the embedded frontend rooted at the dist directory.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		// The embedded FS always contains dist; this cannot happen at runtime.
		panic(err)
	}
	return sub
}
