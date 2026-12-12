package monitor

import (
	"testing"
	"time"
)

func TestOpenDatabaseAddsDetailColumns(t *testing.T) {
	svc := newTestService(t)

	rows, err := svc.db.Query(`PRAGMA table_info(traffic_aggregated)`)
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

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: now - int64(31*24*time.Hour/time.Millisecond), BucketEnd: now - int64(31*24*time.Hour/time.Millisecond) + 60000, SourceIP: "old-agg", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 3, Download: 3, Count: 1},
		{BucketStart: now - int64(20*24*time.Hour/time.Millisecond), BucketEnd: now - int64(20*24*time.Hour/time.Millisecond) + 60000, SourceIP: "keep-agg", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 4, Download: 4, Count: 1},
	})

	if err := svc.cleanupOldLogs(now); err != nil {
		t.Fatalf("cleanupOldLogs: %v", err)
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
