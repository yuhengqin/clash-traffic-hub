package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed LICENSE web/*
var webAssets embed.FS

const (
	productName            = "Clash Traffic Hub"
	defaultListenAddr      = "127.0.0.1:18080"
	defaultPollInterval    = 5 * time.Second
	aggregateFlushInterval = 10 * time.Minute
	summaryBucketSize      = int64(24 * time.Hour / time.Millisecond)
	summaryBuildInterval   = 10 * time.Minute
	defaultRetentionDays   = 30
	// Keep the WAL file bounded between hourly TRUNCATE checkpoints; with high
	// write volume (5s polls, per-connection deltas) the WAL can otherwise grow
	// to hundreds of MB, which slows every read that must merge it.
	walCheckpointInterval = 5 * time.Minute
)

var isContainerRuntime = func() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// collectorShutdownTimeout bounds the wait for the collector goroutine during
// shutdown. It is a variable so tests can shorten it.
var collectorShutdownTimeout = 5 * time.Second

type config struct {
	ListenAddr     string
	MihomoURL      string
	MihomoSecret   string
	DeviceID       string
	HubMode        bool
	UploadURL      string
	UploadInterval time.Duration
}

type mihomoSettings struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

type autoSwitchSettings struct {
	Enabled                 bool                    `json:"enabled"`
	ThresholdBytesPerMinute int64                   `json:"thresholdBytesPerMinute"`
	CooldownSeconds         int64                   `json:"cooldownSeconds"`
	RestoreEnabled          bool                    `json:"restoreEnabled"`
	RestoreQuietMinutes     int64                   `json:"restoreQuietMinutes"`
	GroupTargets            []autoSwitchGroupTarget `json:"groupTargets"`
}

type autoSwitchGroupTarget struct {
	GroupName   string `json:"groupName"`
	TargetProxy string `json:"targetProxy"`
	Enabled     bool   `json:"enabled"`
}

type autoSwitchExecutionResult struct {
	GroupName   string `json:"groupName"`
	TargetProxy string `json:"targetProxy"`
	Status      string `json:"status"`
	Message     string `json:"message,omitempty"`
}

type autoSwitchEvent struct {
	ID          int64                       `json:"id"`
	TriggeredAt int64                       `json:"triggeredAt"`
	Host        string                      `json:"host"`
	TotalBytes  int64                       `json:"totalBytes"`
	WindowStart int64                       `json:"windowStart"`
	WindowEnd   int64                       `json:"windowEnd"`
	Results     []autoSwitchExecutionResult `json:"results"`
	Error       string                      `json:"error"`
}

type autoRestoreSession struct {
	GroupName          string `json:"groupName"`
	OriginalProxy      string `json:"originalProxy"`
	CurrentProxy       string `json:"currentProxy"`
	LastTriggeredAt    int64  `json:"lastTriggeredAt"`
	LastTriggeredHost  string `json:"lastTriggeredHost"`
	LastTriggeredBytes int64  `json:"lastTriggeredBytes"`
}

type controllableProxyGroup struct {
	Name string   `json:"name"`
	Type string   `json:"type"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

type trafficLog struct {
	Timestamp     int64    `json:"timestamp"`
	SourceIP      string   `json:"sourceIP"`
	Host          string   `json:"host"`
	DestinationIP string   `json:"destinationIP"`
	Process       string   `json:"process"`
	Outbound      string   `json:"outbound"`
	Chains        []string `json:"chains"`
	RuleGroup     string   `json:"-"`
	Upload        int64    `json:"upload"`
	Download      int64    `json:"download"`
}

type aggregatedData struct {
	Label    string `json:"label"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Count    int64  `json:"count"`
}

type trendPoint struct {
	Archived         bool  `json:"archived,omitempty"`
	ArchivedUpload   int64 `json:"archivedUpload,omitempty"`
	ArchivedDownload int64 `json:"archivedDownload,omitempty"`
	Timestamp        int64 `json:"timestamp"`
	Upload           int64 `json:"upload"`
	Download         int64 `json:"download"`
}

type connectionDetail struct {
	DeviceID      string   `json:"deviceId"`
	DestinationIP string   `json:"destinationIP"`
	SourceIP      string   `json:"sourceIP"`
	Process       string   `json:"process"`
	Outbound      string   `json:"outbound"`
	Chains        []string `json:"chains"`
	Upload        int64    `json:"upload"`
	Download      int64    `json:"download"`
	Total         int64    `json:"total"`
	Count         int64    `json:"count"`
}

type connection struct {
	ID          string   `json:"id"`
	Upload      int64    `json:"upload"`
	Download    int64    `json:"download"`
	Chains      []string `json:"chains"`
	Rule        string   `json:"rule"`
	RulePayload string   `json:"rulePayload"`
	Metadata    struct {
		SourceIP      string `json:"sourceIP"`
		Host          string `json:"host"`
		DestinationIP string `json:"destinationIP"`
		Process       string `json:"process"`
	} `json:"metadata"`
}

type connectionsResponse struct {
	Connections   []connection `json:"connections"`
	UploadTotal   int64        `json:"uploadTotal"`
	DownloadTotal int64        `json:"downloadTotal"`
}

type mihomoProxyInfo struct {
	Type string   `json:"type"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

type mihomoProxiesResponse struct {
	Proxies map[string]mihomoProxyInfo `json:"proxies"`
}

type service struct {
	deviceID               string
	hubMode                bool
	uploadURL              string
	uploadInterval         time.Duration
	uploadClient           *http.Client
	clockOffsetMS          int64        // owned by the uploader
	lastLoggedShiftMS      int64        // owned by the uploader
	trafficMu              sync.RWMutex // protects buffer-to-database transfers and summary reads
	syncVer                int64        // protected by trafficMu
	remoteURL              string
	db                     *sql.DB
	client                 *http.Client
	now                    func() time.Time
	cfg                    config
	mu                     sync.Mutex
	mihomoSettings         mihomoSettings
	domainGroupingEnabled  bool
	filterDirectTraffic    bool
	lastConnections        map[string]connection
	collectorBaselineReady bool
	lastUploadTotal        int64
	lastDownloadTotal      int64
	lastAutoSwitchAt       int64
	lastAutoSwitchMin      int64
	lastCleanup            time.Time
	lastVacuum             time.Time
	lastCheckpoint         time.Time
	lastSummaryBuild       time.Time
	aggregateBuffer        map[string]*aggregatedEntry
	hostMinuteWindows      map[string]*hostTrafficWindow
	aggregateRetentionDays int
}

type aggregatedEntry struct {
	DeviceID      string
	BucketStart   int64
	BucketEnd     int64
	SourceIP      string
	Host          string
	DestinationIP string
	Process       string
	Outbound      string
	Chains        string
	RuleGroup     string
	Upload        int64
	Download      int64
	Count         int64
}

type hostTrafficWindow struct {
	BucketStart int64
	BucketEnd   int64
	TotalBytes  int64
}

// application owns the runtime components (database, service, HTTP server and
// collector) so that every platform entrypoint can start them and later stop
// them through one idempotent shutdown path.
type application struct {
	cfg           config
	db            *sql.DB
	svc           *service
	server        *http.Server
	listener      net.Listener
	ctx           context.Context
	cancel        context.CancelFunc
	collectorDone chan struct{}
	uploaderDone  chan struct{}
	serverErr     chan error
	shutdownOnce  sync.Once
	shutdownErr   error
}

func main() {
	if err := runPlatform(); err != nil {
		reportPlatformFatal(err)
		os.Exit(1)
	}
}

func newApplication(cfg config, dbPath string) (*application, error) {
	cfg.DeviceID = localDeviceID(cfg.DeviceID)
	if cfg.DeviceID == "all" {
		return nil, errors.New("TRAFFIC_MONITOR_DEVICE_ID cannot be all")
	}
	cfg.UploadInterval = uploadIntervalOrDefault(cfg.UploadInterval)
	db, err := openDatabaseForDevice(dbPath, cfg.DeviceID)
	if err != nil {
		return nil, err
	}

	app := &application{
		cfg:           cfg,
		db:            db,
		collectorDone: make(chan struct{}),
		serverErr:     make(chan error, 1),
	}

	closeDBOnError := func(cause error) (*application, error) {
		if closeErr := db.Close(); closeErr != nil {
			log.Printf("close database after failed startup: %v", closeErr)
		}
		return nil, cause
	}

	runtimeSettings, err := resolveMihomoSettings(db, cfg.MihomoURL, cfg.MihomoSecret)
	if err != nil {
		return closeDBOnError(fmt.Errorf("resolve mihomo settings: %w", err))
	}

	var syncVer int64
	if err := db.QueryRow(`SELECT COALESCE(MAX(sync_ver), 0) FROM traffic_aggregated WHERE device_id = ?`,
		cfg.DeviceID).Scan(&syncVer); err != nil {
		return closeDBOnError(fmt.Errorf("load local sync version: %w", err))
	}
	// The cursor can outlive every aggregate after retention or a manual clear.
	cursor, err := readUploadCursor(context.Background(), db, cfg.DeviceID)
	if err != nil {
		return closeDBOnError(fmt.Errorf("load upload cursor: %w", err))
	}
	syncVer = maxInt64(syncVer, cursor)

	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return closeDBOnError(fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err))
	}

	svc := &service{
		deviceID:               cfg.DeviceID,
		hubMode:                cfg.HubMode,
		uploadURL:              cfg.UploadURL,
		uploadInterval:         cfg.UploadInterval,
		syncVer:                syncVer,
		remoteURL:              getenv("TRAFFIC_MONITOR_REMOTE_URL", "http://192.168.0.105:18080"),
		db:                     db,
		client:                 &http.Client{Timeout: 10 * time.Second},
		now:                    time.Now,
		cfg:                    cfg,
		mihomoSettings:         runtimeSettings,
		domainGroupingEnabled:  loadDomainGroupingEnabled(db),
		filterDirectTraffic:    loadFilterDirectTraffic(db),
		aggregateRetentionDays: loadRetentionDays(db),
		lastConnections:        make(map[string]connection),
		lastVacuum:             time.Time{},
		aggregateBuffer:        make(map[string]*aggregatedEntry),
		hostMinuteWindows:      make(map[string]*hostTrafficWindow),
	}

	app.svc = svc
	app.listener = listener
	app.server = &http.Server{
		Handler:           svc.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	app.ctx, app.cancel = context.WithCancel(context.Background())

	return app, nil
}

func (a *application) start() {
	collectorDone := a.collectorDone
	go func() {
		defer close(collectorDone)
		a.svc.runCollector(a.ctx)
	}()

	if a.svc.uploadURL != "" {
		a.uploaderDone = make(chan struct{})
		go func() {
			defer close(a.uploaderDone)
			a.svc.runUploader(a.ctx)
		}()
	}

	go func() {
		log.Printf("%s listening on %s", productName, a.cfg.ListenAddr)
		if err := a.server.Serve(a.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case a.serverErr <- fmt.Errorf("http server: %w", err):
			default:
			}
		}
	}()
}

func (a *application) errors() <-chan error {
	return a.serverErr
}

func (a *application) shutdown() error {
	a.shutdownOnce.Do(func() {
		a.shutdownErr = a.shutdownApplication()
	})
	return a.shutdownErr
}

func (a *application) shutdownApplication() error {
	a.cancel()

	var errs []error

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	if err := a.server.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown server: %v", err)
		errs = append(errs, fmt.Errorf("shutdown server: %w", err))
	}

	workerCtx, stopWaiting := context.WithTimeout(context.Background(), collectorShutdownTimeout)
	defer stopWaiting()
	for _, worker := range []struct {
		name string
		done <-chan struct{}
	}{{"collector", a.collectorDone}, {"uploader", a.uploaderDone}} {
		if worker.done == nil {
			continue
		}
		select {
		case <-worker.done:
		case <-workerCtx.Done():
			errs = append(errs, fmt.Errorf("%s shutdown timed out", worker.name))
		}
	}

	if len(errs) > 0 {
		// HTTP handlers or the collector are still running; flushing or closing
		// the database now would race with them. Process exit closes the DB.
		errs = append(errs, errors.New("skipping final flush and database close: shutdown deadline exceeded"))
		return errors.Join(errs...)
	}

	var flushErr error
	if a.uploaderDone != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		flushErr = a.svc.flushAggregateEntriesContext(ctx, func(*aggregatedEntry) bool { return true })
		if err := a.svc.syncOnce(ctx); err != nil {
			log.Printf("final upload failed: %v", err)
		}
		cancel()
	} else {
		flushErr = a.svc.flushAggregateBuffer()
	}
	if flushErr != nil {
		errs = append(errs, fmt.Errorf("flush aggregate buffer: %w", flushErr))
	}
	if err := backfillSummary(a.db, time.Now().UnixMilli()); err != nil {
		log.Printf("build traffic summary on shutdown: %v", err)
		errs = append(errs, fmt.Errorf("build traffic summary: %w", err))
	}
	if err := a.db.Close(); err != nil {
		log.Printf("close database on shutdown: %v", err)
		errs = append(errs, fmt.Errorf("close database: %w", err))
	}
	return errors.Join(errs...)
}

var (
	defaultDeviceID  = ""
	defaultUploadURL = ""
)

func loadConfig() (config, error) {
	interval, err := time.ParseDuration(strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_UPLOAD_INTERVAL")))
	if err != nil {
		interval = defaultUploadInterval
	}
	hubMode := strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_HUB_MODE"))
	cfg := config{
		DeviceID:       localDeviceID(getenv("TRAFFIC_MONITOR_DEVICE_ID", defaultDeviceID)),
		HubMode:        hubMode == "1" || strings.EqualFold(hubMode, "true"),
		UploadURL:      strings.TrimRight(getenv("TRAFFIC_MONITOR_UPLOAD_URL", defaultUploadURL), "/"),
		UploadInterval: clampUploadInterval(interval),
		ListenAddr:     getenv("TRAFFIC_MONITOR_LISTEN", defaultListenAddr),
		MihomoURL:      strings.TrimRight(getenv("MIHOMO_URL", ""), "/"),
		MihomoSecret:   getenv("MIHOMO_SECRET", ""),
	}

	return cfg, nil
}

func defaultDatabasePath() string {
	if isContainerRuntime() {
		return "/data/traffic_monitor.db"
	}
	return "./data/traffic_monitor.db"
}

func openDatabase(path string) (*sql.DB, error) {
	return openDatabaseForDevice(path, "local")
}

func openDatabaseForDevice(path, deviceID string) (*sql.DB, error) {
	deviceID = localDeviceID(deviceID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}

	schema := `
	PRAGMA journal_mode=WAL;
	PRAGMA busy_timeout=5000;

	CREATE TABLE IF NOT EXISTS traffic_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp INTEGER NOT NULL,
		source_ip TEXT NOT NULL,
		host TEXT NOT NULL,
		destination_ip TEXT NOT NULL DEFAULT '',
		process TEXT NOT NULL,
		outbound TEXT NOT NULL,
		chains TEXT NOT NULL DEFAULT '[]',
		rule_group TEXT NOT NULL DEFAULT 'unknown',
		upload INTEGER NOT NULL,
		download INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS traffic_aggregated (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bucket_start INTEGER NOT NULL,
		bucket_end INTEGER NOT NULL,
		source_ip TEXT NOT NULL,
		host TEXT NOT NULL,
		destination_ip TEXT NOT NULL DEFAULT '',
		process TEXT NOT NULL,
		outbound TEXT NOT NULL,
		chains TEXT NOT NULL DEFAULT '[]',
		rule_group TEXT NOT NULL DEFAULT 'unknown',
		upload INTEGER NOT NULL,
		download INTEGER NOT NULL,
		count INTEGER NOT NULL,
		UNIQUE(bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
	);

	-- Only the timestamp index on traffic_logs is ever read (startup backfill);
	-- the other per-column indexes only amplified write cost for a write-only table.
	CREATE INDEX IF NOT EXISTS idx_traffic_logs_timestamp ON traffic_logs(timestamp);

	CREATE TABLE IF NOT EXISTS traffic_summary (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bucket_start INTEGER NOT NULL,
		bucket_end INTEGER NOT NULL,
		dimension TEXT NOT NULL,
		label TEXT NOT NULL,
		secondary_label TEXT NOT NULL DEFAULT '',
		upload INTEGER NOT NULL,
		download INTEGER NOT NULL,
		count INTEGER NOT NULL,
		UNIQUE(bucket_start, bucket_end, dimension, label, secondary_label)
	);

	CREATE TABLE IF NOT EXISTS app_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS auto_switch_group_targets (
		group_name TEXT PRIMARY KEY,
		target_proxy TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS auto_switch_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		triggered_at INTEGER NOT NULL,
		host TEXT NOT NULL,
		total_bytes INTEGER NOT NULL,
		window_start INTEGER NOT NULL,
		window_end INTEGER NOT NULL,
		results_json TEXT NOT NULL DEFAULT '[]',
		error TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS auto_restore_sessions (
		group_name TEXT PRIMARY KEY,
		original_proxy TEXT NOT NULL,
		current_proxy TEXT NOT NULL,
		last_triggered_at INTEGER NOT NULL,
		last_triggered_host TEXT NOT NULL DEFAULT '',
		last_triggered_bytes INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_auto_switch_events_triggered_at ON auto_switch_events(triggered_at DESC);
	`

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}

	for _, stmt := range []string{
		`ALTER TABLE traffic_logs ADD COLUMN destination_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE traffic_logs ADD COLUMN chains TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE traffic_logs ADD COLUMN rule_group TEXT NOT NULL DEFAULT 'unknown'`,
		`ALTER TABLE traffic_aggregated ADD COLUMN destination_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE traffic_aggregated ADD COLUMN chains TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE traffic_aggregated ADD COLUMN rule_group TEXT NOT NULL DEFAULT 'unknown'`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			db.Close()
			return nil, err
		}
	}

	// Drop legacy traffic_logs per-column indexes (source_ip/host/process/outbound/
	// rule_group). traffic_logs is write-only in production — the page reads
	// traffic_aggregated — so these indexes only amplified write amplification.
	for _, idx := range []string{
		"idx_traffic_logs_source_ip",
		"idx_traffic_logs_host",
		"idx_traffic_logs_process",
		"idx_traffic_logs_outbound",
		"idx_traffic_logs_rule_group",
	} {
		if _, err := db.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			db.Close()
			return nil, err
		}
	}

	if err := migrateDeviceSchema(db, deviceID); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate traffic database: %w", err)
	}

	nowMS := time.Now().UnixMilli()
	currentBucketStart := (nowMS / minuteMS) * minuteMS
	if err := backfillAggregatedLogsForDevice(db, deviceID, currentBucketStart); err != nil {
		db.Close()
		return nil, err
	}
	if err := backfillSummary(db, nowMS); err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}

func normalizeMihomoSettings(settings mihomoSettings) mihomoSettings {
	settings.URL = strings.TrimRight(strings.TrimSpace(settings.URL), "/")
	settings.Secret = strings.TrimSpace(settings.Secret)
	return settings
}

func loadMihomoSettings(db *sql.DB) (mihomoSettings, error) {
	rows, err := db.Query(`SELECT key, value FROM app_settings WHERE key IN ('mihomo_url', 'mihomo_secret')`)
	if err != nil {
		return mihomoSettings{}, err
	}
	defer rows.Close()

	var settings mihomoSettings
	for rows.Next() {
		var (
			key   string
			value string
		)
		if err := rows.Scan(&key, &value); err != nil {
			return mihomoSettings{}, err
		}
		switch key {
		case "mihomo_url":
			settings.URL = value
		case "mihomo_secret":
			settings.Secret = value
		}
	}
	if err := rows.Err(); err != nil {
		return mihomoSettings{}, err
	}

	return normalizeMihomoSettings(settings), nil
}

func saveMihomoSettings(db *sql.DB, settings mihomoSettings) error {
	settings = normalizeMihomoSettings(settings)

	tx, err := db.Begin()
	if err != nil {
		return err
	}

	for key, value := range map[string]string{
		"mihomo_url":    settings.URL,
		"mihomo_secret": settings.Secret,
	} {
		if _, err := tx.Exec(`
			INSERT INTO app_settings (key, value)
			VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, key, value); err != nil {
			tx.Rollback()
			return err
		}
	}

	return tx.Commit()
}

func loadDomainGroupingEnabled(db *sql.DB) bool {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'domain_grouping_enabled'`).Scan(&value)
	if err != nil {
		return true // default on
	}
	return value == "true"
}

func saveDomainGroupingEnabled(db *sql.DB, enabled bool) error {
	value := "false"
	if enabled {
		value = "true"
	}
	_, err := db.Exec(`
		INSERT INTO app_settings (key, value)
		VALUES ('domain_grouping_enabled', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, value)
	return err
}

func loadFilterDirectTraffic(db *sql.DB) bool {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'filter_direct_traffic'`).Scan(&value)
	if err != nil {
		return false // default off
	}
	return value == "true"
}

func saveFilterDirectTraffic(db *sql.DB, enabled bool) error {
	value := "false"
	if enabled {
		value = "true"
	}
	_, err := db.Exec(`
		INSERT INTO app_settings (key, value)
		VALUES ('filter_direct_traffic', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, value)
	return err
}

func loadRetentionDays(db *sql.DB) int {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'aggregate_retention_days'`).Scan(&value)
	if err != nil {
		return defaultRetentionDays
	}
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 {
		return defaultRetentionDays
	}
	return days
}

func saveRetentionDays(db *sql.DB, days int) error {
	_, err := db.Exec(`
		INSERT INTO app_settings (key, value)
		VALUES ('aggregate_retention_days', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, strconv.Itoa(days))
	return err
}

func resolveMihomoSettings(db *sql.DB, envURL, envSecret string) (mihomoSettings, error) {
	stored, err := loadMihomoSettings(db)
	if err != nil {
		return mihomoSettings{}, err
	}

	resolved := stored
	if strings.TrimSpace(envURL) != "" {
		resolved.URL = envURL
	}
	if strings.TrimSpace(envSecret) != "" {
		resolved.Secret = envSecret
	}
	resolved = normalizeMihomoSettings(resolved)

	if strings.TrimSpace(envURL) != "" || strings.TrimSpace(envSecret) != "" {
		if err := saveMihomoSettings(db, resolved); err != nil {
			return mihomoSettings{}, err
		}
	}

	return resolved, nil
}

func loadAutoSwitchSettings(db *sql.DB) (autoSwitchSettings, error) {
	rows, err := db.Query(`
		SELECT key, value
		FROM app_settings
		WHERE key IN (
			'auto_switch_enabled',
			'auto_switch_threshold_bytes_per_minute',
			'auto_switch_cooldown_seconds',
			'auto_restore_enabled',
			'auto_restore_quiet_minutes'
		)
	`)
	if err != nil {
		return autoSwitchSettings{}, err
	}
	defer rows.Close()

	settings := autoSwitchSettings{}
	for rows.Next() {
		var key string
		var value string
		if err := rows.Scan(&key, &value); err != nil {
			return autoSwitchSettings{}, err
		}

		switch key {
		case "auto_switch_enabled":
			settings.Enabled = value == "1"
		case "auto_switch_threshold_bytes_per_minute":
			settings.ThresholdBytesPerMinute, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		case "auto_switch_cooldown_seconds":
			settings.CooldownSeconds, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		case "auto_restore_enabled":
			settings.RestoreEnabled = value == "1"
		case "auto_restore_quiet_minutes":
			settings.RestoreQuietMinutes, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return autoSwitchSettings{}, err
	}

	groupRows, err := db.Query(`
		SELECT group_name, target_proxy, enabled
		FROM auto_switch_group_targets
		ORDER BY rowid ASC
	`)
	if err != nil {
		return autoSwitchSettings{}, err
	}
	defer groupRows.Close()

	for groupRows.Next() {
		var target autoSwitchGroupTarget
		var enabled int
		if err := groupRows.Scan(&target.GroupName, &target.TargetProxy, &enabled); err != nil {
			return autoSwitchSettings{}, err
		}
		target.Enabled = enabled == 1
		settings.GroupTargets = append(settings.GroupTargets, target)
	}
	if err := groupRows.Err(); err != nil {
		return autoSwitchSettings{}, err
	}

	return settings, nil
}

func saveAutoSwitchSettings(db *sql.DB, settings autoSwitchSettings) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}

	values := map[string]string{
		"auto_switch_enabled":                    "0",
		"auto_switch_threshold_bytes_per_minute": strconv.FormatInt(settings.ThresholdBytesPerMinute, 10),
		"auto_switch_cooldown_seconds":           strconv.FormatInt(settings.CooldownSeconds, 10),
		"auto_restore_enabled":                   "0",
		"auto_restore_quiet_minutes":             strconv.FormatInt(settings.RestoreQuietMinutes, 10),
	}
	if settings.Enabled {
		values["auto_switch_enabled"] = "1"
	}
	if settings.RestoreEnabled {
		values["auto_restore_enabled"] = "1"
	}

	for key, value := range values {
		if _, err := tx.Exec(`
			INSERT INTO app_settings (key, value)
			VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, key, value); err != nil {
			tx.Rollback()
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM auto_switch_group_targets`); err != nil {
		tx.Rollback()
		return err
	}

	stmt, err := tx.Prepare(`
		INSERT INTO auto_switch_group_targets (group_name, target_proxy, enabled)
		VALUES (?, ?, ?)
	`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()

	for _, target := range settings.GroupTargets {
		enabled := 0
		if target.Enabled {
			enabled = 1
		}
		if _, err := stmt.Exec(target.GroupName, target.TargetProxy, enabled); err != nil {
			tx.Rollback()
			return err
		}
	}

	return tx.Commit()
}

func insertAutoSwitchEvent(db *sql.DB, event autoSwitchEvent) error {
	resultsJSON, err := json.Marshal(event.Results)
	if err != nil {
		return err
	}

	_, err = db.Exec(`
		INSERT INTO auto_switch_events
		(triggered_at, host, total_bytes, window_start, window_end, results_json, error)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, event.TriggeredAt, event.Host, event.TotalBytes, event.WindowStart, event.WindowEnd, string(resultsJSON), event.Error)
	return err
}

func upsertAutoRestoreSession(db *sql.DB, session autoRestoreSession) error {
	_, err := db.Exec(`
		INSERT INTO auto_restore_sessions
		(group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(group_name) DO UPDATE SET
			original_proxy = excluded.original_proxy,
			current_proxy = excluded.current_proxy,
			last_triggered_at = excluded.last_triggered_at,
			last_triggered_host = excluded.last_triggered_host,
			last_triggered_bytes = excluded.last_triggered_bytes
	`, session.GroupName, session.OriginalProxy, session.CurrentProxy, session.LastTriggeredAt, session.LastTriggeredHost, session.LastTriggeredBytes)
	return err
}

func listAutoRestoreSessions(db *sql.DB) ([]autoRestoreSession, error) {
	rows, err := db.Query(`
		SELECT group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes
		FROM auto_restore_sessions
		ORDER BY group_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sessions := make([]autoRestoreSession, 0)
	for rows.Next() {
		var session autoRestoreSession
		if err := rows.Scan(
			&session.GroupName,
			&session.OriginalProxy,
			&session.CurrentProxy,
			&session.LastTriggeredAt,
			&session.LastTriggeredHost,
			&session.LastTriggeredBytes,
		); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}

	return sessions, rows.Err()
}

func deleteAutoRestoreSession(db *sql.DB, groupName string) error {
	_, err := db.Exec(`DELETE FROM auto_restore_sessions WHERE group_name = ?`, groupName)
	return err
}

func getAutoRestoreSession(db *sql.DB, groupName string) (autoRestoreSession, bool, error) {
	row := db.QueryRow(`
		SELECT group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes
		FROM auto_restore_sessions
		WHERE group_name = ?
	`, groupName)

	var session autoRestoreSession
	if err := row.Scan(
		&session.GroupName,
		&session.OriginalProxy,
		&session.CurrentProxy,
		&session.LastTriggeredAt,
		&session.LastTriggeredHost,
		&session.LastTriggeredBytes,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return autoRestoreSession{}, false, nil
		}
		return autoRestoreSession{}, false, err
	}

	return session, true, nil
}

func listAutoSwitchEvents(db *sql.DB, limit int) ([]autoSwitchEvent, error) {
	if limit <= 0 {
		limit = 50
	}

	rows, err := db.Query(`
		SELECT id, triggered_at, host, total_bytes, window_start, window_end, results_json, error
		FROM auto_switch_events
		ORDER BY triggered_at DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]autoSwitchEvent, 0)
	for rows.Next() {
		var event autoSwitchEvent
		var resultsJSON string
		if err := rows.Scan(
			&event.ID,
			&event.TriggeredAt,
			&event.Host,
			&event.TotalBytes,
			&event.WindowStart,
			&event.WindowEnd,
			&resultsJSON,
			&event.Error,
		); err != nil {
			return nil, err
		}

		if resultsJSON != "" {
			if err := json.Unmarshal([]byte(resultsJSON), &event.Results); err != nil {
				return nil, err
			}
		}

		events = append(events, event)
	}

	return events, rows.Err()
}

func normalizeProxyGroupType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "selector", "select":
		return "select"
	case "fallback":
		return "fallback"
	default:
		return ""
	}
}

func (s *service) listControllableProxyGroups(ctx context.Context, settings mihomoSettings) ([]controllableProxyGroup, error) {
	if settings.URL == "" {
		return nil, errors.New("mihomo url is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, settings.URL+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var payload mihomoProxiesResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	groups := make([]controllableProxyGroup, 0)
	for name, proxy := range payload.Proxies {
		groupType := normalizeProxyGroupType(proxy.Type)
		if groupType == "" {
			continue
		}

		groups = append(groups, controllableProxyGroup{
			Name: name,
			Type: groupType,
			Now:  strings.TrimSpace(proxy.Now),
			All:  append([]string(nil), proxy.All...),
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		return groups[i].Name < groups[j].Name
	})

	return groups, nil
}

func (s *service) switchProxyGroup(ctx context.Context, settings mihomoSettings, group controllableProxyGroup, targetProxy string) error {
	group.Type = normalizeProxyGroupType(group.Type)
	if group.Type == "" {
		return errors.New("proxy group type is not controllable")
	}

	targetProxy = strings.TrimSpace(targetProxy)
	if targetProxy == "" {
		return errors.New("target proxy is required")
	}
	if !containsString(group.All, targetProxy) {
		return fmt.Errorf("target proxy %q is not available in group %q", targetProxy, group.Name)
	}

	body, err := json.Marshal(map[string]string{"name": targetProxy})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, settings.URL+"/proxies/"+group.Name, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func backfillAggregatedLogs(db *sql.DB, beforeMS int64) error {
	return backfillAggregatedLogsForDevice(db, "local", beforeMS)
}

func backfillAggregatedLogsForDevice(db *sql.DB, deviceID string, beforeMS int64) error {
	if beforeMS <= 0 {
		return nil
	}

	_, err := db.Exec(`
		WITH previous AS (
			SELECT COALESCE(MAX(bucket_end), 0) AS bucket_end,
			       MAX(COALESCE(MAX(sync_ver), 0), COALESCE((
			           SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = :cursor_key
			       ), 0)) AS sync_ver
			FROM traffic_aggregated WHERE device_id = :device
		), entries AS (
			SELECT (timestamp / 60000) * 60000 AS bucket_start, source_ip, host, destination_ip,
			       process, outbound, chains, rule_group, SUM(upload) AS upload,
			       SUM(download) AS download, COUNT(*) AS count
			FROM traffic_logs
			WHERE timestamp >= (SELECT bucket_end FROM previous) AND timestamp < :before
			GROUP BY (timestamp / 60000) * 60000, source_ip, host, destination_ip, process, outbound, chains
		)
		INSERT INTO traffic_aggregated
		(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		 chains, rule_group, upload, download, count, sync_ver, updated_at)
		SELECT :device, bucket_start, bucket_start + 60000, source_ip, host, destination_ip, process,
		       outbound, chains, rule_group, upload, download, count, (SELECT sync_ver FROM previous) +
		       ROW_NUMBER() OVER (ORDER BY bucket_start, source_ip, host, destination_ip, process, outbound, chains),
		       bucket_start + 60000
		FROM entries WHERE true
		ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
		DO UPDATE SET upload = excluded.upload, download = excluded.download, count = excluded.count,
		              sync_ver = excluded.sync_ver, updated_at = excluded.updated_at
	`, sql.Named("device", deviceID), sql.Named("before", beforeMS), sql.Named("cursor_key", deviceUploadCursorKey(deviceID)))
	return err
}

func (s *service) runCollector(ctx context.Context) {
	s.collectOnce(ctx)

	ticker := time.NewTicker(defaultPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.collectOnce(ctx)
		}
	}
}

func (s *service) collectOnce(ctx context.Context) {
	settings := s.currentMihomoSettings()
	if settings.URL == "" {
		if s.hubMode {
			s.maintainTraffic(s.currentTime())
		}
		return
	}

	resp, err := s.fetchConnections(ctx, settings)
	if err != nil {
		log.Printf("poll Mihomo connections: %v", err)
		if s.hubMode && ctx.Err() == nil {
			s.maintainTraffic(s.currentTime())
		}
		return
	}
	s.mu.Lock()
	if !s.collectorBaselineReady {
		s.lastConnections = make(map[string]connection, len(resp.Connections))
		for _, conn := range resp.Connections {
			s.lastConnections[conn.ID] = conn
		}
		s.lastUploadTotal = resp.UploadTotal
		s.lastDownloadTotal = resp.DownloadTotal
		s.collectorBaselineReady = true
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if err := s.processConnections(ctx, resp); err != nil {
		log.Printf("process connections: %v", err)
	}
}

func (s *service) currentMihomoSettings() mihomoSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mihomoSettings
}

func (s *service) setMihomoSettings(settings mihomoSettings) {
	settings = normalizeMihomoSettings(settings)

	s.mu.Lock()
	defer s.mu.Unlock()

	if settings != s.mihomoSettings {
		s.lastConnections = make(map[string]connection)
		s.collectorBaselineReady = false
		s.lastUploadTotal = 0
		s.lastDownloadTotal = 0
	}

	s.mihomoSettings = settings
}

func (s *service) updateMihomoSettings(settings mihomoSettings) error {
	settings = normalizeMihomoSettings(settings)
	if err := saveMihomoSettings(s.db, settings); err != nil {
		return err
	}
	s.setMihomoSettings(settings)
	return nil
}

func (s *service) currentDomainGroupingEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.domainGroupingEnabled
}

func (s *service) updateDomainGroupingEnabled(enabled bool) error {
	if err := saveDomainGroupingEnabled(s.db, enabled); err != nil {
		return err
	}
	s.mu.Lock()
	s.domainGroupingEnabled = enabled
	s.mu.Unlock()
	return nil
}

func (s *service) currentFilterDirectTraffic() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filterDirectTraffic
}

func (s *service) updateFilterDirectTraffic(enabled bool) error {
	if err := saveFilterDirectTraffic(s.db, enabled); err != nil {
		return err
	}
	s.mu.Lock()
	s.filterDirectTraffic = enabled
	s.mu.Unlock()
	return nil
}

func (s *service) currentRetentionDays() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aggregateRetentionDays
}

func (s *service) updateRetentionDays(days int) error {
	if err := saveRetentionDays(s.db, days); err != nil {
		return err
	}
	s.mu.Lock()
	s.aggregateRetentionDays = days
	s.mu.Unlock()
	return nil
}

func (s *service) fetchConnections(ctx context.Context, settings mihomoSettings) (*connectionsResponse, error) {
	if settings.URL == "" {
		return nil, errors.New("mihomo url is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, settings.URL+"/connections", nil)
	if err != nil {
		return nil, err
	}

	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var payload connectionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	return &payload, nil
}

func (s *service) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *service) processConnections(ctx context.Context, payload *connectionsResponse) error {
	now := s.currentTime()
	nowMS := now.UnixMilli()

	s.mu.Lock()
	if payload.UploadTotal < s.lastUploadTotal || payload.DownloadTotal < s.lastDownloadTotal {
		log.Printf("detected Mihomo counter reset, clearing in-memory baselines")
		s.lastConnections = make(map[string]connection)
	}

	s.lastUploadTotal = payload.UploadTotal
	s.lastDownloadTotal = payload.DownloadTotal

	activeIDs := make(map[string]struct{}, len(payload.Connections))
	logs := make([]trafficLog, 0, len(payload.Connections))

	for _, conn := range payload.Connections {
		activeIDs[conn.ID] = struct{}{}

		prev, hasPrev := s.lastConnections[conn.ID]
		uploadDelta := conn.Upload
		downloadDelta := conn.Download

		if hasPrev {
			uploadDelta = conn.Upload - prev.Upload
			downloadDelta = conn.Download - prev.Download
		}

		if uploadDelta < 0 {
			uploadDelta = conn.Upload
		}
		if downloadDelta < 0 {
			downloadDelta = conn.Download
		}
		if uploadDelta == 0 && downloadDelta == 0 {
			s.lastConnections[conn.ID] = conn
			continue
		}

		if s.filterDirectTraffic && isDirectConnection(conn.Chains) {
			// Direct traffic is dropped from statistics while the filter is on.
			// The baseline snapshot still advances so that turning the filter
			// off later does not replay the skipped bytes as a single spike.
			s.lastConnections[conn.ID] = conn
			continue
		}

		logs = append(logs, trafficLog{
			Timestamp:     nowMS,
			SourceIP:      defaultString(conn.Metadata.SourceIP, "Inner"),
			Host:          defaultString(firstNonEmpty(conn.Metadata.Host, conn.Metadata.DestinationIP), "Unknown"),
			DestinationIP: strings.TrimSpace(conn.Metadata.DestinationIP),
			Process:       defaultString(conn.Metadata.Process, "Unknown"),
			Outbound:      outboundName(conn.Chains),
			Chains:        sanitizeChains(conn.Chains),
			RuleGroup:     ruleGroupLabel(conn.Rule, conn.RulePayload),
			Upload:        uploadDelta,
			Download:      downloadDelta,
		})

		s.lastConnections[conn.ID] = conn
	}

	for id := range s.lastConnections {
		if _, ok := activeIDs[id]; !ok {
			delete(s.lastConnections, id)
		}
	}
	s.mu.Unlock()

	if len(logs) > 0 {
		if err := s.addToAggregateBuffer(logs, nowMS); err != nil {
			return err
		}
		if err := s.evaluateAutoSwitch(ctx, logs, nowMS); err != nil {
			log.Printf("auto switch evaluation: %v", err)
		}
	}
	if err := s.evaluateAutoRestore(ctx, nowMS); err != nil {
		log.Printf("auto restore evaluation: %v", err)
	}

	if err := s.flushCompletedAggregateBuckets(nowMS); err != nil {
		log.Printf("flush aggregate buffer: %v", err)
	}

	s.maintainTraffic(now)
	return nil
}

func (s *service) maintainTraffic(now time.Time) {
	nowMS := now.UnixMilli()
	if now.Sub(s.lastSummaryBuild) >= summaryBuildInterval {
		s.trafficMu.Lock()
		err := backfillSummary(s.db, nowMS)
		s.trafficMu.Unlock()
		if err != nil {
			log.Printf("build traffic summary: %v", err)
		} else {
			s.lastSummaryBuild = now
		}
	}

	if now.Sub(s.lastCleanup) >= time.Hour {
		if err := s.cleanupOldLogs(nowMS); err != nil {
			log.Printf("cleanup old logs: %v", err)
		} else {
			s.lastCleanup = now
		}
	}

	if now.Sub(s.lastCheckpoint) >= walCheckpointInterval {
		if _, err := s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
			log.Printf("wal checkpoint: %v", err)
		} else {
			s.lastCheckpoint = now
		}
	}
}

func (s *service) evaluateAutoSwitch(ctx context.Context, logs []trafficLog, nowMS int64) error {
	settings, err := loadAutoSwitchSettings(s.db)
	if err != nil {
		return err
	}
	if !settings.Enabled || settings.ThresholdBytesPerMinute <= 0 {
		return nil
	}

	enabledTargets := enabledAutoSwitchTargets(settings)
	if len(enabledTargets) == 0 {
		return nil
	}

	triggerHost, triggerGroup, triggerTotal, bucketStart, bucketEnd := s.updateHostMinuteWindows(
		logs,
		nowMS,
		settings.ThresholdBytesPerMinute,
		enabledTargets,
	)
	if triggerHost == "" {
		return nil
	}

	log.Printf("auto switch debug: trigger reached host=%q group=%q total=%d threshold=%d bucket=%d-%d",
		triggerHost, triggerGroup, triggerTotal, settings.ThresholdBytesPerMinute, bucketStart, bucketEnd)

	if reason, suppressed := s.autoSwitchSuppressionReason(bucketStart, nowMS, settings.CooldownSeconds); suppressed {
		log.Printf("auto switch debug: suppressed trigger host=%q group=%q reason=%s cooldown_seconds=%d",
			triggerHost, triggerGroup, reason, settings.CooldownSeconds)
		return nil
	}

	results, execErr := s.executeAutoSwitch(ctx, settings, enabledTargets[triggerGroup], nowMS, triggerHost, triggerTotal)
	event := autoSwitchEvent{
		TriggeredAt: nowMS,
		Host:        triggerHost,
		TotalBytes:  triggerTotal,
		WindowStart: bucketStart,
		WindowEnd:   bucketEnd,
		Results:     results,
	}
	if execErr != nil {
		event.Error = execErr.Error()
	}
	if err := insertAutoSwitchEvent(s.db, event); err != nil {
		return err
	}

	s.mu.Lock()
	s.lastAutoSwitchAt = nowMS
	s.lastAutoSwitchMin = bucketStart
	s.mu.Unlock()
	return execErr
}

func enabledAutoSwitchTargets(settings autoSwitchSettings) map[string]autoSwitchGroupTarget {
	targets := make(map[string]autoSwitchGroupTarget, len(settings.GroupTargets))
	for _, target := range settings.GroupTargets {
		if !target.Enabled {
			continue
		}
		groupName := strings.TrimSpace(target.GroupName)
		if groupName == "" {
			continue
		}
		targets[groupName] = target
	}
	return targets
}

func firstMatchingAutoSwitchGroup(chains []string, enabledTargets map[string]autoSwitchGroupTarget) (autoSwitchGroupTarget, bool) {
	for _, name := range chains {
		target, ok := enabledTargets[strings.TrimSpace(name)]
		if ok {
			return target, true
		}
	}
	return autoSwitchGroupTarget{}, false
}

func (s *service) updateHostMinuteWindows(
	logs []trafficLog,
	nowMS int64,
	threshold int64,
	enabledTargets map[string]autoSwitchGroupTarget,
) (string, string, int64, int64, int64) {
	bucketStart := (nowMS / 60000) * 60000
	bucketEnd := bucketStart + 60000
	if threshold <= 0 {
		return "", "", 0, bucketStart, bucketEnd
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.hostMinuteWindows == nil {
		s.hostMinuteWindows = make(map[string]*hostTrafficWindow)
	}

	for _, entry := range logs {
		total := entry.Upload + entry.Download
		if total <= 0 {
			continue
		}

		target, ok := firstMatchingAutoSwitchGroup(entry.Chains, enabledTargets)
		if !ok {
			continue
		}

		windowKey := fmt.Sprintf("%s\x00%s", entry.Host, target.GroupName)
		window := s.hostMinuteWindows[windowKey]
		if window == nil || window.BucketStart != bucketStart {
			window = &hostTrafficWindow{
				BucketStart: bucketStart,
				BucketEnd:   bucketEnd,
			}
			s.hostMinuteWindows[windowKey] = window
		}

		previousTotal := window.TotalBytes
		window.TotalBytes += total
		if previousTotal < threshold && window.TotalBytes >= threshold && s.lastAutoSwitchMin != bucketStart {
			return entry.Host, target.GroupName, window.TotalBytes, bucketStart, bucketEnd
		}
	}

	return "", "", 0, bucketStart, bucketEnd
}

func (s *service) isAutoSwitchSuppressed(bucketStart, nowMS, cooldownSeconds int64) bool {
	_, suppressed := s.autoSwitchSuppressionReason(bucketStart, nowMS, cooldownSeconds)
	return suppressed
}

func (s *service) autoSwitchSuppressionReason(bucketStart, nowMS, cooldownSeconds int64) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lastAutoSwitchMin == bucketStart {
		return "same_bucket", true
	}
	if cooldownSeconds > 0 && s.lastAutoSwitchAt > 0 && nowMS < s.lastAutoSwitchAt+cooldownSeconds*1000 {
		return "cooldown", true
	}
	return "", false
}

func (s *service) executeAutoSwitch(
	ctx context.Context,
	settings autoSwitchSettings,
	target autoSwitchGroupTarget,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
) ([]autoSwitchExecutionResult, error) {
	mihomo := s.currentMihomoSettings()
	groups, err := s.listControllableProxyGroups(ctx, mihomo)
	if err != nil {
		return nil, err
	}

	enabledTargets := enabledAutoSwitchTargets(settings)
	groupByName := make(map[string]controllableProxyGroup, len(groups))
	for _, group := range groups {
		groupByName[group.Name] = group
	}

	results := make([]autoSwitchExecutionResult, 0, 1)
	visited := make(map[string]struct{})
	return s.executeAutoSwitchChain(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		target,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}

func (s *service) executeAutoSwitchChain(
	ctx context.Context,
	settings autoSwitchSettings,
	mihomo mihomoSettings,
	groupByName map[string]controllableProxyGroup,
	enabledTargets map[string]autoSwitchGroupTarget,
	target autoSwitchGroupTarget,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
	visited map[string]struct{},
	results []autoSwitchExecutionResult,
) ([]autoSwitchExecutionResult, error) {
	if _, seen := visited[target.GroupName]; seen {
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     "cyclic auto switch target chain",
		})
		return results, nil
	}
	visited[target.GroupName] = struct{}{}

	group, ok := groupByName[target.GroupName]
	if !ok {
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     "group not found",
		})
		return results, nil
	}

	session, hasSession, err := getAutoRestoreSession(s.db, target.GroupName)
	if err != nil {
		return results, err
	}

	if group.Now == target.TargetProxy {
		log.Printf("auto switch debug: group=%q already selected target=%q host=%q total=%d",
			target.GroupName, target.TargetProxy, triggerHost, triggerTotal)
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "skipped",
			Message:     "already selected",
		})
		if settings.RestoreEnabled && settings.RestoreQuietMinutes > 0 && hasSession {
			session.CurrentProxy = target.TargetProxy
			session.LastTriggeredAt = triggeredAt
			session.LastTriggeredHost = triggerHost
			session.LastTriggeredBytes = triggerTotal
			if err := upsertAutoRestoreSession(s.db, session); err != nil {
				return results, err
			}
		}
		return s.continueAutoSwitchChainIfNeeded(
			ctx,
			settings,
			mihomo,
			groupByName,
			enabledTargets,
			target.TargetProxy,
			triggeredAt,
			triggerHost,
			triggerTotal,
			visited,
			results,
		)
	}

	if err := s.switchProxyGroup(ctx, mihomo, group, target.TargetProxy); err != nil {
		log.Printf("auto switch debug: switch failed group=%q from=%q to=%q host=%q total=%d err=%v",
			target.GroupName, group.Now, target.TargetProxy, triggerHost, triggerTotal, err)
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     err.Error(),
		})
		return results, nil
	}

	log.Printf("auto switch debug: switched group=%q from=%q to=%q host=%q total=%d",
		target.GroupName, group.Now, target.TargetProxy, triggerHost, triggerTotal)
	results = append(results, autoSwitchExecutionResult{
		GroupName:   target.GroupName,
		TargetProxy: target.TargetProxy,
		Status:      "switched",
	})

	if settings.RestoreEnabled && settings.RestoreQuietMinutes > 0 {
		originalProxy := group.Now
		if hasSession && strings.TrimSpace(session.OriginalProxy) != "" {
			originalProxy = session.OriginalProxy
		}
		if err := upsertAutoRestoreSession(s.db, autoRestoreSession{
			GroupName:          target.GroupName,
			OriginalProxy:      originalProxy,
			CurrentProxy:       target.TargetProxy,
			LastTriggeredAt:    triggeredAt,
			LastTriggeredHost:  triggerHost,
			LastTriggeredBytes: triggerTotal,
		}); err != nil {
			return results, err
		}
	}

	group.Now = target.TargetProxy
	groupByName[target.GroupName] = group
	return s.continueAutoSwitchChainIfNeeded(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		target.TargetProxy,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}

func (s *service) continueAutoSwitchChainIfNeeded(
	ctx context.Context,
	settings autoSwitchSettings,
	mihomo mihomoSettings,
	groupByName map[string]controllableProxyGroup,
	enabledTargets map[string]autoSwitchGroupTarget,
	nextGroupName string,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
	visited map[string]struct{},
	results []autoSwitchExecutionResult,
) ([]autoSwitchExecutionResult, error) {
	nextTarget, ok := enabledTargets[strings.TrimSpace(nextGroupName)]
	if !ok {
		return results, nil
	}

	return s.executeAutoSwitchChain(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		nextTarget,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}

func autoRestoreEligible(nowMS, lastTriggeredAt, quietMinutes int64) bool {
	if lastTriggeredAt <= 0 || quietMinutes <= 0 {
		return false
	}

	currentBucketStart := (nowMS / 60000) * 60000
	triggerBucketStart := (lastTriggeredAt / 60000) * 60000
	return currentBucketStart >= triggerBucketStart+quietMinutes*60000
}

func (s *service) evaluateAutoRestore(ctx context.Context, nowMS int64) error {
	settings, err := loadAutoSwitchSettings(s.db)
	if err != nil {
		return err
	}
	if !settings.RestoreEnabled || settings.RestoreQuietMinutes <= 0 {
		return nil
	}

	sessions, err := listAutoRestoreSessions(s.db)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return nil
	}

	pending := make([]autoRestoreSession, 0, len(sessions))
	for _, session := range sessions {
		if autoRestoreEligible(nowMS, session.LastTriggeredAt, settings.RestoreQuietMinutes) {
			pending = append(pending, session)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	mihomo := s.currentMihomoSettings()
	groups, err := s.listControllableProxyGroups(ctx, mihomo)
	if err != nil {
		return err
	}

	groupByName := make(map[string]controllableProxyGroup, len(groups))
	for _, group := range groups {
		groupByName[group.Name] = group
	}

	results := make([]autoSwitchExecutionResult, 0, len(pending))
	var eventErrs []string
	for _, session := range pending {
		group, ok := groupByName[session.GroupName]
		if !ok {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     "group not found",
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: group not found", session.GroupName))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if group.Now != session.CurrentProxy {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_skipped",
				Message:     "selection changed manually",
			})
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if !containsString(group.All, session.OriginalProxy) {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     "original proxy is no longer available",
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: original proxy unavailable", session.GroupName))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if err := s.switchProxyGroup(ctx, mihomo, group, session.OriginalProxy); err != nil {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     err.Error(),
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: %v", session.GroupName, err))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		results = append(results, autoSwitchExecutionResult{
			GroupName:   session.GroupName,
			TargetProxy: session.OriginalProxy,
			Status:      "restored",
		})
		if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
			return err
		}
	}

	if len(results) == 0 {
		return nil
	}

	bucketStart := (nowMS / 60000) * 60000
	event := autoSwitchEvent{
		TriggeredAt: nowMS,
		Host:        "",
		TotalBytes:  0,
		WindowStart: bucketStart,
		WindowEnd:   bucketStart + 60000,
		Results:     results,
	}
	if len(eventErrs) > 0 {
		event.Error = strings.Join(eventErrs, "; ")
	}

	return insertAutoSwitchEvent(s.db, event)
}

func (s *service) insertLogs(logs []trafficLog) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}

	stmt, err := tx.Prepare(`
		INSERT INTO traffic_logs (timestamp, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()

	for _, entry := range logs {
		chainsJSON, err := json.Marshal(sanitizeChains(entry.Chains))
		if err != nil {
			tx.Rollback()
			return err
		}

		if _, err := stmt.Exec(
			entry.Timestamp,
			entry.SourceIP,
			entry.Host,
			entry.DestinationIP,
			entry.Process,
			entry.Outbound,
			string(chainsJSON),
			entry.RuleGroup,
			entry.Upload,
			entry.Download,
		); err != nil {
			tx.Rollback()
			return err
		}
	}

	return tx.Commit()
}

func (s *service) cleanupOldLogs(nowMS int64) error {
	s.trafficMu.Lock()
	err := s.expireTraffic(nowMS)
	s.trafficMu.Unlock()
	if err != nil {
		return err
	}

	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		log.Printf("WAL checkpoint failed: %v", err)
	}

	// 定期执行VACUUM（每周一次）
	if time.Since(s.lastVacuum) >= 7*24*time.Hour {
		if _, err := s.db.Exec(`VACUUM`); err != nil {
			log.Printf("VACUUM failed: %v", err)
		} else {
			s.lastVacuum = time.Now()
		}
	}

	return nil
}

func (s *service) expireTraffic(nowMS int64) error {
	retentionMS := int64(s.currentRetentionDays()) * summaryBucketSize
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM traffic_logs`); err != nil {
		return err
	}

	summaryCutoff := nowMS - 4*retentionMS
	deleteAggregates := `DELETE FROM traffic_aggregated WHERE bucket_end < ?`
	args := []any{nowMS - retentionMS}
	if s.hubMode {
		// A retained rollup must remain rebuildable after an Agent sends an
		// older bucket. Expire its minutes and their time mapping as a full day.
		firstRetainedDay := (summaryCutoff - 1) / summaryBucketSize * summaryBucketSize
		deleteAggregates = `DELETE FROM traffic_aggregated WHERE bucket_start < ?`
		args[0] = firstRetainedDay
		if _, err := tx.Exec(`DELETE FROM agent_bucket_times WHERE bucket_start < ?`, firstRetainedDay); err != nil {
			return err
		}
	}

	if s.uploadURL != "" {
		deleteAggregates += ` AND sync_ver <= COALESCE((
			SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ? || traffic_aggregated.device_id
		), 0)`
		args = append(args, uploadCursorKey+":")
	}
	if _, err := tx.Exec(deleteAggregates, args...); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM traffic_summary WHERE bucket_end < ?`, summaryCutoff); err != nil {
		return err
	}
	return tx.Commit()
}

// normalizeHost returns the eTLD+1 of host, stripping subdomains.
// Bare IPs and single-label names are returned unchanged.
// This is the sole seam for a future Public Suffix List upgrade.
func normalizeHost(host string) string {
	// Strip port if present (e.g. "example.com:443").
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Return bare IPs unchanged.
	if net.ParseIP(host) != nil {
		return host
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	return parts[len(parts)-2] + "." + parts[len(parts)-1]
}

func (s *service) addToAggregateBuffer(logs []trafficLog, nowMS int64) error {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	bucketStart := (nowMS / 60000) * 60000 // 1分钟桶
	bucketEnd := bucketStart + 60000

	for _, log := range logs {
		key := fmt.Sprintf("%d-%s-%s-%s-%s-%s-%s", bucketStart, log.SourceIP, log.Host, log.DestinationIP, log.Process, log.Outbound, strings.Join(log.Chains, ","))

		if entry, exists := s.aggregateBuffer[key]; exists {
			entry.Upload += log.Upload
			entry.Download += log.Download
			entry.Count++
		} else {
			chainsJSON, err := json.Marshal(sanitizeChains(log.Chains))
			if err != nil {
				return err
			}
			s.aggregateBuffer[key] = &aggregatedEntry{
				DeviceID:      localDeviceID(s.deviceID),
				BucketStart:   bucketStart,
				BucketEnd:     bucketEnd,
				SourceIP:      log.SourceIP,
				Host:          log.Host,
				DestinationIP: log.DestinationIP,
				Process:       log.Process,
				Outbound:      log.Outbound,
				Chains:        string(chainsJSON),
				RuleGroup:     log.RuleGroup,
				Upload:        log.Upload,
				Download:      log.Download,
				Count:         1,
			}
		}
	}

	return nil
}

func (s *service) flushCompletedAggregateBuckets(nowMS int64) error {
	currentBucketStart := (nowMS / int64(aggregateFlushInterval/time.Millisecond)) * int64(aggregateFlushInterval/time.Millisecond)
	return s.flushAggregateEntries(func(entry *aggregatedEntry) bool {
		return entry.BucketEnd <= currentBucketStart
	})
}

func (s *service) flushAggregateBuffer() error {
	return s.flushAggregateEntries(func(*aggregatedEntry) bool {
		return true
	})
}

func (s *service) flushAggregateEntries(shouldFlush func(*aggregatedEntry) bool) error {
	return s.flushAggregateEntriesContext(context.Background(), shouldFlush)
}

func (s *service) flushAggregateEntriesContext(ctx context.Context, shouldFlush func(*aggregatedEntry) bool) error {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	buffer := s.snapshotAggregateEntries(shouldFlush)
	if len(buffer) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO traffic_aggregated
		(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		 chains, rule_group, upload, download, count, sync_ver, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
		DO UPDATE SET
			upload = traffic_aggregated.upload + excluded.upload,
			download = traffic_aggregated.download + excluded.download,
			count = traffic_aggregated.count + excluded.count,
			sync_ver = excluded.sync_ver,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	deviceID := localDeviceID(s.deviceID)
	nowMS := s.currentTime().UnixMilli()
	todayStart := nowMS / summaryBucketSize * summaryBucketSize
	days := make(map[int64]struct{})
	version := s.syncVer
	for _, entry := range buffer {
		version++
		if _, err := stmt.ExecContext(ctx, deviceID,
			entry.BucketStart, entry.BucketEnd, entry.SourceIP, entry.Host, entry.DestinationIP,
			entry.Process, entry.Outbound, entry.Chains, defaultString(entry.RuleGroup, unknownRuleGroup),
			entry.Upload, entry.Download, entry.Count, version, nowMS,
		); err != nil {
			return err
		}
		if day := entry.BucketStart / summaryBucketSize * summaryBucketSize; day < todayStart {
			days[day] = struct{}{}
		}
	}

	if err := rebuildSummaryDays(ctx, tx, deviceID, days); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.syncVer = version
	for key := range buffer {
		delete(s.aggregateBuffer, key)
	}
	return nil
}

// Call with trafficMu held so a read cannot count a bucket both in SQLite and in memory.
func (s *service) snapshotAggregateEntries(shouldFlush func(*aggregatedEntry) bool) map[string]aggregatedEntry {
	buffer := make(map[string]aggregatedEntry)
	for key, entry := range s.aggregateBuffer {
		if shouldFlush(entry) {
			buffer[key] = *entry
		}
	}
	return buffer
}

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
	if s.hubMode {
		return s.withCORS(mux)
	}
	return s.withCORS(s.withRemoteSource(mux))
}

var remoteReadPaths = map[string]bool{
	"/api/traffic/aggregate": true, "/api/traffic/substats": true,
	"/api/traffic/proxy-stats": true, "/api/traffic/devices-by-host": true,
	"/api/traffic/devices-by-proxy-host": true, "/api/traffic/details": true,
	"/api/traffic/trend": true, "/api/traffic/logs": true,
}

var remoteReadClient = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *service) withRemoteSource(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source := r.Header.Get("X-Traffic-Source")
		if source == "" || source == "local" {
			next.ServeHTTP(w, r)
			return
		}
		if source != "lenovo" {
			http.Error(w, "unknown data source", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodGet || !remoteReadPaths[r.URL.Path] {
			http.Error(w, "remote source is read-only", http.StatusForbidden)
			return
		}
		target := strings.TrimRight(s.remoteURL, "/") + r.URL.RequestURI()
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
		if err != nil {
			http.Error(w, "remote data source unavailable", http.StatusBadGateway)
			return
		}
		resp, err := remoteReadClient.Do(req)
		if err != nil {
			http.Error(w, "remote data source unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			http.Error(w, "remote redirect denied", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
}

func (s *service) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		lanRead := host != "" && host == lanHost && r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/api/traffic/") || r.URL.Path == "/health")
		if s.hubMode {
			// Require a LAN address literal or the configured name so DNS
			// rebinding cannot turn an untrusted hostname into an allowed Host.
			trustedHost := isLoopbackHost(host) || (host != "" && host == lanHost) ||
				(lanHost == "" && net.ParseIP(host).IsPrivate())
			lanRead = (remoteIP.IsLoopback() || remoteIP.IsPrivate()) && trustedHost && hubLANRequestAllowed(r)
		}
		if err != nil || (!loopback && !lanRead) {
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
		return strings.HasPrefix(path, "/api/traffic/") || strings.HasPrefix(path, "/api/settings/") ||
			strings.HasPrefix(path, "/api/auto-switch/")
	case http.MethodPost:
		return path == "/api/ingest/buckets"
	case http.MethodPut:
		return path == "/api/settings/domain-grouping" || path == "/api/settings/retention"
	default:
		return false
	}
}

func (s *service) handleLicense(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeMethodNotAllowed(w)
		return
	}

	content, err := webAssets.ReadFile("LICENSE")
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

func (s *service) handleMihomoSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings := s.currentMihomoSettings()
		remoteHost, _, _ := net.SplitHostPort(r.RemoteAddr)
		if s.hubMode && !net.ParseIP(remoteHost).IsLoopback() {
			settings.Secret = ""
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		var payload mihomoSettings
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}

		payload = normalizeMihomoSettings(payload)
		if payload.URL == "" {
			writeError(w, http.StatusBadRequest, errors.New("mihomo url is required"))
			return
		}

		if err := s.updateMihomoSettings(payload); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}

		writeJSON(w, http.StatusOK, s.currentMihomoSettings())
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleDomainGroupingSettings(w http.ResponseWriter, r *http.Request) {
	type domainGroupingResponse struct {
		Enabled bool `json:"enabled"`
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, domainGroupingResponse{Enabled: s.currentDomainGroupingEnabled()})
	case http.MethodPut:
		var payload domainGroupingResponse
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if err := s.updateDomainGroupingEnabled(payload.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, domainGroupingResponse{Enabled: s.currentDomainGroupingEnabled()})
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleDirectTrafficFilterSettings(w http.ResponseWriter, r *http.Request) {
	type directTrafficFilterResponse struct {
		Enabled bool `json:"enabled"`
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, directTrafficFilterResponse{Enabled: s.currentFilterDirectTraffic()})
	case http.MethodPut:
		var payload directTrafficFilterResponse
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if err := s.updateFilterDirectTraffic(payload.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, directTrafficFilterResponse{Enabled: s.currentFilterDirectTraffic()})
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleRetentionSettings(w http.ResponseWriter, r *http.Request) {
	type retentionResponse struct {
		Days int `json:"days"`
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, retentionResponse{Days: s.currentRetentionDays()})
	case http.MethodPut:
		var payload retentionResponse
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if payload.Days < 1 || payload.Days > 365 {
			writeError(w, http.StatusBadRequest, errors.New("days must be between 1 and 365"))
			return
		}
		if err := s.updateRetentionDays(payload.Days); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, retentionResponse{Days: s.currentRetentionDays()})
	default:
		writeMethodNotAllowed(w)
	}
}

func validateAutoSwitchSettings(settings autoSwitchSettings) error {
	if settings.Enabled && settings.ThresholdBytesPerMinute <= 0 {
		return errors.New("thresholdBytesPerMinute must be greater than 0 when auto switch is enabled")
	}
	if settings.CooldownSeconds < 0 {
		return errors.New("cooldownSeconds must be 0 or greater")
	}
	if settings.RestoreQuietMinutes < 0 {
		return errors.New("restoreQuietMinutes must be 0 or greater")
	}

	for _, target := range settings.GroupTargets {
		if strings.TrimSpace(target.GroupName) == "" {
			return errors.New("groupName is required")
		}
		if strings.TrimSpace(target.TargetProxy) == "" {
			return errors.New("targetProxy is required")
		}
	}
	return nil
}

func (s *service) handleAutoSwitchSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := loadAutoSwitchSettings(s.db)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		var payload autoSwitchSettings
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if err := validateAutoSwitchSettings(payload); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := saveAutoSwitchSettings(s.db, payload); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleAutoSwitchGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	groups, err := s.listControllableProxyGroups(r.Context(), s.currentMihomoSettings())
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

func (s *service) handleAutoSwitchEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	events, err := listAutoSwitchEvents(s.db, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *service) handleAggregate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	raw := r.URL.Query().Get("raw") == "1"
	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummaryAggregate(dimension, start, end, raw, device)
	} else {
		data, err = s.queryAggregate(dimension, start, end, raw, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleSubstats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	label := r.URL.Query().Get("label")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if label == "" {
		writeError(w, http.StatusBadRequest, errors.New("label is required"))
		return
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		if dimension == "host" && s.currentDomainGroupingEnabled() {
			dimension = "subdomain"
		}
		data, err = s.querySummarySecondary(dimension, label, start, end, device)
	} else {
		data, err = s.querySubstats(dimension, label, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleProxyStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	parentLabel := r.URL.Query().Get("parentLabel")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if parentLabel == "" || host == "" {
		writeError(w, http.StatusBadRequest, errors.New("parentLabel and host are required"))
		return
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummaryProxyStats(dimension, parentLabel, host, start, end, device)
	} else {
		data, err = s.queryProxyStats(dimension, parentLabel, host, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleDevicesByHost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if host == "" {
		writeError(w, http.StatusBadRequest, errors.New("host is required"))
		return
	}

	hostFilter, hostArgs := s.hostFilterArgs(host)
	var data []aggregatedData
	if r.URL.Query().Get("group") == "device" {
		if r.URL.Query().Get("summary") == "1" {
			data, err = s.querySummarySecondary("hostDevice", host, start, end, device)
		} else {
			data, err = s.queryByFilters("device_id", hostFilter, hostArgs, start, end, device)
		}
	} else if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummarySecondary("host", host, start, end, device)
	} else {
		data, err = s.queryByFilters("source_ip", hostFilter, hostArgs, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleDevicesByProxyHost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	proxy := r.URL.Query().Get("proxy")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if proxy == "" || host == "" {
		writeError(w, http.StatusBadRequest, errors.New("proxy and host are required"))
		return
	}

	data, err := s.queryByFilters(
		"source_ip",
		"outbound = ? AND host = ?",
		[]any{proxy, host},
		start,
		end,
		device,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleTrend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	bucket, err := strconv.ParseInt(defaultString(q.Get("bucket"), "60000"), 10, 64)
	if err != nil || bucket <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("bucket must be positive"))
		return
	}

	offset, err := strconv.ParseInt(defaultString(q.Get("utcOffset"), "0"), 10, 32)
	if err != nil || offset < -14*60 || offset > 14*60 || bucket > 365*summaryBucketSize || (end-start)/bucket > 2_200_000 {
		writeError(w, http.StatusBadRequest, errors.New("时间间隔或时区无效，请缩小查询范围"))
		return
	}
	scope, err := s.trendScope(q.Get("dimension"), q.Get("label"), q.Get("summary") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	scope.offset = offset * minuteMS
	data, err := s.queryTrend(start, end, bucket, scope, device)
	if err != nil {
		if errors.Is(err, errPartialArchive) {
			writeError(w, http.StatusBadRequest, err)
		} else {
			writeError(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleConnectionDetails(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	primary := r.URL.Query().Get("primary")
	secondary := r.URL.Query().Get("secondary")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if primary == "" || secondary == "" {
		writeError(w, http.StatusBadRequest, errors.New("primary and secondary are required"))
		return
	}

	if r.URL.Query().Get("summary") == "1" {
		writeJSON(w, http.StatusOK, []connectionDetail{})
		return
	}

	data, err := s.queryConnectionDetails(dimension, primary, secondary, start, end, device)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeMethodNotAllowed(w)
		return
	}

	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	if _, err := tx.Exec(`DELETE FROM traffic_logs`); err != nil {
		tx.Rollback()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM traffic_aggregated`); err != nil {
		tx.Rollback()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM traffic_summary; DELETE FROM agent_bucket_times`); err != nil {
		tx.Rollback()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	s.aggregateBuffer = make(map[string]*aggregatedEntry)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *service) queryAggregate(dimension string, start, end int64, raw bool, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryByFilters(column, "", nil, start, end, device...)
	if err != nil {
		return nil, err
	}
	if column == "host" && !raw && s.currentDomainGroupingEnabled() {
		rows = groupHostRows(rows)
	}
	if column == "rule_group" {
		rows = hideUnknownRuleGroup(rows)
	}
	return rows, nil
}

// hideUnknownRuleGroup drops rows whose matched rule was never recorded
// (legacy data and connections without rule info) from the 规则 view. A real
// catch-all MATCH rule is labelled "match" and is still shown.
func hideUnknownRuleGroup(rows []aggregatedData) []aggregatedData {
	out := make([]aggregatedData, 0, len(rows))
	for _, row := range rows {
		if row.Label != unknownRuleGroup {
			out = append(out, row)
		}
	}
	return out
}

func groupHostRows(rows []aggregatedData) []aggregatedData {
	merged := make(map[string]*aggregatedData, len(rows))
	for _, row := range rows {
		key := normalizeHost(row.Label)
		existing, ok := merged[key]
		if !ok {
			copyRow := row
			copyRow.Label = key
			merged[key] = &copyRow
			continue
		}
		existing.Upload += row.Upload
		existing.Download += row.Download
		existing.Total += row.Total
		existing.Count += row.Count
	}
	return sortedAggregatedDataRows(merged)
}

// hostFilterArgs returns a SQL filter and args for matching a host column.
// When domain grouping is enabled, expands a normalized host to also match subdomains via LIKE.
func (s *service) hostFilterArgs(host string) (string, []any) {
	if s.currentDomainGroupingEnabled() {
		return "(host = ? OR host LIKE ?)", []any{host, "%." + host}
	}
	return "host = ?", []any{host}
}

func (s *service) querySubstats(dimension, label string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		if !s.currentDomainGroupingEnabled() {
			return nil, errors.New("host substats require domain grouping to be enabled")
		}
		hostFilter, hostArgs := s.hostFilterArgs(label)
		return s.queryByFilters("host", hostFilter, hostArgs, start, end, device...)
	}
	return s.queryByFilters("host", column+" = ?", []any{label}, start, end, device...)
}

func (s *service) queryProxyStats(dimension, parentLabel, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		return nil, errors.New("host is not supported for proxy stats")
	}
	return s.queryByFilters("outbound", column+" = ? AND host = ?", []any{parentLabel, host}, start, end, device...)
}

func (s *service) queryByFilters(groupColumn, extraFilter string, extraArgs []any, start, end int64, device ...string) ([]aggregatedData, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()

	merged := make(map[string]*aggregatedData)

	filter, args := deviceFilter(device, extraFilter, extraArgs)
	items, err := s.queryByFiltersFromAggregates(groupColumn, filter, args, start, end)
	if err != nil {
		return nil, err
	}
	mergeAggregatedDataRows(merged, items)

	mergeAggregatedDataRows(merged, s.queryByFiltersFromBuffer(groupColumn, extraFilter, extraArgs, start, end, device...))

	return sortedAggregatedDataRows(merged), nil
}

func (s *service) querySummaryAggregate(dimension string, start, end int64, raw bool, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}

	data, err := s.querySummaryByDimension(dimension, start, end, device...)
	if err != nil {
		return nil, err
	}
	if column == "host" && !raw && s.currentDomainGroupingEnabled() {
		data = groupHostRows(data)
	}
	if column == "rule_group" {
		data = hideUnknownRuleGroup(data)
	}
	return data, nil
}

// A breakdown uses the same labels and predicates for stored days, minutes
// outside the rollups, and live traffic still in the collector buffer.
type breakdown struct {
	dimension, dailyColumn, minuteColumn string
	dailyFilter, minuteFilter            string
	args                                 []any
}

func (s *service) querySummaryByDimension(dimension string, start, end int64, device ...string) ([]aggregatedData, error) {
	d, label, err := summaryDimensionParts(dimension)
	if err != nil {
		return nil, err
	}
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	return s.summaryBreakdown(breakdown{dimension: d, dailyColumn: label, minuteColumn: column}, start, end, device)
}

func (s *service) summaryBreakdown(q breakdown, start, end int64, device []string) ([]aggregatedData, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	w, err := s.summaryWindow(start, end, device)
	if err != nil {
		return nil, err
	}
	merged := make(map[string]*aggregatedData)
	readMinutes := func(lo, hi int64, filter string) error {
		where, args := deviceFilter(device, filter, q.args)
		items, err := s.queryByFiltersFromAggregates(q.minuteColumn, where, args, lo, hi)
		if err != nil {
			return err
		}
		mergeAggregatedDataRows(merged, items)
		return nil
	}
	if w.first < w.through {
		rows, err := s.querySummaryRows(q.dimension, q.dailyColumn, q.dailyFilter, q.args, w.first, w.through-1, device...)
		if err != nil {
			return nil, err
		}
		mergeAggregatedDataRows(merged, rows)
		lo, err := s.summaryFallbackStart(w.first, w.through-1, device)
		if err != nil {
			return nil, err
		}
		if lo >= 0 {
			filter := uncoveredSummaryDay
			if q.minuteFilter != "" {
				filter = q.minuteFilter + " AND " + filter
			}
			if err := readMinutes(lo, w.through-1, filter); err != nil {
				return nil, err
			}
		}
	}
	for _, edge := range w.edges {
		if err := readMinutes(edge[0], edge[1], q.minuteFilter); err != nil {
			return nil, err
		}
	}
	mergeAggregatedDataRows(merged, s.queryByFiltersFromBuffer(q.minuteColumn, q.minuteFilter, q.args, start, end, device...))
	return sortedAggregatedDataRows(merged), nil
}

func (s *service) querySummaryRows(dimension, labelColumn, filter string, args []any, start, end int64, device ...string) ([]aggregatedData, error) {
	deviceWhere, deviceArgs := deviceFilter(device, "", nil)
	if deviceWhere != "" {
		filter += " AND " + deviceWhere
		args = append(append([]any{}, args...), deviceArgs...)
	}
	query := `
		SELECT ` + labelColumn + ` AS label,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       COALESCE(SUM(count), 0) AS count
		FROM traffic_summary
		WHERE dimension = ? AND bucket_end > ? AND bucket_start <= ?` + filter + `
		GROUP BY ` + labelColumn + `
		ORDER BY total DESC, label ASC
	`

	rows, err := s.db.Query(query, append([]any{dimension, start, end}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]aggregatedData, 0)
	for rows.Next() {
		var item aggregatedData
		if err := rows.Scan(&item.Label, &item.Upload, &item.Download, &item.Total, &item.Count); err != nil {
			return nil, err
		}
		results = append(results, item)
	}
	return results, rows.Err()
}

func (s *service) querySummarySecondary(dimension, primary string, start, end int64, device ...string) ([]aggregatedData, error) {
	q := breakdown{dimension: "source_ip", dailyColumn: "secondary_label", minuteColumn: "host", args: []any{primary}}
	switch dimension {
	case "device":
		q.dailyFilter, q.minuteFilter = " AND device_id = ?", "device_id = ?"
	case "host", "hostDevice", "subdomain":
		q.minuteFilter, q.args = s.hostFilterArgs(primary)
		q.dailyFilter = " AND " + strings.ReplaceAll(q.minuteFilter, "host", "secondary_label")
		if dimension == "host" {
			q.dailyColumn, q.minuteColumn = "label", "source_ip"
		}
		if dimension == "hostDevice" {
			q.dailyColumn, q.minuteColumn = "device_id", "device_id"
		}
	case "sourceIP", "outbound", "rule":
		q.dimension, _, _ = summaryDimensionParts(dimension)
		column, _ := dimensionColumn(dimension)
		q.dailyFilter, q.minuteFilter = " AND label = ?", column+" = ?"
	default:
		return nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
	return s.summaryBreakdown(q, start, end, device)
}

func summaryDimensionParts(dimension string) (string, string, error) {
	switch dimension {
	case "device":
		return "total", "device_id", nil
	case "sourceIP":
		return "source_ip", "label", nil
	case "host":
		return "source_ip", "secondary_label", nil
	case "outbound":
		return "outbound", "label", nil
	case "rule":
		return "rule", "label", nil
	default:
		return "", "", fmt.Errorf("unsupported dimension %q", dimension)
	}
}

func (s *service) querySummaryProxyStats(dimension, parentLabel, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	if dimension != "sourceIP" && dimension != "outbound" {
		return nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
	d, _, _ := summaryDimensionParts(dimension)
	column, _ := dimensionColumn(dimension)
	return s.summaryBreakdown(breakdown{dimension: d, dailyColumn: "label", minuteColumn: column,
		dailyFilter: " AND label = ? AND secondary_label = ?", minuteFilter: column + " = ? AND host = ?", args: []any{parentLabel, host}}, start, end, device)
}

func (s *service) queryConnectionDetails(dimension, primary, secondary string, start, end int64, device ...string) ([]connectionDetail, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()

	filter, args, err := detailFilter(dimension, primary, secondary)
	if err != nil {
		return nil, err
	}
	if dimension == "host" && s.currentDomainGroupingEnabled() {
		if net.ParseIP(primary) != nil {
			filter = "host = ?"
			args = []any{secondary}
		} else if net.ParseIP(secondary) == nil {
			// secondary is a raw subdomain — show all source IPs for that host
			filter = "host = ?"
			args = []any{secondary}
		} else {
			hostFilter, hostArgs := s.hostFilterArgs(primary)
			filter = hostFilter + " AND source_ip = ?"
			args = append(hostArgs, secondary)
		}
	}

	sqlFilter, sqlArgs := deviceFilter(device, filter, args)
	rows, err := s.db.Query(`
		SELECT device_id, destination_ip,
		       source_ip,
		       process,
		       outbound,
		       chains,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       COALESCE(SUM(count), 0) AS count
		FROM traffic_aggregated
		WHERE bucket_end > ? AND bucket_start BETWEEN ? AND ?
		  AND `+sqlFilter+`
		GROUP BY device_id, destination_ip, source_ip, process, outbound, chains
	`, append([]any{start, start - minuteMS + 1, end}, sqlArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	merged := make(map[string]*connectionDetail)
	for rows.Next() {
		var (
			item      connectionDetail
			chainsRaw string
		)
		if err := rows.Scan(
			&item.DeviceID, &item.DestinationIP,
			&item.SourceIP,
			&item.Process,
			&item.Outbound,
			&chainsRaw,
			&item.Upload,
			&item.Download,
			&item.Total,
			&item.Count,
		); err != nil {
			return nil, err
		}
		item.Chains = parseChains(chainsRaw)
		mergeConnectionDetailRows(merged, []connectionDetail{item})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	mergeConnectionDetailRows(merged, s.queryConnectionDetailsFromBuffer(filter, args, start, end, device...))
	return sortedConnectionDetailRows(merged), nil
}

type trendFilter struct {
	summary                                   bool
	offset                                    int64
	deviceID                                  string
	minuteFilter, dailyDimension, dailyFilter string
	args                                      []any
}

func (s *service) trendScope(dimension, label string, summary bool) (trendFilter, error) {
	q := trendFilter{summary: summary, dailyDimension: "total"}
	if dimension == "" && label == "" {
		return q, nil
	}
	if dimension == "" || label == "" {
		return q, errors.New("请选择要查看的分组")
	}
	column, err := dimensionColumn(dimension)
	if err != nil {
		return q, err
	}
	q.minuteFilter, q.args = column+" = ?", []any{label}
	if dimension == "device" {
		q.deviceID = label
	}
	if column == "host" {
		q.minuteFilter, q.args = s.hostFilterArgs(label)
	}
	if summary {
		d, field, err := summaryDimensionParts(dimension)
		if err != nil {
			return q, err
		}
		q.dailyDimension, q.dailyFilter = d, strings.ReplaceAll(q.minuteFilter, column, field)
	}
	return q, nil
}

type trendDay struct {
	device string
	start  int64
}

func (s *service) queryTrend(start, end, bucket int64, scope trendFilter, device ...string) ([]trendPoint, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	// Align to the dashboard's civil clock. A partial first bucket is labelled
	// with the requested start, and a partial last bucket still gets a point.
	first := start - ((start%bucket + scope.offset%bucket + bucket) % bucket)
	points := make([]trendPoint, (end-first)/bucket+1)
	for i := range points {
		points[i].Timestamp = maxInt64(start, first+int64(i)*bucket)
	}
	add := func(at, up, down int64) {
		p := &points[(maxInt64(start, at)-first)/bucket]
		p.Upload += up
		p.Download += down
	}
	// Rebucket minutes instead of moving UTC rollups to local midnight.
	// Historical totals whose minutes expired are reconciled per device/day.
	var w summaryWindow
	var err error
	dayKeys, groupBy := "'', 0", "slot"
	coverageDevice := device
	if scope.deviceID != "" && specificDevice(device) == "" {
		coverageDevice = []string{scope.deviceID}
	}
	if scope.summary {
		w, err = s.summaryWindow(start, end, coverageDevice)
		if err != nil {
			return nil, err
		}
		dayKeys = "device_id, (bucket_start/86400000)*86400000 AS utc_day"
		groupBy = "device_id, utc_day, slot"
	} else {
		points[0].Archived, err = s.hasArchivedMinutes(start, end, coverageDevice)
		if err != nil {
			return nil, err
		}
	}
	filter, args := deviceFilter(device, scope.minuteFilter, scope.args)
	if filter != "" {
		filter = " AND " + filter
	}
	rows, err := s.db.Query(`
		SELECT `+dayKeys+`,
			(MAX(bucket_start, ?) - ?) / ? AS slot, SUM(upload), SUM(download)
		FROM traffic_aggregated
		WHERE bucket_end > ? AND bucket_start BETWEEN ? AND ?`+filter+`
		GROUP BY `+groupBy, append([]any{start, first, bucket, start, start - minuteMS + 1, end}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	minutes := make(map[trendDay]trendPoint)
	for rows.Next() {
		var key trendDay
		var slot, up, down int64
		if err := rows.Scan(&key.device, &key.start, &slot, &up, &down); err != nil {
			return nil, err
		}
		add(first+slot*bucket, up, down)
		if scope.summary {
			total := minutes[key]
			total.Upload += up
			total.Download += down
			minutes[key] = total
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if scope.summary && w.first < w.through {
		filter, args = deviceFilter(device, scope.dailyFilter, scope.args)
		if filter != "" {
			filter = " AND " + filter
		}
		days, err := s.db.Query(`
			SELECT device_id,bucket_start,SUM(upload),SUM(download) FROM traffic_summary
			WHERE dimension=? AND bucket_start>=? AND bucket_start<?`+filter+`
			GROUP BY device_id,bucket_start`, append([]any{scope.dailyDimension, w.first, w.through}, args...)...)
		if err != nil {
			return nil, err
		}
		defer days.Close()
		for days.Next() {
			var key trendDay
			var up, down int64
			if err := days.Scan(&key.device, &key.start, &up, &down); err != nil {
				return nil, err
			}
			up -= minutes[key].Upload
			down -= minutes[key].Download
			if up < 0 || down < 0 {
				return nil, errors.New("历史汇总与分钟记录不一致，无法显示准确走势")
			}
			if up != 0 || down != 0 {
				// Keep complete UTC days in the total, but separate the portion
				// that cannot be assigned to an exact slot on the local chart.
				add(key.start, up, down)
				slot := (key.start - first) / bucket
				p := &points[slot]
				if bucket < summaryBucketSize || first+(slot+1)*bucket < key.start+summaryBucketSize {
					p.Archived = true
					p.ArchivedUpload += up
					p.ArchivedDownload += down
				}
			}
		}
		if err := days.Err(); err != nil {
			return nil, err
		}
	}
	if s.includesLocalDevice(device) {
		for _, entry := range s.aggregateBuffer {
			if aggregateEntryOverlapsRange(*entry, start, end) && matchesAggregateEntryFilters(*entry, scope.minuteFilter, scope.args) {
				add(entry.BucketStart, entry.Upload, entry.Download)
			}
		}
	}
	return points, nil
}

func (s *service) queryByFiltersFromRaw(groupColumn, extraFilter string, extraArgs []any, start, end int64) ([]aggregatedData, error) {
	return s.queryByFiltersFromTable(
		"traffic_logs",
		"timestamp BETWEEN ? AND ?",
		[]any{start, end},
		groupColumn,
		extraFilter,
		extraArgs,
		"COUNT(*)",
	)
}

func (s *service) queryByFiltersFromAggregates(groupColumn, extraFilter string, extraArgs []any, start, endExclusive int64) ([]aggregatedData, error) {
	if start < 0 || start > endExclusive {
		return []aggregatedData{}, nil
	}
	return s.queryByFiltersFromTable(
		"traffic_aggregated",
		"bucket_end > ? AND bucket_start BETWEEN ? AND ?",
		[]any{start, start - minuteMS + 1, endExclusive},
		groupColumn,
		extraFilter,
		extraArgs,
		"COALESCE(SUM(count), 0)",
	)
}

func (s *service) queryByFiltersFromBuffer(groupColumn, extraFilter string, extraArgs []any, start, end int64, device ...string) []aggregatedData {
	if !s.includesLocalDevice(device) {
		return nil
	}
	items := s.snapshotAggregateEntries(func(entry *aggregatedEntry) bool {
		return aggregateEntryOverlapsRange(*entry, start, end)
	})

	merged := make(map[string]*aggregatedData)
	for _, entry := range items {
		if !matchesAggregateEntryFilters(entry, extraFilter, extraArgs) {
			continue
		}
		label := aggregateEntryFieldValue(entry, groupColumn)
		if label == "" {
			continue
		}
		row, ok := merged[label]
		if !ok {
			row = &aggregatedData{Label: label}
			merged[label] = row
		}
		row.Upload += entry.Upload
		row.Download += entry.Download
		row.Total += entry.Upload + entry.Download
		row.Count += entry.Count
	}

	return sortedAggregatedDataRows(merged)
}

func (s *service) queryByFiltersFromTable(table, timeFilter string, timeArgs []any, groupColumn, extraFilter string, extraArgs []any, countExpr string) ([]aggregatedData, error) {
	fromClause := table
	// Unfiltered GROUP BY over traffic_aggregated: without a hint the planner
	// picks a covering scan of the single-column dimension index, which touches
	// every row and makes query time proportional to the whole table. Forcing the
	// bucket index bounds the scan to the requested time range (e.g. ~35x faster
	// for a 7-day view on a 1M+ row table).
	if table == "traffic_aggregated" {
		switch extraFilter {
		case "":
			fromClause += " INDEXED BY idx_traffic_aggregated_bucket"
		case "device_id = ?":
			fromClause += " INDEXED BY idx_traffic_aggregated_device_bucket"
		}
	}
	base := `
		SELECT ` + groupColumn + ` AS label,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       ` + countExpr + ` AS count
		FROM ` + fromClause + `
		WHERE ` + timeFilter

	args := append([]any{}, timeArgs...)
	if extraFilter != "" {
		base += " AND " + extraFilter
		args = append(args, extraArgs...)
	}
	base += `
		GROUP BY ` + groupColumn + `
		ORDER BY total DESC, label ASC
	`

	rows, err := s.db.Query(base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]aggregatedData, 0)
	for rows.Next() {
		var item aggregatedData
		if err := rows.Scan(&item.Label, &item.Upload, &item.Download, &item.Total, &item.Count); err != nil {
			return nil, err
		}
		results = append(results, item)
	}
	return results, rows.Err()
}

func (s *service) queryTrendFromRaw(start, end, bucket int64) ([]trendPoint, error) {
	rows, err := s.db.Query(`
		SELECT ((timestamp / ?) * ?) AS bucket_start,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download
		FROM traffic_logs
		WHERE timestamp BETWEEN ? AND ?
		GROUP BY bucket_start
		ORDER BY bucket_start ASC
	`, bucket, bucket, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]trendPoint, 0)
	for rows.Next() {
		var point trendPoint
		if err := rows.Scan(&point.Timestamp, &point.Upload, &point.Download); err != nil {
			return nil, err
		}
		results = append(results, point)
	}
	return results, rows.Err()
}

func (s *service) queryConnectionDetailsFromBuffer(filter string, args []any, start, end int64, device ...string) []connectionDetail {
	if !s.includesLocalDevice(device) {
		return nil
	}
	items := s.snapshotAggregateEntries(func(entry *aggregatedEntry) bool {
		return aggregateEntryOverlapsRange(*entry, start, end)
	})

	merged := make(map[string]*connectionDetail)
	for _, entry := range items {
		if !matchesAggregateEntryFilters(entry, filter, args) {
			continue
		}
		item := connectionDetail{
			DeviceID:      entry.DeviceID,
			DestinationIP: entry.DestinationIP,
			SourceIP:      entry.SourceIP,
			Process:       entry.Process,
			Outbound:      entry.Outbound,
			Chains:        parseChains(entry.Chains),
			Upload:        entry.Upload,
			Download:      entry.Download,
			Total:         entry.Upload + entry.Download,
			Count:         entry.Count,
		}
		mergeConnectionDetailRows(merged, []connectionDetail{item})
	}

	return sortedConnectionDetailRows(merged)
}

func aggregateEntryOverlapsRange(entry aggregatedEntry, start, end int64) bool {
	return entry.BucketEnd > start && entry.BucketStart <= end
}

func matchesAggregateEntryFilters(entry aggregatedEntry, filter string, args []any) bool {
	if filter == "" {
		return true
	}

	clauses := strings.Split(filter, " AND ")
	argIdx := 0
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if argIdx >= len(args) {
			return false
		}
		// Handle compound clause: (col = ? OR col LIKE ?)
		// Used for normalized-host LIKE expansion. Consumes 2 args.
		if strings.HasPrefix(clause, "(") && strings.HasSuffix(clause, ")") {
			if argIdx+1 >= len(args) {
				return false
			}
			inner := clause[1 : len(clause)-1]
			parts := strings.SplitN(inner, " OR ", 2)
			if len(parts) != 2 {
				return false
			}
			col := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[0]), "= ?"))
			col = strings.TrimSpace(strings.TrimSuffix(col, " = ?"))
			fieldVal := aggregateEntryFieldValue(entry, col)
			exactVal := fmt.Sprint(args[argIdx])
			likePattern := fmt.Sprint(args[argIdx+1])
			if fieldVal != exactVal && !matchesLikePattern(fieldVal, likePattern) {
				return false
			}
			argIdx += 2
			continue
		}
		// Handle simple clause: col = ?
		column := strings.TrimSpace(strings.TrimSuffix(clause, "= ?"))
		column = strings.TrimSpace(strings.TrimSuffix(column, " = ?"))
		if column == "" {
			return false
		}
		if aggregateEntryFieldValue(entry, column) != fmt.Sprint(args[argIdx]) {
			return false
		}
		argIdx++
	}

	return argIdx == len(args)
}

// matchesLikePattern matches the "%.suffix" pattern (prefix wildcard only).
func matchesLikePattern(value, pattern string) bool {
	if strings.HasPrefix(pattern, "%.") {
		return strings.HasSuffix(value, pattern[1:])
	}
	return value == pattern
}

func aggregateEntryFieldValue(entry aggregatedEntry, column string) string {
	switch column {
	case "device_id":
		return entry.DeviceID
	case "source_ip":
		return entry.SourceIP
	case "host":
		return entry.Host
	case "destination_ip":
		return entry.DestinationIP
	case "process":
		return entry.Process
	case "outbound":
		return entry.Outbound
	case "chains":
		return entry.Chains
	case "rule_group":
		return entry.RuleGroup
	default:
		return ""
	}
}

func fullMinuteBucketRange(start, end int64) (int64, int64) {
	aggregateStart := ((start + 60000 - 1) / 60000) * 60000
	aggregateEndExclusive := ((end + 1) / 60000) * 60000
	if aggregateStart < 0 {
		aggregateStart = 0
	}
	if aggregateEndExclusive < 0 {
		aggregateEndExclusive = 0
	}
	if aggregateStart > aggregateEndExclusive {
		return aggregateStart, aggregateStart
	}
	return aggregateStart, aggregateEndExclusive
}

func mergeAggregatedDataRows(target map[string]*aggregatedData, items []aggregatedData) {
	for _, item := range items {
		existing, ok := target[item.Label]
		if !ok {
			copyItem := item
			target[item.Label] = &copyItem
			continue
		}
		existing.Upload += item.Upload
		existing.Download += item.Download
		existing.Total += item.Total
		existing.Count += item.Count
	}
}

func sortedAggregatedDataRows(items map[string]*aggregatedData) []aggregatedData {
	results := make([]aggregatedData, 0, len(items))
	for _, item := range items {
		results = append(results, *item)
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Total == results[j].Total {
			return results[i].Label < results[j].Label
		}
		return results[i].Total > results[j].Total
	})
	return results
}

func mergeConnectionDetailRows(target map[string]*connectionDetail, items []connectionDetail) {
	for _, item := range items {
		key := connectionDetailKey(item)
		existing, ok := target[key]
		if !ok {
			copyItem := item
			target[key] = &copyItem
			continue
		}
		existing.Upload += item.Upload
		existing.Download += item.Download
		existing.Total += item.Total
		existing.Count += item.Count
	}
}

func sortedConnectionDetailRows(items map[string]*connectionDetail) []connectionDetail {
	results := make([]connectionDetail, 0, len(items))
	for _, item := range items {
		results = append(results, *item)
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Total == results[j].Total {
			if results[i].DeviceID != results[j].DeviceID {
				return results[i].DeviceID < results[j].DeviceID
			}
			if results[i].DestinationIP == results[j].DestinationIP {
				if results[i].SourceIP == results[j].SourceIP {
					return results[i].Process < results[j].Process
				}
				return results[i].SourceIP < results[j].SourceIP
			}
			return results[i].DestinationIP < results[j].DestinationIP
		}
		return results[i].Total > results[j].Total
	})
	return results
}

func connectionDetailKey(item connectionDetail) string {
	return strings.Join([]string{
		item.DeviceID, item.DestinationIP,
		item.SourceIP,
		item.Process,
		item.Outbound,
		strings.Join(item.Chains, "\x1f"),
	}, "\x00")
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func parseTimeRange(r *http.Request) (int64, int64, error) {
	start := parseInt64(r.URL.Query().Get("start"), 0)
	end := parseInt64(r.URL.Query().Get("end"), 0)
	if start <= 0 || end <= 0 {
		return 0, 0, errors.New("start and end are required")
	}
	if end < start {
		return 0, 0, errors.New("end must be greater than or equal to start")
	}
	return start, end, nil
}

func dimensionColumn(dimension string) (string, error) {
	switch dimension {
	case "device":
		return "device_id", nil
	case "sourceIP":
		return "source_ip", nil
	case "host":
		return "host", nil
	case "process":
		return "process", nil
	case "outbound":
		return "outbound", nil
	case "rule":
		return "rule_group", nil
	default:
		return "", fmt.Errorf("unsupported dimension %q", dimension)
	}
}

func detailFilter(dimension, primary, secondary string) (string, []any, error) {
	switch dimension {
	case "device":
		return "device_id = ? AND host = ?", []any{primary, secondary}, nil
	case "sourceIP":
		return "source_ip = ? AND host = ?", []any{primary, secondary}, nil
	case "host":
		return "host = ? AND source_ip = ?", []any{primary, secondary}, nil
	case "outbound":
		return "outbound = ? AND host = ?", []any{primary, secondary}, nil
	case "process":
		return "process = ? AND host = ?", []any{primary, secondary}, nil
	case "rule":
		return "rule_group = ? AND host = ?", []any{primary, secondary}, nil
	default:
		return "", nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
}

// unknownRuleGroup marks traffic whose matched rule was not recorded (legacy
// rows and connections without rule info). It is hidden from the 规则 view,
// unlike a real catch-all MATCH rule which is labelled "match" and shown.
const unknownRuleGroup = "unknown"

// ruleGroupLabel derives a display group from the Clash rule that matched a
// connection. Rule type and payload come straight from Mihomo's /connections
// (e.g. rule="GeoSite", rulePayload="telegram"), so a bare IP like
// 91.108.56.108 can be surfaced as "geosite:telegram" instead of an opaque IP.
func ruleGroupLabel(rule, rulePayload string) string {
	rule = strings.ToLower(strings.TrimSpace(rule))
	rulePayload = strings.TrimSpace(rulePayload)
	if rule == "" {
		return unknownRuleGroup
	}
	if rulePayload == "" {
		return rule
	}
	return rule + ":" + rulePayload
}

func outboundName(chains []string) string {
	if len(chains) == 0 || chains[0] == "" {
		return directOutboundName
	}
	return chains[0]
}

// directOutboundName is the outbound Clash/Mihomo reports for connections that
// bypass every proxy node. A chain that contains it never reached a proxy, so
// the connection counts as direct traffic.
const directOutboundName = "DIRECT"

func isDirectConnection(chains []string) bool {
	for _, hop := range sanitizeChains(chains) {
		if strings.EqualFold(strings.TrimSpace(hop), directOutboundName) {
			return true
		}
	}
	return false
}

func sanitizeChains(chains []string) []string {
	if len(chains) == 0 {
		return []string{directOutboundName}
	}

	cleaned := make([]string, 0, len(chains))
	for _, chain := range chains {
		chain = strings.TrimSpace(chain)
		if chain != "" {
			cleaned = append(cleaned, chain)
		}
	}
	if len(cleaned) == 0 {
		return []string{directOutboundName}
	}
	return cleaned
}

func parseChains(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{"DIRECT"}
	}

	var chains []string
	if err := json.Unmarshal([]byte(raw), &chains); err != nil {
		return []string{raw}
	}
	return sanitizeChains(chains)
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func getenv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func parseInt64(value string, fallback int64) int64 {
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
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
