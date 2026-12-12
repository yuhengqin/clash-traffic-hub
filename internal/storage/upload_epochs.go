package storage

import (
	"context"
	"database/sql"
)

// 每个恢复边界只写一行。上界以内的历史版本继续用采集时的代次，超过全部
// 上界的版本使用当前代次。即使本地明细已过期，重启后也不能复用旧版本号。
const epochSchema = `CREATE TABLE IF NOT EXISTS upload_epochs(
 device_id TEXT NOT NULL, through_ver INTEGER NOT NULL, last_minute INTEGER NOT NULL, epoch TEXT NOT NULL,
 PRIMARY KEY(device_id,through_ver)
) WITHOUT ROWID;`

// FreezeUploads 仅在离线恢复副本时调用。汇总中 sync_ver=0 的行来自其他设备，不能代传。
func FreezeUploads(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, epochSchema); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `WITH local_rows AS (
    SELECT device_id,sync_ver,bucket_start FROM minutes WHERE sync_ver>0
    UNION ALL SELECT device_id,sync_ver,bucket_start FROM meter_minutes WHERE sync_ver>0
    UNION ALL SELECT device_id,sync_ver,bucket_start FROM idle_uploads WHERE sync_ver>0
  ), latest AS (
    SELECT device_id,MAX(sync_ver) AS ver,MAX(bucket_start) AS last_minute
    FROM local_rows GROUP BY device_id
  )
  INSERT INTO upload_epochs(device_id,through_ver,last_minute,epoch)
  SELECT device_id,ver,last_minute,(SELECT value FROM app_settings WHERE key='upload_epoch')
  FROM latest WHERE ver>COALESCE((SELECT MAX(through_ver) FROM upload_epochs u WHERE u.device_id=latest.device_id),0)`)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE app_settings SET value=lower(hex(randomblob(16))) WHERE key='upload_epoch'")
	return err
}
