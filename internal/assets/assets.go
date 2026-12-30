// Package assets holds the CSS, JS and font files used by the documentation
// UIs, so they work without internet access.
package assets

import (
	"embed"
	"io/fs"
)

//go:embed files
var files embed.FS

// MvDocs returns the files used by the generated mv-docs UI (CodeMirror, fonts).
func MvDocs() fs.FS { return sub("files/mvdocs") }

// Swagger returns the Swagger UI files used by the library handler.
func Swagger() fs.FS { return sub("files/swagger") }

func sub(dir string) fs.FS {
	s, err := fs.Sub(files, dir)
	if err != nil {
		panic(err)
	}
	return s
}
