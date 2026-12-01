// Package web embeds the single-page front-end into the server binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html favicon.svg css js lib
var files embed.FS

// FS returns the embedded front-end.
func FS() fs.FS { return files }
