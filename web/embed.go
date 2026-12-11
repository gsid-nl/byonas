// Package web holds the built Vue app (web/dist), embedded into byonas-web.
// Build it with "make web" before building the Go binary; without it,
// byonas-web serves the API and a note instead of the app.
package web

import (
	"embed"
	"io/fs"
)

// dist always holds at least .keep (copied from web/public by Vite), so the
// embed pattern matches even before the first frontend build.
//
//go:embed all:dist
var dist embed.FS

// Dist returns the built app, rooted at dist/.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
