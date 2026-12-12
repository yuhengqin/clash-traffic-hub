package storage

// 明细与对账分开保留。对账不保存主机、进程或 IP，Hub 的原始分钟 ID
// 也是累计上限的标识，随日汇总同时淘汰。已有库不从残存的连接反推总量。
const meterSchema = `CREATE TABLE IF NOT EXISTS meter_minutes (
 bucket_start INTEGER NOT NULL,device_id TEXT NOT NULL,origin INTEGER NOT NULL,
 sync_ver INTEGER NOT NULL, needs_ack INTEGER NOT NULL,
 controller_up INTEGER NOT NULL, controller_down INTEGER NOT NULL,
 linked_up INTEGER NOT NULL, linked_down INTEGER NOT NULL,
 direct_up INTEGER NOT NULL, direct_down INTEGER NOT NULL,
 unknown_up INTEGER NOT NULL, unknown_down INTEGER NOT NULL,
 filtered_up INTEGER NOT NULL, filtered_down INTEGER NOT NULL,
 samples INTEGER NOT NULL,resets INTEGER NOT NULL,gaps INTEGER NOT NULL,
 PRIMARY KEY(bucket_start,device_id,origin)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS meter_interruptions ON meter_minutes(bucket_start,device_id) WHERE gaps>0 OR resets>0;
CREATE INDEX IF NOT EXISTS meter_devices ON meter_minutes(device_id,bucket_start);
CREATE UNIQUE INDEX IF NOT EXISTS pending_meters ON meter_minutes(device_id,sync_ver) WHERE sync_ver>0;`
