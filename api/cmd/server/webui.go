package main

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed all:webdist
var embeddedWebFS embed.FS

// newSPAHandler serves the built Vue web client in standalone single-binary mode (either
// from WEB_DIR on disk or the embedded webdist/ bundle) with history-mode fallback.
func newSPAHandler() http.Handler {
	var fsys fs.FS
	if dir := strings.TrimSpace(os.Getenv("WEB_DIR")); dir != "" {
		if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !info.IsDir() {
			fsys = os.DirFS(dir)
		}
	}
	if fsys == nil {
		if sub, err := fs.Sub(embeddedWebFS, "webdist"); err == nil {
			if _, err := fs.Stat(sub, "index.html"); err == nil {
				fsys = sub
			}
		}
	}
	if fsys == nil {
		// Dev fallback when running API-only (e.g. Vite serves :5173 separately).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
	}

	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if clean == "" {
			clean = "index.html"
		}
		if info, err := fs.Stat(fsys, clean); err == nil && !info.IsDir() {
			if clean == "index.html" {
				w.Header().Set("Cache-Control", "no-store")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		// Never swallow missing API/asset files as HTML.
		if strings.HasPrefix(clean, "v1/") || strings.Contains(path.Base(clean), ".") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		indexBytes, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}
