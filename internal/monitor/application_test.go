package monitor

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadConfigDefaultsRetentionPolicy(t *testing.T) {
	for _, key := range []string{
		"TRAFFIC_MONITOR_LISTEN",
		"MIHOMO_URL",
		"MIHOMO_SECRET",
		"TRAFFIC_MONITOR_DB",
		"TRAFFIC_MONITOR_POLL_INTERVAL_MS",
		"TRAFFIC_MONITOR_POLL_INTERVAL",
		"TRAFFIC_MONITOR_RETENTION_DAYS",
		"TRAFFIC_MONITOR_AGG_RETENTION_DAYS",
		"TRAFFIC_MONITOR_ALLOWED_ORIGIN",
	} {
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unsetenv %s: %v", key, err)
		}
	}

	if err := os.Setenv("CLASH_API", "http://10.0.0.2:9090"); err != nil {
		t.Fatalf("setenv CLASH_API: %v", err)
	}
	if err := os.Setenv("CLASH_SECRET", "legacy-secret"); err != nil {
		t.Fatalf("setenv CLASH_SECRET: %v", err)
	}
	if err := os.Setenv("TRAFFIC_MONITOR_DB", "/tmp/override.db"); err != nil {
		t.Fatalf("setenv TRAFFIC_MONITOR_DB: %v", err)
	}
	if err := os.Setenv("TRAFFIC_MONITOR_RETENTION_DAYS", "90"); err != nil {
		t.Fatalf("setenv TRAFFIC_MONITOR_RETENTION_DAYS: %v", err)
	}
	if err := os.Setenv("TRAFFIC_MONITOR_AGG_RETENTION_DAYS", "120"); err != nil {
		t.Fatalf("setenv TRAFFIC_MONITOR_AGG_RETENTION_DAYS: %v", err)
	}

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}

	if cfg.ListenAddr != "127.0.0.1:18080" {
		t.Fatalf("expected loopback listen addr default, got %q", cfg.ListenAddr)
	}
	if cfg.MihomoURL != "" {
		t.Fatalf("expected mihomo url default to be empty, got %q", cfg.MihomoURL)
	}
	if cfg.MihomoSecret != "" {
		t.Fatalf("expected mihomo secret default to be empty, got %q", cfg.MihomoSecret)
	}
	original := isContainerRuntime
	isContainerRuntime = func() bool { return false }
	t.Cleanup(func() {
		isContainerRuntime = original
	})
	if defaultDatabasePath() != "./data/traffic_monitor.db" {
		t.Fatalf("expected local default database path to be ./data/traffic_monitor.db, got %q", defaultDatabasePath())
	}
}

func TestResolveMihomoSettingsUsesEnvironmentAndPersists(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatalf("openDatabase: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	if err := saveMihomoSettings(db, mihomoSettings{
		URL:    "http://db.example:9090",
		Secret: "db-secret",
	}); err != nil {
		t.Fatalf("saveMihomoSettings: %v", err)
	}

	got, err := resolveMihomoSettings(db, "http://env.example:9090/", "env-secret")
	if err != nil {
		t.Fatalf("resolveMihomoSettings: %v", err)
	}

	if got.URL != "http://env.example:9090" {
		t.Fatalf("expected env url to win, got %q", got.URL)
	}
	if got.Secret != "env-secret" {
		t.Fatalf("expected env secret to win, got %q", got.Secret)
	}

	stored, err := loadMihomoSettings(db)
	if err != nil {
		t.Fatalf("loadMihomoSettings: %v", err)
	}
	if stored != got {
		t.Fatalf("expected stored settings to match resolved settings, got %+v want %+v", stored, got)
	}
}

func TestResolveMihomoSettingsFallsBackToStoredValues(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatalf("openDatabase: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	want := mihomoSettings{
		URL:    "http://stored.example:9090",
		Secret: "stored-secret",
	}
	if err := saveMihomoSettings(db, want); err != nil {
		t.Fatalf("saveMihomoSettings: %v", err)
	}

	got, err := resolveMihomoSettings(db, "", "")
	if err != nil {
		t.Fatalf("resolveMihomoSettings: %v", err)
	}

	if got != want {
		t.Fatalf("expected stored settings fallback, got %+v want %+v", got, want)
	}
}

