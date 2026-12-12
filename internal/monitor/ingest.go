package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strings"

	"traffic-monitor/internal/storage"
)

func (s *service) handleIngestBuckets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var payload ingestPayload
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	if err := decoder.Decode(&payload); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
		return
	}
	if payload.DeviceID == "" || payload.DeviceID == "all" || normalizeDeviceID(payload.DeviceID) != payload.DeviceID {
		writeError(w, http.StatusBadRequest, errors.New("invalid deviceId"))
		return
	}
	for _, b := range payload.Buckets {
		if b.BucketStart <= 0 || b.BucketStart > math.MaxInt64-summaryBucketSize ||
			b.BucketEnd != b.BucketStart+minuteMS || b.Upload < 0 || b.Download < 0 || b.Count < 0 ||
			b.AgentBucketStart < 0 || (b.AgentBucketStart != 0 && b.AgentBucketStart%minuteMS != b.BucketStart%minuteMS) {
			writeError(w, http.StatusBadRequest, errors.New("invalid traffic bucket"))
			return
		}
	}

	nowMS := s.currentTime().UnixMilli()
	if err := s.ingestBuckets(r.Context(), payload, nowMS); err != nil {
		log.Printf("ingest buckets for %s: %v", payload.DeviceID, err)
		writeError(w, http.StatusInternalServerError, errors.New("could not save traffic buckets"))
		return
	}
	writeJSON(w, http.StatusOK, ingestResult{OK: true, Accepted: len(payload.Buckets), ServerTimeMS: nowMS})
}

func (s *service) ingestBuckets(ctx context.Context, payload ingestPayload, nowMS int64) error {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	todayStart := nowMS / summaryBucketSize * summaryBucketSize
	days := make(map[int64]struct{})
	var lastBucketEnd, lastUploadAt int64
	if len(payload.Buckets) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO traffic_aggregated
			(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
			 chains, rule_group, upload, download, count, sync_ver, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
			ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
			DO UPDATE SET upload = MAX(traffic_aggregated.upload, excluded.upload),
			              download = MAX(traffic_aggregated.download, excluded.download),
			              count = MAX(traffic_aggregated.count, excluded.count),
			              rule_group = CASE WHEN excluded.rule_group <> 'unknown' THEN excluded.rule_group
			                                ELSE traffic_aggregated.rule_group END,
			              updated_at = excluded.updated_at
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		bucketStarts := make(map[int64]int64)
		for _, b := range payload.Buckets {
			lastBucketEnd = maxInt64(lastBucketEnd, b.BucketEnd)
			if b.AgentBucketStart > 0 {
				start, found := bucketStarts[b.AgentBucketStart]
				if !found {
					// Preserve the first placement of this Agent minute if a response
					// is lost and the next clock measurement changes its shift.
					err := tx.QueryRowContext(ctx, `
						INSERT INTO agent_bucket_times (device_id, agent_bucket_start, bucket_start)
						VALUES (?, ?, ?)
						ON CONFLICT(device_id, agent_bucket_start) DO UPDATE SET bucket_start = agent_bucket_times.bucket_start
						RETURNING bucket_start
					`, payload.DeviceID, b.AgentBucketStart, b.BucketStart).Scan(&start)
					if err != nil {
						return err
					}
					bucketStarts[b.AgentBucketStart] = start
				}
				b.BucketStart, b.BucketEnd = start, start+minuteMS
			}
			chains := defaultString(strings.TrimSpace(b.Chains), "[]")
			ruleGroup := defaultString(strings.TrimSpace(b.RuleGroup), unknownRuleGroup)
			if _, err := stmt.ExecContext(ctx, payload.DeviceID, b.BucketStart, b.BucketEnd, b.SourceIP,
				b.Host, b.DestinationIP, b.Process, b.Outbound, chains, ruleGroup, b.Upload, b.Download, b.Count, nowMS); err != nil {
				return err
			}
			if day := b.BucketStart / summaryBucketSize * summaryBucketSize; day < todayStart {
				days[day] = struct{}{}
			}
		}
		lastUploadAt = nowMS
	}

	displayName := defaultString(strings.TrimSpace(payload.DisplayName), payload.DeviceID)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO devices (device_id, display_name, last_seen_at, last_upload_at, last_clock_offset_ms, last_bucket_end)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET display_name = excluded.display_name, last_seen_at = excluded.last_seen_at,
			last_upload_at = CASE WHEN excluded.last_upload_at <> 0 THEN excluded.last_upload_at ELSE devices.last_upload_at END,
			last_clock_offset_ms = excluded.last_clock_offset_ms,
			last_bucket_end = MAX(devices.last_bucket_end, excluded.last_bucket_end)
	`, payload.DeviceID, displayName, nowMS, lastUploadAt, payload.ClockOffsetMS, lastBucketEnd); err != nil {
		return err
	}
	if err := storage.RebuildSummaryDays(ctx, tx, payload.DeviceID, days); err != nil {
		return err
	}
	return tx.Commit()
}
