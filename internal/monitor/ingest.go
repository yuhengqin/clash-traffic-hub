package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"traffic-monitor/internal/replication"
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
	if payload.HubID != id {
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
		ProtocolVersion: replication.ProtocolVersion, HubID: id, Epoch: payload.Epoch, Watching: s.watch.Active(s.currentTime()), OK: true,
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

	days := make(map[int64]struct{})
	var lastBucketEnd, lastUploadAt int64
	if len(payload.Buckets) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO traffic_aggregated
			(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
			 chains, rule_group, upload, download, count, agent_minute_id, sync_ver, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
			ON CONFLICT(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, agent_minute_id)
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

		// 同一设备、清除代次和原始分钟只在首次接收时校时，之后始终沿用该落点。
		place, err := tx.PrepareContext(ctx, `
			INSERT INTO agent_minutes(device_id, epoch, agent_bucket_start, bucket_start)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(device_id, epoch, agent_bucket_start) DO UPDATE SET bucket_start=agent_minutes.bucket_start
			RETURNING id, bucket_start`)
		if err != nil {
			return err
		}
		defer place.Close()
		type placement struct{ id, start int64 }
		placements := make(map[int64]placement)
		for _, b := range payload.Buckets {
			slot, found := placements[b.AgentBucketStart]
			if !found {
				err := place.QueryRowContext(ctx, payload.DeviceID, payload.Epoch, b.AgentBucketStart, b.BucketStart).Scan(&slot.id, &slot.start)
				if err != nil {
					return err
				}
				placements[b.AgentBucketStart] = slot
			}
			b.BucketStart, b.BucketEnd = slot.start, slot.start+minuteMS
			lastBucketEnd = max(lastBucketEnd, b.BucketEnd)
			chains := defaultString(strings.TrimSpace(b.Chains), "[]")
			res, err := stmt.ExecContext(ctx, payload.DeviceID, b.BucketStart, b.BucketEnd, b.SourceIP,
				b.Host, b.DestinationIP, b.Process, b.Outbound, chains, b.RuleGroup, b.Upload, b.Download, b.Count, slot.id, nowMS)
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
			// 请求可能在等待写锁时跨过午夜，按实际变更的日期失效已有汇总。
			days[b.BucketStart/summaryBucketSize*summaryBucketSize] = struct{}{}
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
	// 同一事务写入明细并移除过期汇总，查询可立即用分钟记录补齐缺口。
	for day := range days {
		if _, err := tx.ExecContext(ctx, "DELETE FROM traffic_summary WHERE device_id=? AND bucket_start=?", payload.DeviceID, day); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 末批可能只有当日记录或重试，前面批次仍可能留下历史缺口。
	if !payload.More && len(payload.Buckets) > 0 {
		s.requestSummary()
	}
	return nil
}