func TestDefaultDatabasePathUsesContainerDataDir(t *testing.T) {
	original := isContainerRuntime
	isContainerRuntime = func() bool { return true }
	t.Cleanup(func() {
		isContainerRuntime = original
	})

	if defaultDatabasePath() != "/data/traffic_monitor.db" {
		t.Fatalf("expected container default database path to be /data/traffic_monitor.db, got %q", defaultDatabasePath())
	}
}

func TestOpenDatabaseCreatesParentDirectory(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "traffic_monitor.db")

	db, err := openDatabase(dbPath)
	if err != nil {
		t.Fatalf("openDatabase: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	if _, err := os.Stat(filepath.Dir(dbPath)); err != nil {
		t.Fatalf("expected parent dir to exist: %v", err)
	}
}

func TestApplicationServesAndShutsDownIdempotently(t *testing.T) {
	app, err := newApplication(config{ListenAddr: "127.0.0.1:0"}, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatalf("newApplication: %v", err)
	}

	app.start()

	resp, err := http.Get(fmt.Sprintf("http://%s/health", app.listener.Addr()))
	if err != nil {
		t.Fatalf("health request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "ok") {
		t.Fatalf("unexpected health response: %d %s", resp.StatusCode, body)
	}

	if err := app.shutdown(); err != nil {
		t.Fatalf("first shutdown: %v", err)
	}
	if err := app.shutdown(); err != nil {
		t.Fatalf("second shutdown must be idempotent: %v", err)
	}

	if _, err := http.Get(fmt.Sprintf("http://%s/health", app.listener.Addr())); err == nil {
		t.Fatal("expected server to refuse connections after shutdown")
	}
}

func TestApplicationPortConflictFailsSynchronously(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("blocker listen: %v", err)
	}
	defer blocker.Close()

	app, err := newApplication(config{ListenAddr: blocker.Addr().String()}, filepath.Join(t.TempDir(), "traffic.db"))
	if err == nil {
		app.shutdown()
		t.Fatal("expected newApplication to fail while the port is occupied")
	}
	if app != nil {
		t.Fatal("expected nil application on listen failure")
	}
}

func TestApplicationServerErrorReachesErrorsChannel(t *testing.T) {
	app, err := newApplication(config{ListenAddr: "127.0.0.1:0"}, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatalf("newApplication: %v", err)
	}

	app.start()
	if err := app.listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	select {
	case err := <-app.errors():
		if err == nil {
			t.Fatal("expected non-nil server error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server error")
	}

	if err := app.shutdown(); err != nil {
		t.Fatalf("shutdown after server error: %v", err)
	}
}

func TestApplicationShutdownSkipsFlushWhenCollectorStuck(t *testing.T) {
	svc := newTestService(t)

	previousTimeout := collectorShutdownTimeout
	collectorShutdownTimeout = 200 * time.Millisecond
	t.Cleanup(func() { collectorShutdownTimeout = previousTimeout })

	bucketStart := (time.Now().UnixMilli() / 60000) * 60000
	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{
		BucketStart: bucketStart,
		BucketEnd:   bucketStart + 60000,
		SourceIP:    "192.168.1.2",
		Host:        "stuck.example",
		Process:     "chrome",
		Outbound:    "DIRECT",
		Chains:      `["DIRECT"]`,
		RuleGroup:   unknownRuleGroup,
		Upload:      10,
		Download:    5,
		Count:       1,
	}

	app := &application{
		cfg:           config{ListenAddr: "127.0.0.1:0"},
		db:            svc.db,
		svc:           svc,
		server:        &http.Server{Handler: svc.routes(), ReadHeaderTimeout: 5 * time.Second},
		ctx:           context.Background(),
		cancel:        func() {},
		collectorDone: make(chan struct{}),
		serverErr:     make(chan error, 1),
	}

	err := app.shutdown()
	if err == nil {
		t.Fatal("expected shutdown error while the collector is stuck")
	}
	if !strings.Contains(err.Error(), "skipping final flush") {
		t.Fatalf("expected skip-final-flush error, got %v", err)
	}

	var flushed int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated`).Scan(&flushed); err != nil {
		t.Fatalf("query aggregated after skipped flush: %v", err)
	}
	if flushed != 0 {
		t.Fatalf("expected no aggregates flushed during timed-out shutdown, got %d", flushed)
	}
}
