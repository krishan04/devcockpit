package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var distFS embed.FS

// StaticHandler serves the embedded React + xterm.js Web UI.
func StaticHandler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileSrv := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || len(r.URL.Path) > 6 && r.URL.Path[:6] == "/pair/" || len(r.URL.Path) > 3 && r.URL.Path[:3] == "/s/" {
			data, err := fs.ReadFile(sub, "index.html")
			if err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				_, _ = w.Write(data)
				return
			}
		}
		fileSrv.ServeHTTP(w, r)
	})
}
