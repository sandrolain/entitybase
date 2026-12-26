// Package adminui provides the embedded admin UI assets.
package adminui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// Assets returns the embedded UI files and whether index.html is present.
func Assets() (fs.FS, bool) {
	assets, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, false
	}
	return assets, hasIndexHTML(assets)
}

func hasIndexHTML(assets fs.FS) bool {
	info, err := fs.Stat(assets, "index.html")
	return err == nil && info.Mode().IsRegular()
}
