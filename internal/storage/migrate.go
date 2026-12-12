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

	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS agent_bucket_times (
			device_id TEXT NOT NULL,
			agent_bucket_start INTEGER NOT NULL,
			bucket_start INTEGER NOT NULL,
			PRIMARY KEY (device_id, agent_bucket_start)
		);
		CREATE INDEX IF NOT EXISTS idx_agent_bucket_times_start ON agent_bucket_times(bucket_start);
        CREATE TABLE IF NOT EXISTS agent_epoch_minutes (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            device_id TEXT NOT NULL,
            epoch TEXT NOT NULL,
            agent_bucket_start INTEGER NOT NULL,
            bucket_start INTEGER NOT NULL,
            UNIQUE(device_id, epoch, agent_bucket_start)
        );
        CREATE INDEX IF NOT EXISTS idx_agent_epoch_minutes_start ON agent_epoch_minutes(bucket_start);
		INSERT OR IGNORE INTO app_settings(key, value) VALUES ('hub_instance_id', lower(hex(randomblob(16))));
	`); err != nil {
		return err
	}
	// 升级前的未偏移映射可能已经以零键写入旧合并落点。
	// 新建映射显式声明会避开该零键，不改写已有分钟或猜测其来源。
	var hasSplit bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('agent_bucket_times') WHERE name='split_unshifted')").Scan(&hasSplit); err != nil {
		return err
	}
	if !hasSplit {
		if _, err := tx.Exec("ALTER TABLE agent_bucket_times ADD COLUMN split_unshifted INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if version < 3 {
		// v2 的多对一映射已失去逐行来源。只有这类旧分钟沿用合并语义，避免回放时复制历史行。
		var hasMerged bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('agent_bucket_times') WHERE name='legacy_merged')").Scan(&hasMerged); err != nil {
			return err
		}
		if !hasMerged {
			if _, err := tx.Exec(`
					ALTER TABLE agent_bucket_times ADD COLUMN legacy_merged INTEGER NOT NULL DEFAULT 0;
					UPDATE agent_bucket_times SET legacy_merged = 1
					WHERE (device_id, bucket_start) IN (
						SELECT device_id, bucket_start FROM agent_bucket_times
						GROUP BY device_id, bucket_start HAVING COUNT(*) > 1
					)`); err != nil {
				return err
			}
		}
		// 未偏移的分钟与本机记录使用相同的标识 0。
		source := `
			SELECT id, bucket_start, bucket_end, ?, source_ip, host, destination_ip, process,
				outbound, chains, rule_group, upload, download, count, 0, id, bucket_end
			FROM traffic_aggregated`
		args := []any{deviceID}
		if aggregatesHaveDevice {
			source = `
				SELECT a.id, a.bucket_start, a.bucket_end, a.device_id, a.source_ip, a.host,
					a.destination_ip, a.process, a.outbound, a.chains, a.rule_group, a.upload, a.download, a.count,
					COALESCE(NULLIF(t.agent_bucket_start, a.bucket_start), 0), a.sync_ver, a.updated_at
				FROM traffic_aggregated a
				LEFT JOIN agent_bucket_times t ON t.device_id = a.device_id
					AND t.bucket_start = a.bucket_start AND t.legacy_merged = 0`
			args = nil
		}
		if _, err := tx.Exec(`
			CREATE TABLE traffic_aggregated_v3 (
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
				agent_minute INTEGER NOT NULL DEFAULT 0,
				sync_ver INTEGER NOT NULL DEFAULT 0,
				updated_at INTEGER NOT NULL DEFAULT 0,
				UNIQUE(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, agent_minute)
			);
			INSERT INTO traffic_aggregated_v3
			(id,bucket_start,bucket_end,device_id,source_ip,host,destination_ip,process,outbound,chains,
			rule_group,upload,download,count,agent_minute,sync_ver,updated_at) `+source+`;
			DROP TABLE traffic_aggregated;
			ALTER TABLE traffic_aggregated_v3 RENAME TO traffic_aggregated;
		`, args...); err != nil {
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

		INSERT INTO devices (device_id, display_name) VALUES (?, ?) ON CONFLICT(device_id) DO NOTHING;
	`, deviceID, deviceID); err != nil {
		return err
	}
	if version < 3 {
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO devices(device_id, display_name)
			SELECT device_id, device_id FROM traffic_aggregated
			UNION SELECT device_id, device_id FROM traffic_summary`); err != nil {
			return err
		}
		var hasInterval bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('devices') WHERE name='heartbeat_ms')").Scan(&hasInterval); err != nil {
			return err
		}
		if !hasInterval {
			if _, err := tx.Exec("ALTER TABLE devices ADD COLUMN heartbeat_ms INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("PRAGMA user_version = 3"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
