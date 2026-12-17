// Package webui embeds the allowlisted assets produced by the frontend build.
package webui

import (
	"archive/zip"
	"bytes"
	"embed"
	"io/fs"
)

// The tracked zero-byte frontend.0.zip makes the pattern valid before npm build.
//
//go:embed dist/frontend.[01].zip
var dist embed.FS

// FS returns the built SPA filesystem.
func FS() (fs.FS, error) {
	bundle, err := dist.ReadFile("dist/frontend.1.zip")
	if err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
}
