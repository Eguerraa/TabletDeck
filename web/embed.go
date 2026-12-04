// Package web embeds the tablet UI (surface/) and the admin page (admin/) into the binary.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
)

//go:embed surface admin
var Files embed.FS

// SurfaceBuild is a short hash of the tablet UI files. Tablets reload when it changes, so a
// tablet left open picks up a new version after the hub restarts.
var SurfaceBuild = func() string {
	h := sha256.New()
	fs.WalkDir(Files, "surface", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := Files.ReadFile(p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}()
