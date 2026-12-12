package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func (s *service) routes() http.Handler {
	mux := http.NewServeMux()
	staticFS, err := fs.Sub(webAssets, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(staticFS))
	mux.HandleFunc("/LICENSE", s.handleLicense)
	mux.Handle("/", fileServer)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/api/devices", s.handleDevices)
	if s.hubMode {
		mux.HandleFunc("/api/time", s.handleTime)
		mux.HandleFunc("/api/ingest/buckets", s.handleIngestBuckets)
	}
	mux.HandleFunc("/api/settings", s.handleDashboardSettings)
	mux.HandleFunc("/api/settings/mihomo", s.handleMihomoSettings)
	mux.HandleFunc("/api/settings/domain-grouping", s.handleDomainGroupingSettings)
	mux.HandleFunc("/api/settings/direct-traffic-filter", s.handleDirectTrafficFilterSettings)
	mux.HandleFunc("/api/settings/retention", s.handleRetentionSettings)
	mux.HandleFunc("/api/auto-switch/settings", s.handleAutoSwitchSettings)
	mux.HandleFunc("/api/auto-switch/groups", s.handleAutoSwitchGroups)
	mux.HandleFunc("/api/auto-switch/events", s.handleAutoSwitchEvents)
	mux.HandleFunc("/api/traffic/aggregate", s.handleAggregate)
	mux.HandleFunc("/api/traffic/substats", s.handleSubstats)
	mux.HandleFunc("/api/traffic/proxy-stats", s.handleProxyStats)
	mux.HandleFunc("/api/traffic/devices-by-host", s.handleDevicesByHost)
	mux.HandleFunc("/api/traffic/devices-by-proxy-host", s.handleDevicesByProxyHost)
	mux.HandleFunc("/api/traffic/details", s.handleConnectionDetails)
	mux.HandleFunc("/api/traffic/trend", s.handleTrend)
	mux.HandleFunc("/api/traffic/logs", s.handleLogs)
	return s.withCORS(mux)
}

func (s *service) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, allowed := s.requestAccess(r); !allowed {
			http.Error(w, "local access only", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		isTopNavigation := r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
		if (origin != "" && origin != "http://"+r.Host) || (r.Header.Get("Sec-Fetch-Site") == "cross-site" && !isTopNavigation) {
			http.Error(w, "cross-origin access denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if s.hubMode && r.Method == http.MethodHead {
			r = r.Clone(r.Context())
			r.Method = http.MethodGet
		}
		next.ServeHTTP(w, r)
	})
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
		lanAllowed = (remoteIP.IsLoopback() || remoteIP.IsPrivate()) && trustedHost && hubLANRequestAllowed(r)
	}
	return loopback, err == nil && (loopback || lanAllowed)
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func hubLANRequestAllowed(r *http.Request) bool {
	path := r.URL.Path
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch path {
		case "/", "/index.html", "/app.js", "/styles.css", "/favicon.svg", "/LICENSE", "/health", "/api/time", "/api/devices":
			return true
		}
		return strings.HasPrefix(path, "/api/traffic/") || strings.HasPrefix(path, "/api/settings/")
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

	content, err := fs.ReadFile(webAssets, "LICENSE")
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
