package monitor

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenDatabaseAddsDetailColumns(t *testing.T) {
	svc := newTestService(t)

	rows, err := svc.db.Query(`PRAGMA table_info(traffic_logs)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer rows.Close()

	columns := map[string]bool{}
	for rows.Next() {
		var (
			cid        int
			name       string
			typeName   string
			notNull    int
			defaultV   any
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &typeName, &notNull, &defaultV, &primaryKey); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		columns[name] = true
	}

	for _, name := range []string{"destination_ip", "chains"} {
		if !columns[name] {
			t.Fatalf("expected column %q to exist", name)
		}
	}
}

func TestCleanupOldLogsKeepsThirtyDaysOfAggregates(t *testing.T) {
	svc := newTestService(t)

	now := time.Date(2026, 4, 16, 12, 0, 0, 0, time.Local).UnixMilli()

	insertTestLogs(t, svc.db, []trafficLog{
		{Timestamp: now - int64(4*24*time.Hour/time.Millisecond), SourceIP: "old-raw", Host: "a.com", Process: "chrome", Outbound: "NodeA", Upload: 1, Download: 1},
		{Timestamp: now - int64(2*24*time.Hour/time.Millisecond), SourceIP: "keep-raw", Host: "a.com", Process: "chrome", Outbound: "NodeA", Upload: 2, Download: 2},
	})
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: now - int64(31*24*time.Hour/time.Millisecond), BucketEnd: now - int64(31*24*time.Hour/time.Millisecond) + 60000, SourceIP: "old-agg", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 3, Download: 3, Count: 1},
		{BucketStart: now - int64(20*24*time.Hour/time.Millisecond), BucketEnd: now - int64(20*24*time.Hour/time.Millisecond) + 60000, SourceIP: "keep-agg", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 4, Download: 4, Count: 1},
	})

	if err := svc.cleanupOldLogs(now); err != nil {
		t.Fatalf("cleanupOldLogs: %v", err)
	}

	var rawCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_logs`).Scan(&rawCount); err != nil {
		t.Fatalf("count traffic_logs: %v", err)
	}
	if rawCount != 0 {
		t.Fatalf("expected cleanup to remove persisted raw logs, got %d rows", rawCount)
	}

	var aggregateCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated`).Scan(&aggregateCount); err != nil {
		t.Fatalf("count traffic_aggregated: %v", err)
	}
	if aggregateCount != 1 {
		t.Fatalf("expected 1 aggregate row after cleanup, got %d", aggregateCount)
	}
}

func TestCleanupOldLogsKeepsSummaryForFourTimesRetention(t *testing.T) {
	svc := newTestService(t)

	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.Local).UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	insertSummaryRows := func(bucketStart int64, label string) {
		t.Helper()
		_, err := svc.db.Exec(`
			INSERT INTO traffic_summary
			(bucket_start, bucket_end, dimension, label, secondary_label, upload, download, count)
			VALUES (?, ?, 'source_ip', ?, '', 1, 2, 3)
		`, bucketStart, bucketStart+day, label)
		if err != nil {
			t.Fatalf("insert traffic_summary: %v", err)
		}
	}

	cutoff := now - int64(svc.aggregateRetentionDays*4)*day
	insertSummaryRows(cutoff-2*day, "old")
	insertSummaryRows(cutoff+day, "keep")

	if err := svc.cleanupOldLogs(now); err != nil {
		t.Fatalf("cleanupOldLogs: %v", err)
	}

	var labels []string
	rows, err := svc.db.Query(`SELECT label FROM traffic_summary ORDER BY label`)
	if err != nil {
		t.Fatalf("query traffic_summary: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			t.Fatalf("scan traffic_summary: %v", err)
		}
		labels = append(labels, label)
	}
	if len(labels) != 1 || labels[0] != "keep" {
		t.Fatalf("expected only recent summary row, got %v", labels)
	}
}

func TestOpenDatabaseUpgradesLegacySchemaWithoutRuleGroup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE traffic_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			timestamp INTEGER NOT NULL,
			source_ip TEXT NOT NULL,
			host TEXT NOT NULL,
			destination_ip TEXT NOT NULL DEFAULT '',
			process TEXT NOT NULL,
			outbound TEXT NOT NULL,
			chains TEXT NOT NULL DEFAULT '[]',
			upload INTEGER NOT NULL,
			download INTEGER NOT NULL
		);
		CREATE TABLE traffic_aggregated (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			bucket_start INTEGER NOT NULL,
			bucket_end INTEGER NOT NULL,
			source_ip TEXT NOT NULL,
			host TEXT NOT NULL,
			destination_ip TEXT NOT NULL DEFAULT '',
			process TEXT NOT NULL,
			outbound TEXT NOT NULL,
			chains TEXT NOT NULL DEFAULT '[]',
			upload INTEGER NOT NULL,
			download INTEGER NOT NULL,
			count INTEGER NOT NULL,
			UNIQUE(bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
		);
	`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	opened, err := openDatabase(path)
	if err != nil {
		t.Fatalf("openDatabase on legacy db: %v", err)
	}
	defer opened.Close()

	for _, table := range []string{"traffic_logs", "traffic_aggregated"} {
		var count int
		if err := opened.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('` + table + `') WHERE name = 'rule_group'`).Scan(&count); err != nil {
			t.Fatalf("check rule_group in %s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("expected rule_group column in %s after upgrade, got %d", table, count)
		}
	}
}

func TestOpenDatabaseDropsLegacyTrafficLogsPerColumnIndexes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE traffic_logs (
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
		CREATE INDEX idx_traffic_logs_timestamp ON traffic_logs(timestamp);
		CREATE INDEX idx_traffic_logs_source_ip ON traffic_logs(source_ip);
		CREATE INDEX idx_traffic_logs_host ON traffic_logs(host);
		CREATE INDEX idx_traffic_logs_process ON traffic_logs(process);
		CREATE INDEX idx_traffic_logs_outbound ON traffic_logs(outbound);
		CREATE INDEX idx_traffic_logs_rule_group ON traffic_logs(rule_group);
	`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	opened, err := openDatabase(path)
	if err != nil {
		t.Fatalf("openDatabase on legacy db: %v", err)
	}
	defer opened.Close()

	rows, err := opened.Query(`PRAGMA index_list(traffic_logs)`)
	if err != nil {
		t.Fatalf("index_list: %v", err)
	}
	defer rows.Close()

	indexes := map[string]bool{}
	for rows.Next() {
		var (
			seq     int
			name    string
			unique  int
			origin  string
			partial int
		)
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			t.Fatalf("scan index_list: %v", err)
		}
		indexes[name] = true
	}

	for _, dropped := range []string{
		"idx_traffic_logs_source_ip",
		"idx_traffic_logs_host",
		"idx_traffic_logs_process",
		"idx_traffic_logs_outbound",
		"idx_traffic_logs_rule_group",
	} {
		if indexes[dropped] {
			t.Errorf("expected legacy index %q to be dropped", dropped)
		}
	}
	if !indexes["idx_traffic_logs_timestamp"] {
		t.Errorf("expected idx_traffic_logs_timestamp to be kept")
	}
}

func TestLegacyMatchRowsRelabeledOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upgrade.db")

	// Simulate a database already migrated by the first rule_group build:
	// openDatabase creates the full schema, then we force user_version back to
	// 0 and insert rows labelled "match" (the old default for legacy data).
	opened, err := openDatabase(path)
	if err != nil {
		t.Fatalf("openDatabase: %v", err)
	}
	if _, err := opened.Exec(`PRAGMA user_version = 0`); err != nil {
		opened.Close()
		t.Fatalf("reset user_version: %v", err)
	}
	if _, err := opened.Exec(`
		INSERT INTO traffic_aggregated (bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download, count)
		VALUES (0, 60000, '192.168.1.2', 'old.example.com', '', 'curl', 'DIRECT', '["DIRECT"]', 'match', 10, 20, 1);
		INSERT INTO traffic_logs (timestamp, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download)
		VALUES (1000, '192.168.1.2', 'old.example.com', '', 'curl', 'DIRECT', '["DIRECT"]', 'match', 10, 20);
		INSERT INTO traffic_summary (bucket_start, bucket_end, dimension, label, secondary_label, upload, download, count)
		VALUES (0, 60000, 'rule', 'match', 'old.example.com', 10, 20, 1);
	`); err != nil {
		opened.Close()
		t.Fatalf("insert legacy match rows: %v", err)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	// Reopen: the one-time re-label should convert legacy "match" rows to
	// "unknown" (hidden) and bump user_version so a real MATCH rule is never
	// relabelled on subsequent starts.
	reopened, err := openDatabase(path)
	if err != nil {
		t.Fatalf("reopenDatabase: %v", err)
	}
	defer reopened.Close()

	var version int
	if err := reopened.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 3 {
		t.Fatalf("expected user_version 3 after migration, got %d", version)
	}

	for _, stmt := range []string{
		`SELECT COUNT(*) FROM traffic_aggregated WHERE rule_group = 'match'`,
		`SELECT COUNT(*) FROM traffic_logs WHERE rule_group = 'match'`,
		`SELECT COUNT(*) FROM traffic_summary WHERE dimension = 'rule' AND label = 'match'`,
	} {
		var count int
		if err := reopened.QueryRow(stmt).Scan(&count); err != nil {
			t.Fatalf("count match rows: %v", err)
		}
		if count != 0 {
			t.Errorf("expected no 'match' rows left, got %d for %q", count, stmt)
		}
	}

	var unknown int
	if err := reopened.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated WHERE rule_group = 'unknown'`).Scan(&unknown); err != nil {
		t.Fatalf("count unknown rows: %v", err)
	}
	if unknown != 1 {
		t.Errorf("expected 1 unknown aggregate row after relabel, got %d", unknown)
	}
}
