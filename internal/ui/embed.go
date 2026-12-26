package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embeddedDist embed.FS

const fallbackHTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>VecMesh Control Plane</title></head>
<body style="font-family:system-ui,sans-serif;background:#1e1f22;color:#e6e7ea;padding:40px">
<h1>VecMesh Control Plane</h1>
<p>Web UI assets were not bundled in this build. Run <code>make build</code> (or <code>make ui-build</code>) to compile and embed the React UI.</p>
</body>
</html>`

func staticHandler() http.Handler {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if clean != ".gitkeep" {
			if f, err := sub.Open(clean); err == nil {
				f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback to index.html for client-side routes (or placeholder if UI wasn't built).
		data, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fallbackHTML))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})
}
