package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func (s *service) handleIngestBuckets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var payload replication.Batch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	if err := decoder.Decode(&payload); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
		return
	}
	if err := payload.Validate(localDeviceID(s.deviceID)); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	id, err := hubInstance(r.Context(), s.db)
	if err != nil {
		writeError(w, 500, errors.New("cannot identify hub"))
		return
	}
	if payload.HubID != "" && payload.HubID != id {
		writeError(w, 409, errors.New("hub changed"))
		return
	}
	nowMS := s.currentTime().UnixMilli()
	if err := s.ingestBuckets(r.Context(), payload, nowMS); err != nil {
		log.Printf("ingest buckets for %s: %v", payload.DeviceID, err)
		writeError(w, http.StatusInternalServerError, errors.New("could not save traffic buckets"))
		return
	}
	writeJSON(w, http.StatusOK, replication.Ack{
		HubID: id, Watching: s.watch.Active(s.currentTime()), OK: true,
		Accepted: len(payload.Buckets), ServerTimeMS: nowMS,
	})
}

func (s *service) ingestBuckets(ctx context.Context, payload replication.Batch, nowMS int64) error {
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
			 chains, rule_group, upload, download, count, agent_minute, sync_ver, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
			ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, agent_minute)
			DO UPDATE SET upload = MAX(traffic_aggregated.upload, excluded.upload),
			              download = MAX(traffic_aggregated.download, excluded.download),
			              count = MAX(traffic_aggregated.count, excluded.count),
			              updated_at = excluded.updated_at
			WHERE excluded.upload > traffic_aggregated.upload OR excluded.download > traffic_aggregated.download
			   OR excluded.count > traffic_aggregated.count
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		type placement struct {
			start    int64
			merged   bool
			reserved bool
		}
		bucketStarts := make(map[int64]placement)
		for _, b := range payload.Buckets {
			var origin int64
			var legacyMerged bool
			if b.AgentBucketStart > 0 {
				slot, found := bucketStarts[b.AgentBucketStart]
				if !found {
					// Preserve the first placement of this Agent minute if a response
					// is lost and the next clock measurement changes its shift.
					err := tx.QueryRowContext(ctx, `
						INSERT INTO agent_bucket_times (device_id, agent_bucket_start, bucket_start)
						VALUES (?, ?, ?)
						ON CONFLICT(device_id, agent_bucket_start) DO UPDATE SET bucket_start = agent_bucket_times.bucket_start
						RETURNING bucket_start, legacy_merged, EXISTS (
                            SELECT 1 FROM agent_bucket_times AS old
                            WHERE old.device_id = ?1 AND old.bucket_start = ?2 AND old.legacy_merged = 1
                        )
					`, payload.DeviceID, b.AgentBucketStart, b.BucketStart).Scan(&slot.start, &slot.merged, &slot.reserved)
					if err != nil {
						return err
					}
					bucketStarts[b.AgentBucketStart] = slot
				}
				b.BucketStart, b.BucketEnd = slot.start, slot.start+minuteMS
				// 旧合并行占用 0，后来恰好未偏移到这个落点的新分钟也需保留原始身份。
				legacyMerged = slot.merged
				if !legacyMerged && (b.AgentBucketStart != slot.start || slot.reserved) {
					origin = b.AgentBucketStart
				}
			}
			lastBucketEnd = max(lastBucketEnd, b.BucketEnd)
			chains := defaultString(strings.TrimSpace(b.Chains), "[]")
			ruleGroup := defaultString(strings.TrimSpace(b.RuleGroup), unknownRuleGroup)
			// v2 以不含规则的键合并碰撞分钟。重放时沿用旧行的标签和 MAX 语义。
			// 无原始分钟、无规则的旧请求也不能覆盖已有规则。
			if legacyMerged || (b.AgentBucketStart == 0 && ruleGroup == unknownRuleGroup) {
				err := tx.QueryRowContext(ctx, `
					SELECT rule_group FROM traffic_aggregated
					WHERE device_id=? AND bucket_start=? AND bucket_end=? AND source_ip=? AND host=?
					    AND destination_ip=? AND process=? AND outbound=? AND chains=? AND agent_minute=0
					ORDER BY rule_group=? DESC, id LIMIT 1`,
					payload.DeviceID, b.BucketStart, b.BucketEnd, b.SourceIP, b.Host,
					b.DestinationIP, b.Process, b.Outbound, chains, unknownRuleGroup).Scan(&ruleGroup)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			res, err := stmt.ExecContext(ctx, payload.DeviceID, b.BucketStart, b.BucketEnd, b.SourceIP,
				b.Host, b.DestinationIP, b.Process, b.Outbound, chains, ruleGroup, b.Upload, b.Download, b.Count, origin, nowMS)
			if err != nil {
				return err
			}
			changed, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if changed == 0 {
				continue
			}
			if day := b.BucketStart / summaryBucketSize * summaryBucketSize; day < todayStart {
				days[day] = struct{}{}
			}
		}
		lastUploadAt = nowMS
	}

	displayName := defaultString(strings.TrimSpace(payload.DisplayName), payload.DeviceID)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO devices (device_id, display_name, last_seen_at, last_upload_at, last_clock_offset_ms, last_bucket_end, heartbeat_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET display_name = excluded.display_name, last_seen_at = excluded.last_seen_at,
			last_upload_at = CASE WHEN excluded.last_upload_at <> 0 THEN excluded.last_upload_at ELSE devices.last_upload_at END,
			last_clock_offset_ms = excluded.last_clock_offset_ms, heartbeat_ms = excluded.heartbeat_ms,
			last_bucket_end = MAX(devices.last_bucket_end, excluded.last_bucket_end)
	`, payload.DeviceID, displayName, nowMS, lastUploadAt, payload.ClockOffsetMS, lastBucketEnd, payload.HeartbeatMS); err != nil {
		return err
	}
	// 连续补传时使受影响的日汇总失效，查询会回退到分钟表，避免每批重写整天。
	if payload.More {
		for day := range days {
			if _, err := tx.ExecContext(ctx, "DELETE FROM traffic_summary WHERE device_id=? AND bucket_start=?", payload.DeviceID, day); err != nil {
				return err
			}
		}
	} else {
		for day := range s.pendingDays[payload.DeviceID] {
			days[day] = struct{}{}
		}
		if err := storage.RebuildSummaryDays(ctx, tx, payload.DeviceID, days); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if !payload.More {
		delete(s.pendingDays, payload.DeviceID)
	} else if len(days) > 0 {
		if s.pendingDays == nil {
			s.pendingDays = make(map[string]map[int64]struct{})
		}
		for day := range s.pendingDays[payload.DeviceID] {
			days[day] = struct{}{}
		}
		s.pendingDays[payload.DeviceID] = days
	}
	return nil
}
