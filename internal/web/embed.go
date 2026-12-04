package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static/index.html static/*.js static/*.css static/3rdpartylicenses.txt
var staticFiles embed.FS

func Handler() http.Handler {
	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	return http.FileServer(http.FS(sub))
}
