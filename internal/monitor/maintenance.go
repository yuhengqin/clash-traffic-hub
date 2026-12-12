package monitor

import (
	"context"
	"log"
	"time"

	"traffic-monitor/internal/storage"
)

func (s *service) maintainTraffic(now time.Time) {
	// 备份期间推迟清理与检查点，采集协程不能等慢盘复制完成。
	if !s.maintenanceMu.TryLock() {
		return
	}
	defer s.maintenanceMu.Unlock()
	nowMS := now.UnixMilli()
	if now.Sub(s.lastCleanup) >= time.Hour {
		if err := s.cleanupOldLogsLocked(nowMS); err != nil {
			log.Printf("cleanup old logs: %v", err)
		} else {
			s.lastCleanup = now
		}
	}

	if now.Sub(s.lastCheckpoint) >= walCheckpointInterval {
		_, err := s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`)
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
	return s.cleanupOldLogsLocked(nowMS)
}

func (s *service) cleanupOldLogsLocked(nowMS int64) error {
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
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := storage.ReadLimits(tx)
	if err != nil {
		return err
	}
	m, h, d := s.retentionPolicy()
	l := old.Advance(nowMS, m, h, d)
	if err = s.prepareCuts(tx, s.plan, old, nowMS); err != nil {
		return err
	}
	book, err := loadSubscriptions(context.Background(), tx)
	if err != nil {
		return err
	}
	if err = s.prepareSubscriptionCuts(tx, book, old, nowMS); err != nil {
		return err
	}
	if err = storage.Expire(tx, l, s.uploadURL != ""); err != nil {
		return err
	}
	if l.Day != old.Day || time.Since(s.lastVacuum) >= 7*24*time.Hour {
		if err = storage.PruneDictionary(tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.reads.invalidate(0)
	return nil
}
