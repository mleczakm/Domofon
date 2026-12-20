package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
)

// assetVersion is a fingerprint of the bundled styles, scripts and pictures. It is added to their addresses,
// so browsers fetch them again right after a release that changed them, and keep them otherwise.
var assetVersion = func() string {
	h := sha256.New()
	_ = fs.WalkDir(staticFS, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(staticFS, path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(data)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}()
