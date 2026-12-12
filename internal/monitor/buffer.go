package monitor

import (
	"context"
	"encoding/json"
	"time"

	"traffic-monitor/internal/storage"
)

type bucketKey struct {
	start                                                      int64
	source, host, destination, process, outbound, chains, rule string
}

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
	defer s.reads.invalidate(bucketStart / hourMS * hourMS)

	for _, log := range logs {
		chainsJSON, err := json.Marshal(sanitizeChains(log.Chains))
		if err != nil {
			return err
		}
		key := bucketKey{bucketStart, log.SourceIP, log.Host, log.DestinationIP, log.Process, log.Outbound, string(chainsJSON), defaultString(log.RuleGroup, unknownRuleGroup)}

		if entry, exists := s.aggregateBuffer[key]; exists {
			entry.Upload += log.Upload
			entry.Download += log.Download
			entry.Count++
		} else {
			s.aggregateBuffer[key] = &aggregatedEntry{
				DeviceID:      localDeviceID(s.deviceID),
				BucketStart:   bucketStart,
				BucketEnd:     bucketEnd,
				SourceIP:      log.SourceIP,
				Host:          log.Host,
				DestinationIP: log.DestinationIP,
				Process:       log.Process,
				Outbound:      log.Outbound,
				Chains:        key.chains,
				RuleGroup:     key.rule,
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
	var idle []int64
	for start := range s.observed {
		if shouldFlush(&aggregatedEntry{BucketStart: start, BucketEnd: start + minuteMS}) {
			idle = append(idle, start)
		}
	}
	if len(buffer) == 0 && len(idle) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	writer, err := storage.NewWriter(tx)
	if err != nil {
		return err
	}
	deviceID := localDeviceID(s.deviceID)
	version := s.syncVer
	for _, entry := range buffer {
		version++
		if err := writer.Add(storage.Row{Device: deviceID, Destination: entry.DestinationIP, Start: entry.BucketStart, Version: version, NeedsAck: s.uploadURL != "",
			Path:   storage.Path{Source: entry.SourceIP, Host: entry.Host, Process: entry.Process, Outbound: entry.Outbound, Chains: entry.Chains, Rule: defaultString(entry.RuleGroup, unknownRuleGroup)},
			Values: storage.Values{Upload: entry.Upload, Download: entry.Download, Count: entry.Count},
		}); err != nil {
			return err
		}
	}
	for _, start := range idle {
		if err := writer.Observe(deviceID, start); err != nil {
			return err
		}
		if s.uploadURL != "" {
			result, err := tx.Exec("INSERT OR IGNORE INTO idle_uploads VALUES(?,?,?)", deviceID, start, version+1)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			version += n
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.syncVer = version
	s.reads.invalidate(0)
	for _, start := range idle {
		delete(s.observed, start)
	}
	for key := range buffer {
		delete(s.aggregateBuffer, key)
	}
	return nil
}

// Call with trafficMu held so a read cannot count a bucket both in SQLite and in memory.
func (s *service) snapshotAggregateEntries(shouldFlush func(*aggregatedEntry) bool) map[bucketKey]aggregatedEntry {
	buffer := make(map[bucketKey]aggregatedEntry)
	for key, entry := range s.aggregateBuffer {
		if shouldFlush(entry) {
			buffer[key] = *entry
		}
	}
	return buffer
}
