package storage

import (
	"context"
	"database/sql"
)

// An individual day can be complete even while an older day for another
// device is still awaiting rollup. The daily total is the coverage marker.
const UncoveredSummaryDay = `NOT EXISTS (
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

func BackfillSummary(db *sql.DB, beforeMS int64) error {
	end := beforeMS / summaryBucketSize * summaryBucketSize
	if end <= 0 {
		return nil
	}
	firstDay, err := SummaryScanStart(db, 0, end-1, "")
	if err != nil || !firstDay.Valid {
		return err
	}
	_, err = db.Exec(writeDailySummaries+
		`bucket_start >= ? AND bucket_start < ? AND `+UncoveredSummaryDay+groupDailySummaries+
		` ON CONFLICT(device_id, bucket_start, bucket_end, dimension, label, secondary_label)
		   DO UPDATE SET upload = excluded.upload, download = excluded.download, count = excluded.count`, firstDay.Int64, end)
	return err
}

func RebuildSummaryDays(ctx context.Context, tx *sql.Tx, deviceID string, days map[int64]struct{}) error {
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

// Each recursive step seeks to the next device or the next day with traffic
// using the device/bucket index. Already summarized minutes are never scanned
// to find where detail fallback needs to start.
const uncoveredDays = `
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
	SELECT d.device_id, d.day_start FROM aggregate_days AS d
	WHERE d.day_start IS NOT NULL AND NOT EXISTS (
		SELECT 1 FROM traffic_summary AS covered
		WHERE covered.device_id = d.device_id AND covered.bucket_start = d.day_start
		  AND covered.bucket_end = d.day_start + 86400000
		  AND covered.dimension = 'total' AND covered.label = 'total' AND covered.secondary_label = ''
	)
`

func SummaryScanStart(db *sql.DB, start, end int64, device string) (sql.NullInt64, error) {
	var firstDay sql.NullInt64
	// Include the bucket overlapping start, even if it began on the previous day.
	from := max(int64(0), start-minuteMS+1)
	err := db.QueryRow("SELECT MIN(day_start) FROM ("+uncoveredDays+")",
		sql.Named("device", device), sql.Named("from", from), sql.Named("through", end)).Scan(&firstDay)
	return firstDay, err
}

// BackfillOneDay uses the same coverage marker as the read path, so pending
// work survives shutdown without a separate queue or progress cursor.
func BackfillOneDay(ctx context.Context, db *sql.DB, beforeMS int64) (bool, error) {
	end := beforeMS / summaryBucketSize * summaryBucketSize
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var device string
	var day int64
	err = tx.QueryRowContext(ctx, uncoveredDays+" ORDER BY day_start, device_id LIMIT 1",
		sql.Named("device", ""), sql.Named("from", 0), sql.Named("through", end-1)).Scan(&device, &day)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := RebuildSummaryDays(ctx, tx, device, map[int64]struct{}{day: {}}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
