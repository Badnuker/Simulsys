package webui

import (
	"embed"
	"io/fs"
)

//go:embed dist
var embeddedDistFS embed.FS

//go:embed fallback/index.html
var embeddedFallbackIndex []byte

// EmbeddedDistFS returns the embedded dist/ subtree (may contain only placeholder.txt
// when built without running Vite).
func EmbeddedDistFS() fs.FS {
	sub, err := fs.Sub(embeddedDistFS, "dist")
	if err != nil {
		panic("webui: embedded dist sub-fs: " + err.Error())
	}
	return sub
}
