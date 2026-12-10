package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const webContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; frame-src 'self' blob:; " +
	"connect-src 'self' https: http://127.0.0.1:* http://localhost:*; font-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'"

func newWebStaticHandler(dir string) (http.Handler, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open server.web_dir: %w", err)
	}
	defer root.Close()
	index, err := root.Stat("index.html")
	if err != nil {
		return nil, fmt.Errorf("server.web_dir requires index.html: %w", err)
	}
	if !index.Mode().IsRegular() {
		return nil, fmt.Errorf("server.web_dir requires a regular index.html file")
	}
	file, err := root.Open("index.html")
	if err != nil {
		return nil, fmt.Errorf("read server.web_dir index.html: %w", err)
	}
	_ = file.Close()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveWebStatic(w, r, dir)
	}), nil
}

func serveWebStatic(w http.ResponseWriter, r *http.Request, dir string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if name == "" {
		name = "index.html"
	}
	localName, err := filepath.Localize(name)
	if err != nil || name == "." || strings.Contains(name, `\`) {
		http.Error(w, "invalid static file path", http.StatusBadRequest)
		return
	}
	// 将每次查找限制在静态目录内，包括符号链接。
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	info, err := root.Stat(localName)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		name, localName = "index.html", "index.html"
		info, err = root.Stat(localName)
	}
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := root.Open(localName)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	headers := w.Header()
	headers.Set("Content-Security-Policy", webContentSecurityPolicy)
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Referrer-Policy", "no-referrer")
	switch {
	case name == "index.html":
		headers.Set("Cache-Control", "no-cache")
	case strings.HasPrefix(name, "assets/"):
		headers.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, name, info.ModTime(), file)
}
