package monitor

import (
	"context"
	"database/sql"

	"traffic-monitor/internal/storage"
)

// 同一次查询的 SQL 和内存增量必须对应同一个刷盘时刻。
// 只复制与选区重叠的值，不保留指向可变缓冲的指针。
type trafficSnapshot struct {
	tx          *sql.Tx
	limits      storage.Limits
	entries     []aggregatedEntry
	routes      map[string]trafficRoute
	observed    []int64
	interrupted []int64
	local       string
	collecting  bool
	plan        *billingPlan
}

func (s *service) readTraffic(ctx context.Context, start, end int64, device []string) (*trafficSnapshot, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	return s.readTrafficLocked(ctx, start, end, device)
}

func (s *service) readTrafficLocked(ctx context.Context, start, end int64, device []string) (*trafficSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	// SQLite 的延迟事务在第一次读取时才固定 WAL 快照，必须在释放读锁之前读取。
	limits, err := storage.ReadLimitsContext(ctx, tx)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	q := &trafficSnapshot{tx: tx, limits: limits, local: localDeviceID(s.deviceID), collecting: s.currentMihomoSettings().URL != "", plan: s.plan}
	if s.includesLocalDevice(device) {
		// 覆盖率的设备分母与 observations 一样按整小时确定。
		// 控制器已停用时，也要保留查询小时内曾有本机采样的事实。
		firstHour := start / hourMS * hourMS
		for _, entry := range s.aggregateBuffer {
			if aggregateEntryOverlapsRange(*entry, max(start, limits.Day), end) {
				q.entries = append(q.entries, *entry)
			} else if entry.BucketStart >= firstHour && entry.BucketStart/hourMS <= end/hourMS {
				q.collecting = true
			}
		}
		for at, m := range s.meters {
			if (m.Gaps > 0 || m.Resets > 0) && at >= start/minuteMS*minuteMS && at <= end {
				q.interrupted = append(q.interrupted, at)
			}
		}
		for at := range s.observed {
			if at >= firstHour && at/hourMS <= end/hourMS {
				q.observed = append(q.observed, at)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		tx.Rollback()
		return nil, err
	}
	return q, nil
}

// 位图表示该分钟有采样。若采样跨过间断或计数器重置，仍展示原值，但不用于比较或预测。
func (q *trafficSnapshot) interruptions(ctx context.Context, start, until int64, device string) (map[string]bool, error) {
	affected := map[string]bool{}
	lo := start / minuteMS * minuteMS
	if device == "" || device == q.local {
		for _, at := range q.interrupted {
			if at >= lo && at < until {
				affected[q.local] = true
				break
			}
		}
	}
	rows, err := q.tx.QueryContext(ctx, "SELECT DISTINCT device_id FROM meter_minutes WHERE (gaps>0 OR resets>0) AND bucket_start>=? AND bucket_start<? AND (?='' OR device_id=?)", lo, until, device, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		affected[id] = true
	}
	return affected, rows.Err()
}

// 需要定位异常发生的分钟时，按校时后的落点合并同一快照里的持久化记录和待刷盘记录。
func (q *trafficSnapshot) walkInterruptions(ctx context.Context, start, end int64, id string, visit func(string, int64)) error {
	for _, at := range q.interrupted {
		visit(q.local, at)
	}
	rows, err := q.tx.QueryContext(ctx, `SELECT device_id,bucket_start FROM meter_minutes
 WHERE bucket_start>=? AND bucket_start<? AND (gaps>0 OR resets>0) AND (?='' OR device_id=?)`, start, end, id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var dev string
		var at int64
		if err := rows.Scan(&dev, &at); err != nil {
			return err
		}
		visit(dev, at)
	}
	return rows.Err()
}
