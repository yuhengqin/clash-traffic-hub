package storage

import "database/sql"

// 表、回填和触发器随初始化事务一起提交。已有 v5 只需按 rollups 的主键顺序
// 扫描一次，保留账期拆分后的实际桶起点，不依赖可能已淘汰的分钟明细。
func initDeviceRollups(tx *sql.Tx) error {
	var ready bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master
 WHERE type='table' AND name='device_rollups')`).Scan(&ready); err != nil || ready {
		return err
	}
	_, err := tx.Exec(deviceRollupSchema)
	return err
}

const addDevicePath = `
    INSERT INTO device_rollups VALUES (NEW.grain,NEW.bucket_start,NEW.device_id,NEW.upload,NEW.download,NEW.count,1)
    ON CONFLICT DO UPDATE SET upload=upload+excluded.upload, download=download+excluded.download,
        count=count+excluded.count, path_count=path_count+1;
`

// 用路径数区分最后一条路径被删除和仍有一条零流量记录。
const removeDevicePath = `
    DELETE FROM device_rollups WHERE grain=OLD.grain AND bucket_start=OLD.bucket_start AND device_id=OLD.device_id
        AND path_count=1;
    UPDATE device_rollups SET upload=upload-OLD.upload, download=download-OLD.download,
        count=count-OLD.count, path_count=path_count-1
        WHERE grain=OLD.grain AND bucket_start=OLD.bucket_start AND device_id=OLD.device_id;
`

const deviceRollupSchema = `
CREATE TABLE device_rollups (
    grain INTEGER NOT NULL, bucket_start INTEGER NOT NULL, device_id TEXT NOT NULL,
    upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL, path_count INTEGER NOT NULL,
    PRIMARY KEY(grain,bucket_start,device_id)
) WITHOUT ROWID;
INSERT INTO device_rollups
    SELECT grain,bucket_start,device_id,SUM(upload),SUM(download),SUM(count),COUNT(*)
    FROM rollups GROUP BY grain,bucket_start,device_id;

CREATE TRIGGER rollups_insert AFTER INSERT ON rollups BEGIN` + addDevicePath + `END;
CREATE TRIGGER rollups_delete AFTER DELETE ON rollups BEGIN` + removeDevicePath + `END;
CREATE TRIGGER rollups_move AFTER UPDATE OF grain,bucket_start,device_id ON rollups
WHEN (OLD.grain,OLD.bucket_start,OLD.device_id) <> (NEW.grain,NEW.bucket_start,NEW.device_id)
BEGIN` + removeDevicePath + addDevicePath + `END;
CREATE TRIGGER rollups_update AFTER UPDATE OF upload,download,count ON rollups
WHEN (OLD.grain,OLD.bucket_start,OLD.device_id) = (NEW.grain,NEW.bucket_start,NEW.device_id)
BEGIN
    UPDATE device_rollups SET upload=upload-OLD.upload+NEW.upload, download=download-OLD.download+NEW.download,
        count=count-OLD.count+NEW.count
        WHERE grain=OLD.grain AND bucket_start=OLD.bucket_start AND device_id=OLD.device_id;
END;`
