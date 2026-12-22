package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDistFS embed.FS

// DistFS returns the Vue 3 compiled SaaS SPA filesystem rooted at dist/.
func DistFS() fs.FS {
	sub, err := fs.Sub(rawDistFS, "dist")
	if err != nil {
		return rawDistFS
	}
	return sub
}
