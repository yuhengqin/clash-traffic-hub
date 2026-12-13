package monitor

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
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

	return s.addToAggregateBufferLocked(logs, nowMS)
}

func (s *service) addToAggregateBufferLocked(logs []trafficLog, nowMS int64) error {
	bucketStart := (nowMS / 60000) * 60000 // 1分钟桶
	bucketEnd := bucketStart + 60000
	defer s.reads.invalidate(bucketStart / hourMS * hourMS)

	if len(s.aggregateBuffer) == 0 && len(logs) > 0 {
		s.aggregateBuffer = make(map[bucketKey]*aggregatedEntry, len(logs))
	}
	var lastChains, lastProviders []string
	var chainsJSON string
	for _, log := range logs {
		chains := sanitizeChains(log.Chains)
		if !slices.Equal(chains, lastChains) || !slices.Equal(log.Providers, lastProviders) {
			var route any = chains
			if len(log.Providers) > 0 {
				route = trafficRoute{Nodes: chains, Providers: log.Providers}
			}
			raw, err := json.Marshal(route)
			if err != nil {
				return err
			}
			lastChains, lastProviders, chainsJSON = chains, log.Providers, string(raw)
		}
		key := bucketKey{bucketStart, log.SourceIP, log.Host, log.DestinationIP, log.Process, log.Outbound, chainsJSON, defaultString(log.RuleGroup, unknownRuleGroup)}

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

	// 整个事务持有 trafficMu，只需记下本次选中的键。提交前不修改缓冲。
	var keys []bucketKey
	earliest := int64(math.MaxInt64)
	for key, entry := range s.aggregateBuffer {
		if shouldFlush(entry) {
			if keys == nil {
				keys = make([]bucketKey, 0, len(s.aggregateBuffer))
			}
			keys = append(keys, key)
			earliest = min(earliest, entry.BucketStart)
		}
	}
	var idle []int64
	for start := range s.observed {
		if shouldFlush(&aggregatedEntry{BucketStart: start, BucketEnd: start + minuteMS}) {
			idle = append(idle, start)
			earliest = min(earliest, start)
		}
	}
	var meters []int64
	for start := range s.meters {
		if shouldFlush(&aggregatedEntry{BucketStart: start, BucketEnd: start + minuteMS}) {
			meters = append(meters, start)
			earliest = min(earliest, start)
		}
	}
	if len(keys) == 0 && len(idle) == 0 && len(meters) == 0 {
		return nil
	}
	// 按主机顺序写入，后续同一批主机再出现时也能顺序访问路径、分钟和汇总。
	slices.SortFunc(keys, func(a, b bucketKey) int { return cmp.Compare(a.host, b.host) })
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
	for _, key := range keys {
		entry := s.aggregateBuffer[key]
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
	for _, start := range meters {
		version++
		if err := storeMeter(tx, deviceID, start, 0, version, s.uploadURL != "", s.meters[start]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.syncVer = version
	for _, at := range meters {
		delete(s.meters, at)
	}
	s.reads.invalidate(earliest / hourMS * hourMS)
	for _, start := range idle {
		delete(s.observed, start)
	}
	if len(keys) == len(s.aggregateBuffer) {
		clear(s.aggregateBuffer)
	} else {
		for _, key := range keys {
			delete(s.aggregateBuffer, key)
		}
	}
	return nil
}
