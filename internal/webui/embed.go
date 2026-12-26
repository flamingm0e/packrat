//go:build webui

package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

func files() (fs.FS, bool) {
	sub, err := fs.Sub(embedded, "dist")
	return sub, err == nil
}
