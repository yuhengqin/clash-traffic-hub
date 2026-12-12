package storage

import (
	"database/sql"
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
