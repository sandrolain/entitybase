// Package adminui provides the embedded admin UI and content dashboard assets.
package adminui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

//go:embed all:dist-app
var embeddedDashboard embed.FS

// Assets returns the embedded admin UI files and whether index.html is present.
func Assets() (fs.FS, bool) {
	return embeddedAssets(embedded, "dist")
}

// DashboardAssets returns the embedded content dashboard files and whether index.html is present.
func DashboardAssets() (fs.FS, bool) {
	return embeddedAssets(embeddedDashboard, "dist-app")
}

func embeddedAssets(files embed.FS, dir string) (fs.FS, bool) {
	assets, err := fs.Sub(files, dir)
	if err != nil {
		return nil, false
	}
	return assets, hasIndexHTML(assets)
}

func hasIndexHTML(assets fs.FS) bool {
	info, err := fs.Stat(assets, "index.html")
	return err == nil && info.Mode().IsRegular()
}
