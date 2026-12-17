package server

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// NewStaticHandler creates the frontend static resource handler served/proxied by Go:
// 1. If frontendProxy is set (e.g. http://127.0.0.1:5173), reverse-proxies to the frontend dev server.
// 2. Else if staticDir is set, serves static files from disk with SPA fallback.
// 3. Else serves embedded dist assets (go:embed) with SPA fallback and immutable asset caching.
func NewStaticHandler(embedded fs.FS, staticDir, frontendProxy string) (http.Handler, error) {
	if strings.TrimSpace(frontendProxy) != "" {
		target, err := url.Parse(frontendProxy)
		if err != nil {
			return nil, err
		}
		rp := httputil.NewSingleHostReverseProxy(target)
		origDirector := rp.Director
		rp.Director = func(req *http.Request) {
			origDirector(req)
			req.Host = target.Host
		}
		return rp, nil
	}

	var fsys fs.FS = embedded
	if strings.TrimSpace(staticDir) != "" {
		fsys = os.DirFS(staticDir)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		cleanPath := path.Clean("/" + r.URL.Path)
		relPath := strings.TrimPrefix(cleanPath, "/")
		if relPath == "" {
			relPath = "index.html"
		}

		// Try serving the exact requested file
		if serveFSFile(w, r, fsys, relPath) {
			return
		}

		// Do not SPA-fallback missing static asset paths
		if strings.HasPrefix(relPath, "assets/") || strings.Contains(path.Base(relPath), ".") {
			http.NotFound(w, r)
			return
		}

		// SPA history-mode fallback -> index.html
		if !serveFSFile(w, r, fsys, "index.html") {
			http.Error(w, "frontend assets unavailable; run `make build-web`", http.StatusServiceUnavailable)
		}
	}), nil
}

func serveFSFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, relPath string) bool {
	if fsys == nil {
		return false
	}
	f, err := fsys.Open(relPath)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	if ext := filepath.Ext(relPath); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
	}

	if strings.HasPrefix(relPath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}

	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
		return true
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return false
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
	return true
}
