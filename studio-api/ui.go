package studio

import (
	"embed"
	"io/fs"
)

// The built web UI. `npm run build` in /studio-ui writes it to
// studio-api/ui/dist, which is committed so that `go build` needs no Node.
//
//go:embed all:ui
var uiFiles embed.FS

// BuiltInUI returns the UI files built into the binary, or nil when the UI
// was not built.
func BuiltInUI() fs.FS {
	sub, err := fs.Sub(uiFiles, "ui/dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
