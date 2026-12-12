package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"traffic-monitor/internal/storage"
)

type aggregatedEntry struct {
	DeviceID      string
	BucketStart   int64
	BucketEnd     int64
	SourceIP      string
	Host          string
	DestinationIP string
	Process       string
	Outbound      string
	Chains        string
	RuleGroup     string
	Upload        int64
	Download      int64
	Count         int64
}

func (s *service) addToAggregateBuffer(logs []trafficLog, nowMS int64) error {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	bucketStart := (nowMS / 60000) * 60000 // 1分钟桶
	bucketEnd := bucketStart + 60000

	for _, log := range logs {
		key := fmt.Sprintf("%d-%s-%s-%s-%s-%s-%s", bucketStart, log.SourceIP, log.Host, log.DestinationIP, log.Process, log.Outbound, strings.Join(log.Chains, ","))

		if entry, exists := s.aggregateBuffer[key]; exists {
			entry.Upload += log.Upload
			entry.Download += log.Download
			entry.Count++
		} else {
			chainsJSON, err := json.Marshal(sanitizeChains(log.Chains))
			if err != nil {
				return err
			}
			s.aggregateBuffer[key] = &aggregatedEntry{
				DeviceID:      localDeviceID(s.deviceID),
				BucketStart:   bucketStart,
				BucketEnd:     bucketEnd,
				SourceIP:      log.SourceIP,
				Host:          log.Host,
				DestinationIP: log.DestinationIP,
				Process:       log.Process,
				Outbound:      log.Outbound,
				Chains:        string(chainsJSON),
				RuleGroup:     log.RuleGroup,
				Upload:        log.Upload,
				Download:      log.Download,
				Count:         1,
			}
		}
	}

	return nil
}

func (s *service) flushCompletedAggregateBuckets(nowMS int64) error {
	currentBucketStart := (nowMS / int64(aggregateFlushInterval/time.Millisecond)) * int64(aggregateFlushInterval/time.Millisecond)
	return s.flushAggregateEntries(func(entry *aggregatedEntry) bool {
		return entry.BucketEnd <= currentBucketStart
	})
}

func (s *service) flushAggregateBuffer() error {
	return s.flushAggregateEntries(func(*aggregatedEntry) bool {
		return true
	})
}

func (s *service) flushAggregateEntries(shouldFlush func(*aggregatedEntry) bool) error {
	return s.flushAggregateEntriesContext(context.Background(), shouldFlush)
}

func (s *service) flushAggregateEntriesContext(ctx context.Context, shouldFlush func(*aggregatedEntry) bool) error {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	buffer := s.snapshotAggregateEntries(shouldFlush)
	if len(buffer) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO traffic_aggregated
		(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		 chains, rule_group, upload, download, count, sync_ver, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
		DO UPDATE SET
			upload = traffic_aggregated.upload + excluded.upload,
			download = traffic_aggregated.download + excluded.download,
			count = traffic_aggregated.count + excluded.count,
			sync_ver = excluded.sync_ver,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	deviceID := localDeviceID(s.deviceID)
	nowMS := s.currentTime().UnixMilli()
	todayStart := nowMS / summaryBucketSize * summaryBucketSize
	days := make(map[int64]struct{})
	version := s.syncVer
	for _, entry := range buffer {
		version++
		if _, err := stmt.ExecContext(ctx, deviceID,
			entry.BucketStart, entry.BucketEnd, entry.SourceIP, entry.Host, entry.DestinationIP,
			entry.Process, entry.Outbound, entry.Chains, defaultString(entry.RuleGroup, unknownRuleGroup),
			entry.Upload, entry.Download, entry.Count, version, nowMS,
		); err != nil {
			return err
		}
		if day := entry.BucketStart / summaryBucketSize * summaryBucketSize; day < todayStart {
			days[day] = struct{}{}
		}
	}

	if err := storage.RebuildSummaryDays(ctx, tx, deviceID, days); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.syncVer = version
	for key := range buffer {
		delete(s.aggregateBuffer, key)
	}
	return nil
}

// Call with trafficMu held so a read cannot count a bucket both in SQLite and in memory.
func (s *service) snapshotAggregateEntries(shouldFlush func(*aggregatedEntry) bool) map[string]aggregatedEntry {
	buffer := make(map[string]aggregatedEntry)
	for key, entry := range s.aggregateBuffer {
		if shouldFlush(entry) {
			buffer[key] = *entry
		}
	}
	return buffer
}
