package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed portal
var portalFiles embed.FS

// portal serves the web pages. They hold no data; the browser fetches that
// from the API like any other client.
func portal() http.Handler {
	files, err := fs.Sub(portalFiles, "portal")
	if err != nil {
		panic(err)
	}
	// One tag for all files, so that a new version replaces them together.
	sum := sha256.New()
	fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := fs.ReadFile(files, path)
			sum.Write(b)
		}
		return nil
	})
	tag := `"` + hex.EncodeToString(sum.Sum(nil)[:8]) + `"`
	serve := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; "+
			"form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		h.Set("ETag", tag)
		if r.Method != "GET" && r.Method != "HEAD" || strings.HasSuffix(r.URL.Path, "/") && r.URL.Path != "/" { // No directory listings.
			http.NotFound(w, r)
			return
		}
		serve.ServeHTTP(w, r)
	})
}
