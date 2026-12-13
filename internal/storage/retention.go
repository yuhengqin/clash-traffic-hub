package storage

import "database/sql"

// 即使把保留时间调长，也不能把已淘汰的区间重新当成完整明细。
func (l Limits) Advance(now int64, minutes, hours, days int) Limits {
	return Limits{
		max(l.Minute, (now-int64(minutes)*Day)/Hour*Hour),
		max(l.Hour, (now-int64(hours)*Day)/Day*Day),
		max(l.Day, (now-int64(days)*Day)/Day*Day),
	}
}

func Retire(tx *sql.Tx, device, epoch string, start int64) error {
	_, err := tx.Exec(`INSERT INTO retired VALUES(?,?,?,?)
 ON CONFLICT DO UPDATE SET mask=mask|excluded.mask`, device, epoch, start/Hour, 1<<(start/Minute%60))
	return err
}

func Expire(tx *sql.Tx, l Limits, protect bool) error {
	// 断网或暂时没有配置 Hub 地址时，曾进入发送队列的分钟仍需有效确认。
	const confirmed = `sync_ver <= COALESCE((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key=? || device_id),0)`
	if _, err := tx.Exec("DELETE FROM minutes WHERE bucket_start<? AND ((NOT ? AND needs_ack=0) OR "+confirmed+")", l.Minute, protect, CursorPrefix); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM meter_minutes WHERE bucket_start<? AND ((NOT ? AND needs_ack=0) OR "+confirmed+")", l.Day, protect, CursorPrefix); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM idle_uploads WHERE bucket_start<? AND "+confirmed, l.Minute, CursorPrefix); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM rollups WHERE grain=3600000 AND bucket_start<?", l.Hour); err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM rollups WHERE grain=86400000 AND bucket_start<?",
		"DELETE FROM observations WHERE hour<?",
		"DELETE FROM billing_cuts WHERE day<?",
		"DELETE FROM period_edges WHERE day<?",
		`INSERT INTO retired SELECT device_id,epoch,agent_bucket_start/3600000,
   SUM(1<<((agent_bucket_start/60000)%60)) FROM agent_minutes WHERE bucket_start<?
   GROUP BY device_id,epoch,agent_bucket_start/3600000
   ON CONFLICT DO UPDATE SET mask=mask|excluded.mask`,
		"DELETE FROM receipts WHERE minute_id IN (SELECT id FROM agent_minutes WHERE bucket_start<?)",
		"DELETE FROM agent_minutes WHERE bucket_start<?",
	} {
		if _, err := tx.Exec(q, l.Day); err != nil {
			return err
		}
	}
	_, err := tx.Exec("UPDATE retention SET minute_start=?,hour_start=?,day_start=?", l.Minute, l.Hour, l.Day)
	return err
}

func PruneDictionary(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM paths WHERE id NOT IN (SELECT path_id FROM minutes UNION SELECT path_id FROM rollups);
 DELETE FROM labels WHERE id NOT IN (SELECT destination FROM minutes UNION SELECT source FROM paths
 UNION SELECT host FROM paths UNION SELECT process FROM paths UNION SELECT outbound FROM paths
 UNION SELECT chains FROM paths UNION SELECT rule FROM paths)`)
	return err
}
