//line docs/06-Frontend-UI-and-Packaging.md:640
package static

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var distFS embed.FS

// HTTPFileSystem exposes the embedded esbuild output directory for http.FileServer.
func HTTPFileSystem() http.FileSystem {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("embedded static dist missing: " + err.Error())
	}
	return http.FS(sub)
}
