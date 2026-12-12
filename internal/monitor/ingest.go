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
		HubID: id, Epoch: payload.Epoch, Watching: s.watch.Active(s.currentTime()), OK: true,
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

		bucketStarts := make(map[int64]minutePlacement)
		for _, b := range payload.Buckets {
			slot, found := bucketStarts[b.AgentBucketStart]
			if !found {
				slot, err = placeMinute(ctx, tx, payload.DeviceID, payload.Epoch, b)
				if err != nil {
					return err
				}
				if b.AgentBucketStart > 0 {
					bucketStarts[b.AgentBucketStart] = slot
				}
			}
			b.BucketStart, b.BucketEnd = slot.start, slot.start+minuteMS
			lastBucketEnd = max(lastBucketEnd, b.BucketEnd)
			chains := defaultString(strings.TrimSpace(b.Chains), "[]")
			ruleGroup := defaultString(strings.TrimSpace(b.RuleGroup), unknownRuleGroup)
			if slot.merged || slot.legacyUnshifted {
				slot.origin, ruleGroup, err = slot.replayKey(ctx, tx, payload.DeviceID, b, chains, ruleGroup)
				if err != nil {
					return err
				}
			} else if b.AgentBucketStart == 0 && ruleGroup == unknownRuleGroup {
				// 无原始分钟、无规则的旧请求不能覆盖已有规则。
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
				b.Host, b.DestinationIP, b.Process, b.Outbound, chains, ruleGroup, b.Upload, b.Download, b.Count, slot.origin, nowMS)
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

type minutePlacement struct {
	start, origin           int64
	merged, legacyUnshifted bool
}

// 旧 v3 在校时碰撞处可能留下多条零键。先使用完全匹配的正键，再匹配同规则零键。
// 只有唯一的 v2 合并候选才允许沿用不同规则的标签。
func (p minutePlacement) replayKey(ctx context.Context, tx *sql.Tx, device string, b replication.Bucket, chains, rule string) (int64, string, error) {
	rows, err := tx.QueryContext(ctx, `
        SELECT agent_minute,rule_group FROM traffic_aggregated
        WHERE device_id=? AND bucket_start=? AND bucket_end=? AND source_ip=? AND host=?
            AND destination_ip=? AND process=? AND outbound=? AND chains=?
            AND (agent_minute=0 OR (agent_minute=? AND rule_group=?))
        ORDER BY agent_minute DESC, rule_group=? DESC LIMIT 2`,
		device, b.BucketStart, b.BucketEnd, b.SourceIP, b.Host, b.DestinationIP, b.Process, b.Outbound, chains, b.AgentBucketStart, rule, rule)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	var candidate string
	var n int
	for rows.Next() {
		var origin int64
		if err := rows.Scan(&origin, &candidate); err != nil {
			return 0, "", err
		}
		if candidate == rule {
			return origin, rule, nil
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	if p.merged && n == 1 {
		return 0, candidate, nil
	}
	return b.AgentBucketStart, rule, nil
}

// 每个原始分钟首次落库后固定校时结果，重试沿用同一位置和计量标识。
func placeMinute(ctx context.Context, tx *sql.Tx, device, epoch string, b replication.Bucket) (minutePlacement, error) {
	p := minutePlacement{start: b.BucketStart}
	if b.AgentBucketStart == 0 {
		return p, nil
	}
	if epoch != "" {
		// 0 和正数已用于普通分钟。用独立映射的负主键区分清空前后，
		// 保留 v3 的唯一键，避免升级时重写整张分钟表。
		err := tx.QueryRowContext(ctx, `
            INSERT INTO agent_epoch_minutes(device_id,epoch,agent_bucket_start,bucket_start)
            VALUES(?,?,?,?)
            ON CONFLICT(device_id,epoch,agent_bucket_start) DO UPDATE SET bucket_start=agent_epoch_minutes.bucket_start
            RETURNING bucket_start,-id`, device, epoch, b.AgentBucketStart, b.BucketStart).Scan(&p.start, &p.origin)
		return p, err
	}
	var reserved, split bool
	err := tx.QueryRowContext(ctx, `
        INSERT INTO agent_bucket_times (device_id, agent_bucket_start, bucket_start, split_unshifted)
        VALUES (?, ?, ?, 1)
        ON CONFLICT(device_id, agent_bucket_start) DO UPDATE SET bucket_start = agent_bucket_times.bucket_start
        RETURNING bucket_start, legacy_merged, split_unshifted, EXISTS (
            SELECT 1 FROM agent_bucket_times AS old
            WHERE old.device_id = ?1 AND old.bucket_start = ?2 AND old.legacy_merged = 1
        )`, device, b.AgentBucketStart, b.BucketStart).Scan(&p.start, &p.merged, &split, &reserved)
	// 旧合并行占用 0，后来恰好未偏移到这个落点的新分钟也需保留原始身份。
	p.legacyUnshifted = !split && !p.merged && reserved && b.AgentBucketStart == p.start
	if !p.merged && (b.AgentBucketStart != p.start || reserved) {
		p.origin = b.AgentBucketStart
	}
	return p, err
}
