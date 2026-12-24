package hubnet

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ServeEmbeddedSPA serves a Vue/Vite SPA from either an optional on-disk override directory
// or an embedded fs.FS compiled directly into the Go binary via //go:embed.
// When serveFrontend is false (separated/API-only mode), it responds with JSON service metadata.
func ServeEmbeddedSPA(
	w http.ResponseWriter,
	r *http.Request,
	embeddedFS fs.FS,
	externalDir string,
	serveFrontend bool,
	apiOnlyPayload map[string]any,
) {
	if !serveFrontend {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(apiOnlyPayload)
		return
	}

	// 1. Optional on-disk override directory (if user explicitly mounts/passes a custom frontend dist)
	if dir := strings.TrimSpace(externalDir); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
			serveDiskSPA(w, r, dir)
			return
		}
	}

	// 2. Embedded SPA inside the single Go binary
	if embeddedFS != nil {
		if _, err := fs.Stat(embeddedFS, "index.html"); err == nil {
			serveFS(w, r, embeddedFS)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(apiOnlyPayload)
}

// HasEmbeddedIndex reports whether embeddedFS contains a compiled index.html.
func HasEmbeddedIndex(embeddedFS fs.FS) bool {
	if embeddedFS == nil {
		return false
	}
	info, err := fs.Stat(embeddedFS, "index.html")
	return err == nil && !info.IsDir()
}

func isStaticAssetRequest(cleanPath string) bool {
	if strings.HasPrefix(cleanPath, "/assets/") {
		return true
	}
	ext := strings.ToLower(path.Ext(cleanPath))
	switch ext {
	case ".js", ".mjs", ".css", ".map", ".json", ".wasm", ".svg", ".ico", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".woff", ".woff2", ".ttf":
		return true
	default:
		return false
	}
}

func resolveStaticContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".ico":
		return "image/x-icon"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".wasm":
		return "application/wasm"
	default:
		return mime.TypeByExtension(ext)
	}
}

func serveDiskSPA(w http.ResponseWriter, r *http.Request, dir string) {
	cleanDir := filepath.Clean(dir)
	clean := path.Clean("/" + r.URL.Path)
	if clean == "/" || clean == "." {
		clean = "/index.html"
	}
	full := filepath.Join(cleanDir, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	if full == cleanDir || strings.HasPrefix(full, cleanDir+string(os.PathSeparator)) {
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			setStaticCacheHeaders(w, clean)
			if ct := resolveStaticContentType(path.Ext(clean)); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			http.ServeFile(w, r, full)
			return
		}
	}
	// Never return index.html for missing static assets/chunks (avoids silent MIME errors and blank async tabs).
	if isStaticAssetRequest(clean) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	http.ServeFile(w, r, filepath.Join(cleanDir, "index.html"))
}

func serveFS(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	clean := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	}

	if info, err := fs.Stat(fsys, rel); err == nil && !info.IsDir() {
		setStaticCacheHeaders(w, "/"+rel)
		writeFSFile(w, r, fsys, rel)
		return
	}

	// Never return index.html for missing static assets/chunks (avoids silent MIME errors and blank async tabs).
	if isStaticAssetRequest("/" + rel) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}

	// SPA client-side route fallback -> index.html
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	writeFSFile(w, r, fsys, "index.html")
}

func setStaticCacheHeaders(w http.ResponseWriter, cleanPath string) {
	if strings.HasPrefix(cleanPath, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	}
}

func writeFSFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, rel string) {
	data, err := fs.ReadFile(fsys, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(path.Ext(rel))
	if ct := resolveStaticContentType(ext); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", http.DetectContentType(data))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// ExportEmbeddedFrontend extracts all compiled frontend assets from embeddedFS to targetDir
// so users can deploy the frontend separately on Nginx, Baota, Caddy, or CDN.
func ExportEmbeddedFrontend(embeddedFS fs.FS, targetDir string) (int, error) {
	if embeddedFS == nil {
		return 0, fmt.Errorf("no embedded frontend bundle found in this binary")
	}
	if _, err := fs.Stat(embeddedFS, "index.html"); err != nil {
		return 0, fmt.Errorf("embedded frontend bundle is empty (index.html missing)")
	}
	outRoot := filepath.Clean(strings.TrimSpace(targetDir))
	if outRoot == "" || outRoot == "." {
		return 0, fmt.Errorf("target export directory is required")
	}
	if err := os.MkdirAll(outRoot, 0o755); err != nil {
		return 0, err
	}

	count := 0
	err := fs.WalkDir(embeddedFS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == "." || strings.HasSuffix(p, ".gitkeep") {
			return nil
		}
		dest := filepath.Join(outRoot, filepath.FromSlash(p))
		if dest != outRoot && !strings.HasPrefix(dest, outRoot+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in embedded fs: %s", p)
		}
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		src, err := embeddedFS.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		count++
		return nil
	})
	return count, err
}
