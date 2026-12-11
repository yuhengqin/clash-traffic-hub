package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func migrateDeviceSchema(db *sql.DB, deviceID string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}

	// Version 0 used "match" for rows collected before rule capture existed.
	if version < 1 {
		if _, err := tx.Exec(`
			UPDATE traffic_logs SET rule_group = 'unknown' WHERE rule_group = 'match';
			UPDATE traffic_aggregated SET rule_group = 'unknown' WHERE rule_group = 'match';
			UPDATE traffic_summary SET label = 'unknown' WHERE dimension = 'rule' AND label = 'match';
			PRAGMA user_version = 1;
		`); err != nil {
			return err
		}
	}

	var aggregatesHaveDevice, summariesHaveDevice bool
	if err := tx.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM pragma_table_info('traffic_aggregated') WHERE name = 'device_id'),
		EXISTS(SELECT 1 FROM pragma_table_info('traffic_summary') WHERE name = 'device_id')`).
		Scan(&aggregatesHaveDevice, &summariesHaveDevice); err != nil {
		return err
	}

	if !aggregatesHaveDevice {
		if _, err := tx.Exec(`
			CREATE TABLE traffic_aggregated_v2 (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				bucket_start INTEGER NOT NULL,
				bucket_end INTEGER NOT NULL,
				device_id TEXT NOT NULL DEFAULT 'local',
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
				sync_ver INTEGER NOT NULL DEFAULT 0,
				updated_at INTEGER NOT NULL DEFAULT 0,
				UNIQUE(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
			);
			INSERT INTO traffic_aggregated_v2
			(id, bucket_start, bucket_end, device_id, source_ip, host, destination_ip, process,
			 outbound, chains, rule_group, upload, download, count, sync_ver, updated_at)
			SELECT id, bucket_start, bucket_end, ?, source_ip, host, destination_ip, process,
			       outbound, chains, rule_group, upload, download, count, id, bucket_end
			FROM traffic_aggregated;
			DROP TABLE traffic_aggregated;
			ALTER TABLE traffic_aggregated_v2 RENAME TO traffic_aggregated;
		`, deviceID); err != nil {
			return fmt.Errorf("migrate minute buckets: %w", err)
		}
	}
	if !summariesHaveDevice {
		if _, err := tx.Exec(`
			CREATE TABLE traffic_summary_v2 (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				bucket_start INTEGER NOT NULL,
				bucket_end INTEGER NOT NULL,
				device_id TEXT NOT NULL DEFAULT 'local',
				dimension TEXT NOT NULL,
				label TEXT NOT NULL,
				secondary_label TEXT NOT NULL DEFAULT '',
				upload INTEGER NOT NULL,
				download INTEGER NOT NULL,
				count INTEGER NOT NULL,
				UNIQUE(device_id, bucket_start, bucket_end, dimension, label, secondary_label)
			);
			INSERT INTO traffic_summary_v2
			(id, bucket_start, bucket_end, device_id, dimension, label, secondary_label, upload, download, count)
			SELECT id, bucket_start, bucket_end, ?, dimension, label, secondary_label, upload, download, count
			FROM traffic_summary;
			DROP TABLE traffic_summary;
			ALTER TABLE traffic_summary_v2 RENAME TO traffic_summary;
		`, deviceID); err != nil {
			return fmt.Errorf("migrate daily summaries: %w", err)
		}
	}

	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_bucket ON traffic_aggregated(bucket_start, bucket_end);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_device_bucket ON traffic_aggregated(device_id, bucket_start, bucket_end);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_sync_ver ON traffic_aggregated(device_id, sync_ver);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_source_ip ON traffic_aggregated(source_ip);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_host ON traffic_aggregated(host);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_process ON traffic_aggregated(process);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_outbound ON traffic_aggregated(outbound);
		CREATE INDEX IF NOT EXISTS idx_traffic_aggregated_rule_group ON traffic_aggregated(rule_group);

		CREATE INDEX IF NOT EXISTS idx_traffic_summary_bucket ON traffic_summary(bucket_start, bucket_end);
		CREATE INDEX IF NOT EXISTS idx_traffic_summary_device_bucket ON traffic_summary(device_id, bucket_start, bucket_end);
		CREATE INDEX IF NOT EXISTS idx_traffic_summary_dimension_label ON traffic_summary(dimension, label, bucket_start, bucket_end);
		CREATE INDEX IF NOT EXISTS idx_traffic_summary_secondary_label ON traffic_summary(dimension, secondary_label, bucket_start, bucket_end);

		CREATE TABLE IF NOT EXISTS devices (
			device_id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL DEFAULT '',
			last_seen_at INTEGER NOT NULL DEFAULT 0,
			last_upload_at INTEGER NOT NULL DEFAULT 0,
			last_clock_offset_ms INTEGER NOT NULL DEFAULT 0,
			last_bucket_end INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS agent_bucket_times (
			device_id TEXT NOT NULL,
			agent_bucket_start INTEGER NOT NULL,
			bucket_start INTEGER NOT NULL,
			PRIMARY KEY (device_id, agent_bucket_start)
		);
		CREATE INDEX IF NOT EXISTS idx_agent_bucket_times_start ON agent_bucket_times(bucket_start);
		INSERT INTO devices (device_id, display_name) VALUES (?, ?) ON CONFLICT(device_id) DO NOTHING;
	`, deviceID, deviceID); err != nil {
		return err
	}
	if version < 2 {
		if _, err := tx.Exec(`PRAGMA user_version = 2`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// An individual day can be complete even while an older day for another
// device is still awaiting rollup. The daily total is the coverage marker.
const uncoveredSummaryDay = `NOT EXISTS (
	SELECT 1 FROM traffic_summary AS covered
	WHERE covered.device_id = traffic_aggregated.device_id
	  AND covered.bucket_start = (traffic_aggregated.bucket_start / 86400000) * 86400000
	  AND covered.bucket_end = covered.bucket_start + 86400000
	  AND covered.dimension = 'total' AND covered.label = 'total' AND covered.secondary_label = ''
)`

const writeDailySummaries = `
	INSERT INTO traffic_summary
	(device_id, bucket_start, bucket_end, dimension, label, secondary_label, upload, download, count)
	SELECT device_id,
	       (bucket_start / 86400000) * 86400000 AS day_start,
	       (bucket_start / 86400000) * 86400000 + 86400000,
	       d.dimension,
	       CASE d.dimension WHEN 'source_ip' THEN source_ip WHEN 'outbound' THEN outbound
	                        WHEN 'rule' THEN rule_group ELSE 'total' END AS dimension_label,
	       CASE d.dimension WHEN 'total' THEN '' ELSE host END AS secondary,
	       SUM(upload), SUM(download), SUM(count)
	FROM traffic_aggregated
	CROSS JOIN (
		SELECT 'source_ip' AS dimension UNION ALL SELECT 'outbound' UNION ALL SELECT 'rule' UNION ALL SELECT 'total'
	) AS d
	WHERE `

const groupDailySummaries = ` GROUP BY device_id, day_start, d.dimension, dimension_label, secondary`

func backfillSummary(db *sql.DB, beforeMS int64) error {
	end := beforeMS / summaryBucketSize * summaryBucketSize
	if end <= 0 {
		return nil
	}
	firstDay, err := summaryScanStart(db, 0, end-1, "")
	if err != nil || !firstDay.Valid {
		return err
	}
	_, err = db.Exec(writeDailySummaries+
		`bucket_start >= ? AND bucket_start < ? AND `+uncoveredSummaryDay+groupDailySummaries+
		` ON CONFLICT(device_id, bucket_start, bucket_end, dimension, label, secondary_label)
		   DO UPDATE SET upload = excluded.upload, download = excluded.download, count = excluded.count`, firstDay.Int64, end)
	return err
}

func rebuildSummaryDays(ctx context.Context, tx *sql.Tx, deviceID string, days map[int64]struct{}) error {
	for day := range days {
		end := day + summaryBucketSize
		if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_summary
			WHERE device_id = ? AND bucket_start = ? AND bucket_end = ?`, deviceID, day, end); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, writeDailySummaries+
			`device_id = ? AND bucket_start >= ? AND bucket_start < ?`+groupDailySummaries, deviceID, day, end); err != nil {
			return err
		}
	}
	return nil
}

func deviceFilter(device []string, filter string, args []any) (string, []any) {
	id := specificDevice(device)
	if id == "" {
		return filter, args
	}
	if filter != "" {
		filter = " AND " + filter
	}
	return "device_id = ?" + filter, append([]any{id}, args...)
}

// Each recursive step seeks to the next device or the next day with traffic
// using the device/bucket index. Already summarized minutes are never scanned
// to find where detail fallback needs to start.
const firstUncoveredDay = `
	WITH RECURSIVE aggregate_devices(device_id) AS (
		SELECT CASE WHEN :device <> '' THEN :device ELSE (SELECT MIN(device_id) FROM traffic_aggregated) END
		UNION ALL
		SELECT (SELECT MIN(a.device_id) FROM traffic_aggregated AS a WHERE a.device_id > d.device_id)
		FROM aggregate_devices AS d WHERE :device = '' AND d.device_id IS NOT NULL
	), aggregate_days(device_id, day_start) AS (
		SELECT d.device_id, (
			SELECT (a.bucket_start / 86400000) * 86400000
			FROM traffic_aggregated AS a
			WHERE a.device_id = d.device_id AND a.bucket_start >= :from AND a.bucket_start <= :through
			ORDER BY a.bucket_start LIMIT 1
		)
		FROM aggregate_devices AS d WHERE d.device_id IS NOT NULL
		UNION ALL
		SELECT d.device_id, (
			SELECT (a.bucket_start / 86400000) * 86400000
			FROM traffic_aggregated AS a
			WHERE a.device_id = d.device_id AND a.bucket_start >= d.day_start + 86400000 AND a.bucket_start <= :through
			ORDER BY a.bucket_start LIMIT 1
		)
		FROM aggregate_days AS d WHERE d.day_start IS NOT NULL AND d.day_start < :through
	)
	SELECT MIN(day_start) FROM aggregate_days AS d
	WHERE d.day_start IS NOT NULL AND NOT EXISTS (
		SELECT 1 FROM traffic_summary AS covered
		WHERE covered.device_id = d.device_id AND covered.bucket_start = d.day_start
		  AND covered.bucket_end = d.day_start + 86400000
		  AND covered.dimension = 'total' AND covered.label = 'total' AND covered.secondary_label = ''
	)
`

func summaryScanStart(db *sql.DB, start, end int64, device string) (sql.NullInt64, error) {
	var firstDay sql.NullInt64
	// Include the bucket overlapping start, even if it began on the previous day.
	from := maxInt64(0, start-minuteMS+1)
	err := db.QueryRow(firstUncoveredDay,
		sql.Named("device", device), sql.Named("from", from), sql.Named("through", end)).Scan(&firstDay)
	return firstDay, err
}

func (s *service) summaryFallbackStart(start, end int64, device []string) (int64, error) {
	firstDay, err := summaryScanStart(s.db, start, end, specificDevice(device))
	if !firstDay.Valid {
		return -1, err
	}
	return maxInt64(start, firstDay.Int64), err
}

func specificDevice(device []string) string {
	if len(device) == 0 || device[0] == "all" {
		return ""
	}
	return device[0]
}

func (s *service) includesLocalDevice(devices []string) bool {
	device := specificDevice(devices)
	return device == "" || device == localDeviceID(s.deviceID)
}

// Only whole UTC days can be read from traffic_summary. Resolve the two
// edges from the same minute buckets as the detail view.
type summaryWindow struct {
	first, through int64      // complete UTC days, inclusive start and exclusive end
	edges          [][2]int64 // inclusive minute ranges
}

var errPartialArchive = errors.New("所选时段的部分早期记录只保留了整日汇总，无法精确拆分。请扩大时间范围以包含完整的 UTC 日期，或选择较近的日期。")

// Retention can expire only part of a day. A single remaining minute
// does not imply the whole day's detail is still available.
func (s *service) hasArchivedMinutes(start, end int64, device []string) (bool, error) {
	id := specificDevice(device)
	var incomplete bool
	err := s.db.QueryRow(`
		SELECT EXISTS (
			SELECT 1 FROM traffic_summary d
			WHERE d.dimension='total' AND d.bucket_start BETWEEN ? AND ? AND (?='' OR d.device_id=?)
			  AND d.upload+d.download > COALESCE((
				SELECT SUM(a.upload+a.download) FROM traffic_aggregated a
				WHERE a.device_id=d.device_id AND a.bucket_start>=d.bucket_start AND a.bucket_start<d.bucket_end
			  ),0)
		)`, start/summaryBucketSize*summaryBucketSize, end, id, id).Scan(&incomplete)
	return incomplete, err
}

func (s *service) summaryWindow(start, end int64, device []string) (summaryWindow, error) {
	const day = summaryBucketSize
	lo, hi := start/minuteMS*minuteMS, end/minuteMS*minuteMS+minuteMS
	first, through := (lo+day-1)/day*day, hi/day*day
	w := summaryWindow{first: first, through: through}
	if lo < first {
		w.edges = append(w.edges, [2]int64{lo, minInt64(hi, first) - 1})
	}
	if through < hi && through >= first {
		w.edges = append(w.edges, [2]int64{through, hi - 1})
	}
	for _, edge := range w.edges {
		incomplete, err := s.hasArchivedMinutes(edge[0], edge[1], device)
		if err != nil {
			return w, err
		}
		if incomplete {
			return w, errPartialArchive
		}
	}
	return w, nil
}
