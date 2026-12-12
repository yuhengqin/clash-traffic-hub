package monitor

import (
	"context"
	"log"
	"strconv"
	"time"

	"traffic-monitor/internal/storage"
)

func (s *service) maintainTraffic(now time.Time) {
	nowMS := now.UnixMilli()
	if now.Sub(s.lastSummaryBuild) >= summaryBuildInterval {
		var err error
		if s.summaryWake != nil {
			s.requestSummary()
		} else {
			s.trafficMu.Lock()
			err = storage.BackfillSummary(s.db, nowMS)
			s.trafficMu.Unlock()
		}
		if err != nil {
			log.Printf("build traffic summary: %v", err)
		} else {
			s.lastSummaryBuild = now
		}
	}

	if now.Sub(s.lastCleanup) >= time.Hour {
		if err := s.cleanupOldLogs(nowMS); err != nil {
			log.Printf("cleanup old logs: %v", err)
		} else {
			s.lastCleanup = now
		}
	}

	if now.Sub(s.lastCheckpoint) >= walCheckpointInterval {
		s.maintenanceMu.Lock()
		_, err := s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`)
		s.maintenanceMu.Unlock()
		if err != nil {
			log.Printf("wal checkpoint: %v", err)
		} else {
			s.lastCheckpoint = now
		}
	}
}

func (s *service) cleanupOldLogs(nowMS int64) error {
	s.maintenanceMu.Lock()
	defer s.maintenanceMu.Unlock()
	s.trafficMu.Lock()
	err := s.expireTraffic(nowMS)
	s.trafficMu.Unlock()
	if err != nil {
		return err
	}

	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		log.Printf("WAL checkpoint failed: %v", err)
	}

	// 定期执行VACUUM（每周一次）
	if time.Since(s.lastVacuum) >= 7*24*time.Hour {
		if _, err := s.db.Exec(`VACUUM`); err != nil {
			log.Printf("VACUUM failed: %v", err)
		} else {
			s.lastVacuum = time.Now()
		}
	}

	return nil
}

func (s *service) expireTraffic(nowMS int64) error {
	retentionMS := int64(s.currentRetentionDays()) * summaryBucketSize
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	summaryCutoff := nowMS - 4*retentionMS
	cutoff := nowMS - retentionMS
	deleteAggregates := `DELETE FROM traffic_aggregated WHERE bucket_end < ?`
	args := []any{cutoff}
	var deletedBefore int64
	if s.hubMode {
		// A retained rollup must remain rebuildable after an Agent sends an
		// older bucket. Expire its minutes and their time mapping as a full day.
		firstRetainedDay := (summaryCutoff - 1) / summaryBucketSize * summaryBucketSize
		deletedBefore = firstRetainedDay
		deleteAggregates = `DELETE FROM traffic_aggregated WHERE bucket_start < ?`
		args[0] = firstRetainedDay
		if _, err := tx.Exec(`DELETE FROM agent_minutes WHERE bucket_start < ?`, firstRetainedDay); err != nil {
			return err
		}
	} else if cutoff > minuteMS {
		// 结束时间恰好等于 cutoff 的分钟不会被删除。
		deletedBefore = (cutoff - 1) / minuteMS * minuteMS
	} else {
		deletedBefore = maxInt64(0, cutoff)
	}

	if s.uploadURL != "" {
		deleteAggregates += ` AND sync_ver <= COALESCE((
			SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ? || traffic_aggregated.device_id
		), 0)`
		args = append(args, storage.CursorPrefix)
	}
	res, err := tx.Exec(deleteAggregates, args...)
	if err != nil {
		return err
	}
	rowsAffected, _ := res.RowsAffected()
	if rowsAffected > 0 && deletedBefore > 0 {
		if _, err := tx.Exec(`
			INSERT INTO app_settings(key, value) VALUES ('aggregate_expired_before', ?)
			ON CONFLICT(key) DO UPDATE
			SET value = CAST(MAX(CAST(value AS INTEGER), CAST(excluded.value AS INTEGER)) AS TEXT)`,
			strconv.FormatInt(deletedBefore, 10)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM traffic_summary WHERE bucket_end < ?`, summaryCutoff); err != nil {
		return err
	}
	return tx.Commit()
}

// A single wakeup covers all committed gaps, including an interrupted upload.
func (s *service) requestSummary() {
	select {
	case s.summaryWake <- struct{}{}:
	default:
	}
}

func (s *service) runSummaryWorker(ctx context.Context) {
	s.requestSummary()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.summaryWake:
		}
		for ctx.Err() == nil {
			built, err := s.backfillNextDay(ctx)
			if err != nil && ctx.Err() == nil {
				log.Printf("补建日汇总失败，将在下次维护时重试：%v", err)
			}
			if !built {
				break
			}
		}
	}
}

// 每次重试都重新查找缺口并开启独立事务，不能沿用发生写冲突的读快照。
// 只对 SQLite 临时锁冲突重试，最多 6 次，退避时释放两把锁。
func (s *service) backfillNextDay(ctx context.Context) (bool, error) {
	const retries = 6
	for attempt := 0; ; attempt++ {
		s.maintenanceMu.Lock()
		s.trafficMu.Lock()
		built, err := storage.BackfillOneDay(ctx, s.db, s.currentTime().UnixMilli())
		s.trafficMu.Unlock()
		s.maintenanceMu.Unlock()
		if err == nil || attempt >= retries || !storage.IsBusyOrLocked(err) {
			return built, err
		}
		timer := time.NewTimer(25 * time.Millisecond << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-timer.C:
		}
	}
}
