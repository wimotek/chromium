package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	skip        bool
}

func (w *gzipResponseWriter) initCompression() {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	ct := strings.ToLower(w.Header().Get("Content-Type"))
	if w.Header().Get("Content-Encoding") != "" ||
		strings.Contains(ct, "application/zip") ||
		strings.Contains(ct, "application/octet-stream") ||
		strings.Contains(ct, "application/gzip") ||
		strings.Contains(ct, "image/png") ||
		strings.Contains(ct, "image/jpeg") ||
		strings.Contains(ct, "image/webp") ||
		strings.Contains(ct, "text/event-stream") {
		w.skip = true
		return
	}
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Add("Vary", "Accept-Encoding")
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(w.ResponseWriter)
	w.gz = gz
}

func (w *gzipResponseWriter) WriteHeader(statusCode int) {
	if statusCode == http.StatusNoContent || statusCode == http.StatusNotModified || (statusCode >= 100 && statusCode < 200) {
		w.wroteHeader = true
		w.skip = true
		w.ResponseWriter.WriteHeader(statusCode)
		return
	}
	w.initCompression()
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(p))
		}
		w.initCompression()
	}
	if w.skip || w.gz == nil {
		return w.ResponseWriter.Write(p)
	}
	return w.gz.Write(p)
}

func (w *gzipResponseWriter) Close() {
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz.Reset(io.Discard)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
	}
}

func shouldSkipGzipPath(urlPath string) bool {
	if strings.HasPrefix(urlPath, "/api/admin/backup/download") ||
		strings.HasPrefix(urlPath, "/api/export/") {
		return true
	}
	ext := strings.ToLower(path.Ext(urlPath))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".woff2", ".zip", ".gz", ".br":
		return true
	}
	return false
}

// gzipMiddleware transparently compresses HTML, JS, CSS, SVG, and JSON responses
// using pooled BestSpeed gzip writers to drastically cut hosted login page transfer time.
func gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			r.Header.Get("Upgrade") != "" ||
			!strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") ||
			shouldSkipGzipPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

type cachedStaticAsset struct {
	raw         []byte
	gzipped     []byte
	contentType string
	etag        string
	immutable   bool
}

type staticAssetCache struct {
	fsys  fs.FS
	items sync.Map
}

func newStaticAssetCache(fsys fs.FS) *staticAssetCache {
	return &staticAssetCache{fsys: fsys}
}

func isCompressibleAssetExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".js", ".mjs", ".css", ".svg", ".json", ".html", ".txt", ".xml", ".map":
		return true
	}
	return false
}

func (c *staticAssetCache) load(cleanPath string) (*cachedStaticAsset, bool) {
	if v, ok := c.items.Load(cleanPath); ok {
		return v.(*cachedStaticAsset), true
	}
	data, err := fs.ReadFile(c.fsys, cleanPath)
	if err != nil {
		return nil, false
	}
	ext := strings.ToLower(path.Ext(cleanPath))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	var gzBytes []byte
	if len(data) >= 256 && isCompressibleAssetExt(ext) {
		var buf bytes.Buffer
		gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = gz.Write(data)
		_ = gz.Close()
		if buf.Len() > 0 && buf.Len() < len(data) {
			gzBytes = buf.Bytes()
		}
	}

	asset := &cachedStaticAsset{
		raw:         data,
		gzipped:     gzBytes,
		contentType: ct,
		etag:        etag,
		immutable:   strings.HasPrefix(cleanPath, "assets/"),
	}
	c.items.Store(cleanPath, asset)
	return asset, true
}

func (c *staticAssetCache) serve(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	asset, ok := c.load(cleanPath)
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("ETag", asset.etag)
	if asset.immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, asset.etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	if len(asset.gzipped) > 0 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(asset.gzipped)
		return true
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.raw)
	return true
}

// buildPublicBootPayload returns the initial public hydration state (config,
// connectors, auth policy, per-client login theme, and session cookie presence)
// in memory with zero database queries.
func (s *appServer) buildPublicBootPayload(r *http.Request) map[string]any {
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	authReqID := strings.TrimSpace(r.URL.Query().Get("auth_req"))
	hasCookie := false
	if c, err := r.Cookie(adminSessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		hasCookie = true
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var oauthReqMeta map[string]any
	if authReqID != "" && strings.HasPrefix(authReqID, "wm_ar_") {
		if raw, ok := s.cacheGetLocked("oauth_req:" + authReqID); ok {
			var pending pendingAuthorizeRequest
			if json.Unmarshal([]byte(raw), &pending) == nil && pending.ClientID != "" {
				if clientID == "" {
					clientID = pending.ClientID
				}
				oauthReqMeta = map[string]any{
					"authReq":  authReqID,
					"clientId": pending.ClientID,
					"appName":  pending.AppName,
					"scope":    pending.Scope,
				}
			}
		}
	}

	theme := defaultLoginTheme("wimotek/Oauth")
	if clientID != "" {
		for _, a := range s.apps {
			if a.ClientID == clientID || a.ID == clientID {
				theme = s.effectivePublicThemeLocked(a)
				break
			}
		}
	}

	var initialUser *authUser
	var initialQuota *appQuotaStatus
	hasSession := false
	if hasCookie {
		if u, found, active := s.resolveConsoleActorLocked(r); found && active && (u.Role == "super_admin" || u.Role == "developer") {
			uCopy := u
			initialUser = &uCopy
			if u.Quota != nil {
				qCopy := *u.Quota
				initialQuota = &qCopy
			} else {
				q := s.resolveActorQuotaLocked(u)
				initialQuota = &q
			}
			hasSession = true
		}
	}

	payload := map[string]any{
		"config":     s.buildConfigPayloadLocked(r),
		"connectors": s.serializeConnectorsLocked(),
		"authPolicy": s.policy,
		"cacheStats": s.cacheStatsLocked(),
		"theme":      theme,
		"hasSession": hasSession,
	}
	if initialUser != nil {
		payload["initialUser"] = initialUser
		payload["initialQuota"] = initialQuota
	}
	if oauthReqMeta != nil {
		payload["oauthRequest"] = oauthReqMeta
	}
	return payload
}

// injectBootScript embeds window.__WIMOTEK_BOOT__ safely before </head> so the
// hosted login page renders on first paint with zero client API waterfall.
func injectBootScript(indexHTML []byte, payload any) []byte {
	raw, err := json.Marshal(payload)
	if err != nil {
		return indexHTML
	}
	// Escape HTML-sensitive characters to prevent script breakout (XSS-safe).
	safe := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	).Replace(string(raw))

	scriptTag := []byte(`<script>window.__WIMOTEK_BOOT__=` + safe + `;</script>`)
	idx := bytes.Index(indexHTML, []byte("</head>"))
	if idx == -1 {
		return append(indexHTML, scriptTag...)
	}
	out := make([]byte, 0, len(indexHTML)+len(scriptTag))
	out = append(out, indexHTML[:idx]...)
	out = append(out, scriptTag...)
	out = append(out, indexHTML[idx:]...)
	return out
}
