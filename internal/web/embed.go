package web

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:assets
var Assets embed.FS

// SubFS returns an fs.FS rooted at assets.
func SubFS() (fs.FS, error) {
	return fs.Sub(Assets, "assets")
}

// HTTPFS returns an http.FileSystem rooted at assets.
func HTTPFS() (http.FileSystem, error) {
	sub, err := SubFS()
	if err != nil {
		return nil, err
	}
	return http.FS(sub), nil
}

// HasRealSPA checks whether assets/200.html contains a real SPA or the build placeholder.
func HasRealSPA() bool {
	data, err := Assets.ReadFile("assets/200.html")
	if err != nil {
		return false
	}
	return !bytes.Contains(data, []byte("nodus-spa-placeholder"))
}
