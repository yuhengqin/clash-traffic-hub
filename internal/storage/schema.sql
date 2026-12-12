CREATE TABLE app_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);

CREATE TABLE auto_switch_group_targets (
    group_name TEXT PRIMARY KEY,
    target_proxy TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE auto_switch_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    triggered_at INTEGER NOT NULL,
    host TEXT NOT NULL,
    total_bytes INTEGER NOT NULL,
    window_start INTEGER NOT NULL,
    window_end INTEGER NOT NULL,
    results_json TEXT NOT NULL DEFAULT '[]',
    error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE auto_restore_sessions (
    group_name TEXT PRIMARY KEY,
    original_proxy TEXT NOT NULL,
    current_proxy TEXT NOT NULL,
    last_triggered_at INTEGER NOT NULL,
    last_triggered_host TEXT NOT NULL DEFAULT '',
    last_triggered_bytes INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_auto_switch_events_triggered_at ON auto_switch_events(triggered_at DESC);

INSERT INTO app_settings(key, value) VALUES
    ('hub_instance_id', lower(hex(randomblob(16)))),
    ('upload_epoch', lower(hex(randomblob(16))));

CREATE TABLE devices (
    device_id TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    last_upload_at INTEGER NOT NULL DEFAULT 0,
    last_clock_offset_ms INTEGER NOT NULL DEFAULT 0,
    last_bucket_end INTEGER NOT NULL DEFAULT 0,
    heartbeat_ms INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE agent_minutes (
    id INTEGER PRIMARY KEY,
    device_id TEXT NOT NULL,
    epoch TEXT NOT NULL,
    agent_bucket_start INTEGER NOT NULL,
    bucket_start INTEGER NOT NULL,
    UNIQUE(device_id, epoch, agent_bucket_start)
);
CREATE INDEX idx_agent_minutes_start ON agent_minutes(bucket_start);

CREATE TABLE traffic_aggregated (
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
    -- 本机分钟用 0，远端分钟引用 agent_minutes.id。
    agent_minute_id INTEGER NOT NULL DEFAULT 0,
    sync_ver INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, agent_minute_id)
);

CREATE TABLE traffic_summary (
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

CREATE INDEX idx_traffic_aggregated_bucket ON traffic_aggregated(bucket_start, bucket_end);
CREATE INDEX idx_traffic_aggregated_device_bucket ON traffic_aggregated(device_id, bucket_start, bucket_end);
CREATE INDEX idx_traffic_aggregated_sync_ver ON traffic_aggregated(device_id, sync_ver);
CREATE INDEX idx_traffic_aggregated_source_ip ON traffic_aggregated(source_ip);
CREATE INDEX idx_traffic_aggregated_host ON traffic_aggregated(host);
CREATE INDEX idx_traffic_aggregated_process ON traffic_aggregated(process);
CREATE INDEX idx_traffic_aggregated_outbound ON traffic_aggregated(outbound);
CREATE INDEX idx_traffic_aggregated_rule_group ON traffic_aggregated(rule_group);

CREATE INDEX idx_traffic_summary_bucket ON traffic_summary(bucket_start, bucket_end);
CREATE INDEX idx_traffic_summary_device_bucket ON traffic_summary(device_id, bucket_start, bucket_end);
CREATE INDEX idx_traffic_summary_dimension_label ON traffic_summary(dimension, label, bucket_start, bucket_end);
CREATE INDEX idx_traffic_summary_secondary_label ON traffic_summary(dimension, secondary_label, bucket_start, bucket_end);

PRAGMA user_version = 4;
