package server

import (
	"embed"
	"net/http"
)

// The pharmacy's logo, the same files the dashboard serves. Assistant apps
// show it next to the connector (mcpserver lists the PNGs in serverInfo).
//
//go:embed icons
var iconFiles embed.FS

func iconHandler(name string) http.Handler {
	files := http.FileServerFS(iconFiles)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/icons/" + name
		files.ServeHTTP(w, r2)
	})
}
