package monitor

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const dashboardDir = "web/dist"

type staticAsset struct {
	gzip        *staticAsset
	content     []byte
	contentType string
	etag        string
}

type staticAssetManifest map[string]staticAsset

func (s *service) assetFS() fs.FS {
	if s.staticFS != nil {
		return s.staticFS
	}
	return webAssets
}

func (s *service) staticManifest() staticAssetManifest {
	s.staticOnce.Do(func() {
		s.staticAssets, s.staticErr = loadStaticManifest(s.assetFS())
	})
	return s.staticAssets
}

func loadStaticManifest(root fs.FS) (staticAssetManifest, error) {
	if root == nil {
		return nil, nil
	}
	web, err := fs.Sub(root, dashboardDir)
	if err != nil {
		return nil, err
	}
	assets := make(staticAssetManifest)
	err = fs.WalkDir(web, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := fs.ReadFile(web, name)
		if err != nil {
			return err
		}
		asset := makeAsset(content, staticContentType(name, content))
		// 仅压缩公开静态文件，API 响应不经过这里。压缩和原文分别校验缓存。
		if len(content) >= 1024 {
			var buf bytes.Buffer
			writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			if err != nil {
				return err
			}
			if _, err := writer.Write(content); err != nil {
				return err
			}
			if err := writer.Close(); err != nil {
				return err
			}
			if buf.Len() < len(content) {
				compressed := makeAsset(buf.Bytes(), asset.contentType)
				asset.gzip = &compressed
			}
		}
		assets["/"+name] = asset
		return nil
	})
	if err != nil {
		return nil, err
	}
	if index, ok := assets["/index.html"]; ok {
		assets["/"] = index
	}
	return assets, nil
}

func makeAsset(content []byte, contentType string) staticAsset {
	sum := sha256.Sum256(content)
	return staticAsset{content: content, contentType: contentType, etag: fmt.Sprintf(`"%x"`, sum[:16])}
}

func acceptsGzip(header string) bool {
	wildcard := false
	for _, entry := range strings.Split(header, ",") {
		coding, options, _ := strings.Cut(entry, ";")
		allowed := true
		for _, option := range strings.Split(options, ";") {
			key, value, _ := strings.Cut(option, "=")
			if strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				allowed = err == nil && q > 0 && q <= 1
			}
		}
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "gzip":
			return allowed
		case "*":
			wildcard = allowed
		}
	}
	return wildcard
}

func staticContentType(name string, content []byte) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	}
	if mediaType := mime.TypeByExtension(ext); mediaType != "" {
		return mediaType
	}
	return http.DetectContentType(content)
}

func (assets staticAssetManifest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeMethodNotAllowed(w)
		return
	}
	asset, ok := assets[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if asset.gzip != nil {
		w.Header().Add("Vary", "Accept-Encoding")
		if acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")) {
			asset = *asset.gzip
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("ETag", asset.etag)
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(asset.content))
}

func (s *service) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/LICENSE", s.handleLicense)
	mux.Handle("/", s.staticManifest())
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/api/devices", s.handleDevices)
	mux.HandleFunc("/api/diagnostics", s.handleDiagnostics)
	if s.hubMode {
		mux.HandleFunc("/api/time", s.handleTime)
		mux.HandleFunc("/api/ingest/buckets", s.handleIngestBuckets)
	}
	mux.HandleFunc("/api/subscriptions/providers", s.handleProviders)
	mux.HandleFunc("/api/subscriptions", s.handleSubscriptions)
	mux.HandleFunc("/api/traffic/subscriptions", s.shareTraffic(s.handleSubscriptionUsage))
	mux.HandleFunc("/api/traffic/subscription-sources", s.shareTraffic(s.handleSubscriptionSources))
	mux.HandleFunc("/api/settings", s.handleDashboardSettings)
	mux.HandleFunc("/api/settings/mihomo", s.handleMihomoSettings)
	mux.HandleFunc("/api/settings/domain-grouping", s.handleDomainGroupingSettings)
	mux.HandleFunc("/api/settings/direct-traffic-filter", s.handleDirectTrafficFilterSettings)
	mux.HandleFunc("/api/settings/retention", s.handleRetentionSettings)
	mux.HandleFunc("/api/auto-switch/replay", s.handleSwitchReplay)
	mux.HandleFunc("/api/auto-switch/settings", s.handleAutoSwitchSettings)
	mux.HandleFunc("/api/auto-switch/groups", s.handleAutoSwitchGroups)
	mux.HandleFunc("/api/auto-switch/events", s.handleAutoSwitchEvents)
	mux.HandleFunc("/api/traffic/yesterday", s.shareTraffic(s.handleYesterday))
	mux.HandleFunc("/api/traffic/meter", s.shareTraffic(s.handleMeter))
	mux.HandleFunc("/api/traffic/plan", s.shareTraffic(s.handlePlan))
	mux.HandleFunc("/api/traffic/insights", s.shareTraffic(s.handleInsights))
	mux.HandleFunc("/api/traffic/explore", s.shareTraffic(s.handleExplore))
	mux.HandleFunc("/api/traffic/aggregate", s.shareTraffic(s.handleAggregate))
	mux.HandleFunc("/api/traffic/substats", s.shareTraffic(s.handleSubstats))
	mux.HandleFunc("/api/traffic/proxy-stats", s.shareTraffic(s.handleProxyStats))
	mux.HandleFunc("/api/traffic/devices-by-host", s.shareTraffic(s.handleDevicesByHost))
	mux.HandleFunc("/api/traffic/devices-by-proxy-host", s.shareTraffic(s.handleDevicesByProxyHost))
	mux.HandleFunc("/api/traffic/details", s.shareTraffic(s.handleConnectionDetails))
	mux.HandleFunc("/api/traffic/trend", s.shareTraffic(s.handleTrend))
	mux.HandleFunc("/api/traffic/logs", s.handleLogs)
	return s.withCORS(mux)
}

