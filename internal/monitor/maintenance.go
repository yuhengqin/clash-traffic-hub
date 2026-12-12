package monitor

import (
	"context"
	"log"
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
		if _, err := s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
			log.Printf("wal checkpoint: %v", err)
		} else {
			s.lastCheckpoint = now
		}
	}
}

func (s *service) cleanupOldLogs(nowMS int64) error {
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
	if _, err := tx.Exec(`DELETE FROM traffic_logs`); err != nil {
		return err
	}

	summaryCutoff := nowMS - 4*retentionMS
	deleteAggregates := `DELETE FROM traffic_aggregated WHERE bucket_end < ?`
	args := []any{nowMS - retentionMS}
	if s.hubMode {
		// A retained rollup must remain rebuildable after an Agent sends an
		// older bucket. Expire its minutes and their time mapping as a full day.
		firstRetainedDay := (summaryCutoff - 1) / summaryBucketSize * summaryBucketSize
		deleteAggregates = `DELETE FROM traffic_aggregated WHERE bucket_start < ?`
		args[0] = firstRetainedDay
		if _, err := tx.Exec(`DELETE FROM agent_bucket_times WHERE bucket_start < ?`, firstRetainedDay); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM agent_epoch_minutes WHERE bucket_start < ?`, firstRetainedDay); err != nil {
			return err
		}
	}

	if s.uploadURL != "" {
		deleteAggregates += ` AND sync_ver <= COALESCE((
			SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ? || traffic_aggregated.device_id
		), 0)`
		args = append(args, uploadCursorKey+":")
	}
	if _, err := tx.Exec(deleteAggregates, args...); err != nil {
		return err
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
			// Let reads and other uploads proceed between days.
			s.trafficMu.Lock()
			built, err := storage.BackfillOneDay(ctx, s.db, s.currentTime().UnixMilli())
			s.trafficMu.Unlock()
			if err != nil && ctx.Err() == nil {
				log.Printf("补建日汇总失败，将在下次维护时重试：%v", err)
			}
			if !built {
				break
			}
		}
	}
}
