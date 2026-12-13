package monitor

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHubAccessRequiresRoleDeviceAndTLS(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "hub.test")
	now := time.Now().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	view := strings.Repeat("a", 32)
	agent := strings.Repeat("b", 32)
	file := filepath.Join(t.TempDir(), "acl.json")
	save := func(a, b string) error {
		raw := fmt.Sprintf(`{"viewerSHA256":"%x","agentsSHA256":{"mac":"%x"}}`, sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b)))
		mustOK(t, os.WriteFile(file, []byte(raw), 0600))
		acl, err := loadAccess(file)
		h.cfg.Access = acl
		return err
	}
	if save(view, view) == nil {
		t.Fatal("shared token")
	}
	mustOK(t, save(view, agent))
	handler := h.routes()
	check := func(method, path, user, secret string, secure bool, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = "10.0.0.40:8080"
		r.Host = "hub.test"
		if secure {
			r.TLS = &tls.ConnectionState{}
			r.Header.Set("Origin", "https://hub.test")
		}
		if user != "" {
			r.SetBasicAuth(user, secret)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != want || strings.Contains(rec.Body.String(), agent) || strings.Contains(rec.Body.String(), view) {
			t.Fatalf("%s %s got %d want %d", method, path, rec.Code, want)
		}
	}
	check("GET", "/health", "", "", true, 200)
	check("GET", "/api/devices", "viewer", view, false, 403)
	check("GET", "/", "viewer", "wrong", true, 401)
	check("GET", "/api/devices", "agent.mac", agent, true, 401)
	check("GET", "/api/time", "viewer", view, true, 401)
	check("GET", "/api/time", "agent.mac", agent, true, 200)
	check("GET", "/", "viewer", view, true, 200)
	check("GET", "/api/devices", "viewer", view, true, 200)
	check("GET", "/api/auto-switch/events", "viewer", view, true, 403)
	check("DELETE", "/api/traffic/logs", "viewer", view, true, 403)
	check("POST", "/api/ingest/buckets", "viewer", view, true, 401)
	check("POST", "/api/ingest/buckets", "agent.other", agent, true, 401)
	// 使用测试服务器自带的证书和信任根，通过正常 Agent 入口上报。
	srv := httptest.NewTLSServer(handler)
	defer srv.Close()
	a := newSyncTestService(t, "mac", false, now)
	a.uploadURL = srv.URL
	a.uploadClient = srv.Client()
	a.cfg.uploadToken = agent
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "host", Upload: 1}}, now.UnixMilli()))
	ctx := context.Background()
	mustOK(t, a.syncOnce(ctx))
	batch := syncTestBatch(t, h, "other", syncTestBucket(now.UnixMilli(), 100))
	if err := a.sendUpload(ctx, a.uploadClient, batch); err == nil {
		t.Fatal("cross-device upload accepted")
	}
	var n int
	mustOK(t, h.db.QueryRow("SELECT COUNT(*) FROM devices WHERE device_id='other'").Scan(&n))
	if n != 0 {
		t.Fatal("unexpected device")
	}
	a.cfg.uploadToken = view
	if err := a.syncOnce(ctx); err == nil || !strings.Contains(err.Error(), "设备凭据") {
		t.Fatal("read-only credentials accepted or not diagnosed")
	}
}
func TestAccessConfigFailsClosed(t *testing.T) {
	for _, v := range []string{"ACCESS_FILE", "TLS_CERT", "TLS_KEY", "UPLOAD_TOKEN_FILE"} {
		t.Setenv("TRAFFIC_MONITOR_"+v, "")
	}
	cfg := config{HubMode: true, UploadURL: "http://hub.test"}
	f := filepath.Join(t.TempDir(), "input")
	mustOK(t, os.WriteFile(f, []byte(strings.Repeat("x", 32)), 0600))
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_TOKEN_FILE", f)
	if cfg.loadAccessSettings() == nil {
		t.Fatal("insecure URL accepted")
	}
	for _, url := range []string{"https://hub.test/api", "https://hub.test/?", "https://hub.test/#"} {
		cfg.UploadURL = url
		if cfg.loadAccessSettings() == nil {
			t.Fatal("not a root", url)
		}
	}
	cfg.UploadURL = "https://hub.test"
	mustOK(t, cfg.loadAccessSettings())
	cfg.UploadURL = "http://hub.test"
	r := httptest.NewRequest("GET", cfg.UploadURL, nil)
	if (&service{cfg: cfg}).signUpload(r) == nil || r.Header.Get("Authorization") != "" {
		t.Fatal("sent over HTTP")
	}
	t.Setenv("TRAFFIC_MONITOR_ACCESS_FILE", f)
	if cfg.loadAccessSettings() == nil {
		t.Fatal("access list without HTTPS")
	}
	for _, invalid := range []string{`{}`, `null`, `{"viewerSHA256":"bad","agentsSHA256":{}}`, `{"typo":true}`} {
		mustOK(t, os.WriteFile(f, []byte(invalid), 0600))
		if _, err := loadAccess(f); err == nil {
			t.Fatal("bad file accepted")
		}
	}
}

func TestRejectDuplicateAuthorizationFields(t *testing.T) {
	file := filepath.Join(t.TempDir(), "access.json")
	view := strings.Repeat("a", 64)
	agent := strings.Repeat("b", 64)
	for _, s := range []string{
		`{"viewerSHA256":"%s","agentsSHA256":{"a":"%s"},"agentsSHA256":{}}`,
		`{"viewerSHA256":"%s","agentsSHA256":{"a":"%s","a":"%s"}}`,
		`{"ViewerSHA256":"%s","agentsSHA256":{"a":"%s"}}`,
		`{"viewerSHA256":"%s","viewerSHA256":"%s","agentsSHA256":{}}`,
	} {
		args := []any{view, agent}
		if strings.Count(s, "%s") == 3 {
			args = append(args, strings.Repeat("d", 64))
		}
		mustOK(t, os.WriteFile(file, []byte(fmt.Sprintf(s, args...)), 0600))
		if _, err := loadAccess(file); err == nil {
			t.Fatal("ambiguous authorization accepted")
		}
	}
}