type headResponseWriter struct{ http.ResponseWriter }

func (headResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

func (s *service) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w = headResponseWriter{w}
		}
		local, allowed := s.requestAccess(r)
		if !allowed {
			http.Error(w, "local access only", http.StatusForbidden)
			return
		}
		if !s.authorize(w, r, local) {
			return
		}
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		origin := r.Header.Get("Origin")
		isTopNavigation := r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
		if (origin != "" && origin != scheme+r.Host) || (r.Header.Get("Sec-Fetch-Site") == "cross-site" && !isTopNavigation) {
			http.Error(w, "cross-origin access denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		// 在 ServeMux 规范化路径并重定向之前拒绝目录和穿越路径。
		if !validRequestPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/health" || r.URL.Path == "/LICENSE" {
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if s.hubMode && r.Method == http.MethodHead {
				r = r.Clone(r.Context())
				r.Method = http.MethodGet
			}
		}
		next.ServeHTTP(w, r)
	})
}

func validRequestPath(p string) bool {
	return p == "/" || (strings.HasPrefix(p, "/") && fs.ValidPath(p[1:]) && p != "/.")
}

// 反向代理或容器端口映射可能让浏览器地址与服务端看到的来源不一致。
func (s *service) requestAccess(r *http.Request) (local, allowed bool) {
	host, _, err := net.SplitHostPort(r.Host)
	if s.hubMode && err != nil {
		bareHost := strings.Trim(r.Host, "[]")
		if !strings.ContainsAny(bareHost, ":[]") || net.ParseIP(bareHost) != nil {
			host, err = bareHost, nil
		}
	}
	remoteHost, _, _ := net.SplitHostPort(r.RemoteAddr)
	remoteIP := net.ParseIP(remoteHost)
	loopback := remoteIP.IsLoopback() && isLoopbackHost(host)
	lanHost := os.Getenv("TRAFFIC_MONITOR_LAN_HOST")
	lanAllowed := false
	if s.hubMode {
		// Require a LAN address literal or the configured name so DNS
		// rebinding cannot turn an untrusted hostname into an allowed Host.
		trustedHost := isLoopbackHost(host) || (host != "" && host == lanHost) ||
			(lanHost == "" && net.ParseIP(host).IsPrivate())
		lanAllowed = (remoteIP.IsLoopback() || remoteIP.IsPrivate()) && trustedHost && s.hubLANRequestAllowed(r)
	}
	return loopback, err == nil && (loopback || lanAllowed)
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func (s *service) hubLANRequestAllowed(r *http.Request) bool {
	path := r.URL.Path
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch path {
		case "/LICENSE", "/health", "/api/time", "/api/devices":
			return true
		}
		if path == "/api" || strings.HasPrefix(path, "/api/") {
			return validRequestPath(path) && (strings.HasPrefix(path, "/api/traffic/") || strings.HasPrefix(path, "/api/settings/"))
		}
		_, ok := s.staticManifest()[path]
		return ok
	case http.MethodPost:
		return path == "/api/ingest/buckets"
	default:
		return false
	}
}

func (s *service) handleLicense(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeMethodNotAllowed(w)
		return
	}

	root := s.assetFS()
	if root == nil {
		http.Error(w, "license unavailable", http.StatusInternalServerError)
		return
	}
	content, err := fs.ReadFile(root, "LICENSE")
	if err != nil {
		http.Error(w, "license unavailable", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.ServeContent(w, r, "LICENSE", time.Time{}, bytes.NewReader(content))
}

func (s *service) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
}
