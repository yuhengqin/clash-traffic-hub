package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
)

func IsBusyOrLocked(err error) bool {
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code == sqlite3.ErrBusy || sqliteErr.Code == sqlite3.ErrLocked
	}
	return false
}

func Open(path, deviceID string) (*sql.DB, error) {
	return openDatabase(path, deviceID, false)
}

// OpenHub defers summary recovery to the background worker.
func OpenHub(path, deviceID string) (*sql.DB, error) {
	return openDatabase(path, deviceID, true)
}

func openDatabase(path, deviceID string, deferSummaries bool) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}

	// 在创建表、切换 WAL 或清理索引前拒绝未知版本。
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, err
	}
	if version > 3 {
		db.Close()
		return nil, fmt.Errorf("数据库版本 %d 高于程序支持的版本 3", version)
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
	if !deferSummaries {
		if err := BackfillSummary(db, nowMS); err != nil {
			db.Close()
			return nil, err
		}
	}

	return db, nil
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
			GROUP BY (timestamp / 60000) * 60000, source_ip, host, destination_ip, process, outbound, chains, rule_group
		)
		INSERT INTO traffic_aggregated
		(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		 chains, rule_group, upload, download, count, sync_ver, updated_at)
		SELECT :device, bucket_start, bucket_start + 60000, source_ip, host, destination_ip, process,
		       outbound, chains, rule_group, upload, download, count, (SELECT sync_ver FROM previous) +
		       ROW_NUMBER() OVER (ORDER BY bucket_start, source_ip, host, destination_ip, process, outbound, chains, rule_group),
		       bucket_start + 60000
		FROM entries WHERE true
		ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, agent_minute)
		DO UPDATE SET upload = excluded.upload, download = excluded.download, count = excluded.count,
		              sync_ver = excluded.sync_ver, updated_at = excluded.updated_at
	`, sql.Named("device", deviceID), sql.Named("before", beforeMS), sql.Named("cursor_key", CursorKey(deviceID)))
	return err
}

const (
	minuteMS          = int64(time.Minute / time.Millisecond)
	summaryBucketSize = int64(24 * time.Hour / time.Millisecond)
)

func EpochKey(device string) string { return "upload_epoch:" + device }

func CursorKey(device string) string { return "upload_last_synced_ver:" + device }
