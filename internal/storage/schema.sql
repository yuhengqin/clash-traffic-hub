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

-- 字符串只保存一次。多个目的地址可共享相同的统计路径。
CREATE TABLE labels (id INTEGER PRIMARY KEY, value TEXT NOT NULL UNIQUE);
CREATE TABLE paths (
    id INTEGER PRIMARY KEY,
    source INTEGER NOT NULL, host INTEGER NOT NULL, process INTEGER NOT NULL,
    outbound INTEGER NOT NULL, chains INTEGER NOT NULL, rule INTEGER NOT NULL,
    UNIQUE(source,host,process,outbound,chains,rule)
);
CREATE VIEW attributes AS
    SELECT p.id AS path_id,s.value AS source_ip,h.value AS host,a.value AS process,
           o.value AS outbound,c.value AS chains,r.value AS rule_group
    FROM paths p JOIN labels s ON s.id=p.source JOIN labels h ON h.id=p.host
    JOIN labels a ON a.id=p.process JOIN labels o ON o.id=p.outbound
    JOIN labels c ON c.id=p.chains JOIN labels r ON r.id=p.rule;

CREATE TABLE minutes (
    bucket_start INTEGER NOT NULL, device_id TEXT NOT NULL,
    path_id INTEGER NOT NULL, destination INTEGER NOT NULL, agent_minute_id INTEGER NOT NULL,
    upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL,
    sync_ver INTEGER NOT NULL, needs_ack INTEGER NOT NULL,
    PRIMARY KEY(bucket_start,device_id,path_id,destination,agent_minute_id)
) WITHOUT ROWID;
CREATE UNIQUE INDEX pending_upload ON minutes(device_id,sync_ver) WHERE sync_ver>0;
CREATE VIEW traffic_aggregated AS
    SELECT m.bucket_start,m.bucket_start+60000 AS bucket_end,m.device_id,m.agent_minute_id,
           a.*,d.value AS destination_ip,m.upload,m.download,m.count,m.sync_ver
    FROM minutes m JOIN attributes a USING(path_id) JOIN labels d ON d.id=m.destination;

-- 小时和日按相同路径累计。跨重置时刻的桶拆为两段，保留账期边界。
CREATE TABLE rollups (
    grain INTEGER NOT NULL, bucket_start INTEGER NOT NULL, device_id TEXT NOT NULL,
    path_id INTEGER NOT NULL, upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL,
    PRIMARY KEY(grain,bucket_start,device_id,path_id)
) WITHOUT ROWID;
CREATE TABLE billing_cuts (day INTEGER PRIMARY KEY, cut INTEGER NOT NULL);
CREATE TABLE retention (
    id INTEGER PRIMARY KEY CHECK(id=1), minute_start INTEGER NOT NULL,
    hour_start INTEGER NOT NULL, day_start INTEGER NOT NULL
);
INSERT INTO retention VALUES(1,0,0,0);

-- 仅用于累计值去重，不保留可查询的目的地址或路径。
CREATE TABLE receipts (
    minute_id INTEGER NOT NULL, fingerprint BLOB NOT NULL,
    upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL,
    PRIMARY KEY(minute_id,fingerprint)
) WITHOUT ROWID;
-- 超期原始分钟只留位图，避免时钟变更将已删除数据带回当前账期。
CREATE TABLE retired (
    device_id TEXT NOT NULL, epoch TEXT NOT NULL, hour INTEGER NOT NULL, mask INTEGER NOT NULL,
    PRIMARY KEY(device_id,epoch,hour)
) WITHOUT ROWID;
-- 每位代表该设备在该分钟有有效采样，不含流量数值。
CREATE TABLE observations (
    hour INTEGER NOT NULL, device_id TEXT NOT NULL, mask INTEGER NOT NULL,
    PRIMARY KEY(hour,device_id)
) WITHOUT ROWID;
CREATE TABLE idle_uploads (
    device_id TEXT NOT NULL, bucket_start INTEGER NOT NULL, sync_ver INTEGER NOT NULL,
    PRIMARY KEY(device_id,bucket_start), UNIQUE(device_id,sync_ver)
) WITHOUT ROWID;
PRAGMA user_version = 5;
