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
	if s.cfg.Access != nil {
		name, _, _ := r.BasicAuth()
		if name != "agent."+payload.DeviceID {
			writeError(w, http.StatusForbidden, errors.New("设备凭据与上报 ID 不匹配"))
			return
		}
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
	expired, err := s.acceptBatch(r.Context(), payload, nowMS)
	if errors.Is(err, errMeterOrder) {
		writeError(w, 400, err)
		return
	}
	if err != nil {
		log.Printf("ingest buckets for %s: %v", payload.DeviceID, err)
		writeError(w, http.StatusInternalServerError, errors.New("could not save traffic buckets"))
		return
	}
	writeJSON(w, http.StatusOK, replication.Ack{
		ProtocolVersion: replication.ProtocolVersion, HubID: id, Epoch: payload.Epoch, Watching: s.watch.Active(s.currentTime()), OK: true,
		Digest: payload.Digest(), Expired: expired, Accepted: len(payload.Buckets), ServerTimeMS: nowMS,
	})
}

func (s *service) ingestBuckets(ctx context.Context, payload replication.Batch, nowMS int64) error {
	_, err := s.acceptBatch(ctx, payload, nowMS)
	return err
}

func (s *service) acceptBatch(ctx context.Context, payload replication.Batch, nowMS int64) (int, error) {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	w, err := storage.NewWriter(tx)
	if err != nil {
		return 0, err
	}
	_, _, days := s.retentionPolicy()
	oldest := w.Limits.Day
	if oldest == 0 {
		// 初次维护前也不能确认并写入超期数据。之后以同一事务维护的实际边界为准。
		oldest = (nowMS - int64(days)*summaryBucketSize) / summaryBucketSize * summaryBucketSize
	}
	var lastBucketEnd, lastUploadAt int64
	earliest := int64(math.MaxInt64)
	var expired int
	type placement struct{ id, start int64 }
	placed := make(map[int64]placement)
	for _, b := range payload.Buckets {
		original := b.AgentBucketStart
		slot, found := placed[original]
		if !found {
			slot.id, slot.start, err = w.Place(payload.DeviceID, payload.Epoch, original, b.BucketStart, oldest)
			if err != nil {
				return 0, err
			}
			placed[original] = slot
		}
		if slot.id == 0 || slot.start < oldest {
			expired++
			continue
		}
		earliest = min(earliest, slot.start)
		if b.ObservedOnly {
			if b.Meter != nil {
				if err := storeMeter(tx, payload.DeviceID, slot.start, slot.id, 0, false, *b.Meter); err != nil {
					return 0, err
				}
				// 对账比连接明细保留得久。重建 Hub 时仅有对账不能证明该分钟的排行已同步。
				continue
			}
			if err := w.Observe(payload.DeviceID, slot.start); err != nil {
				return 0, err
			}
			continue
		}
		lastBucketEnd = max(lastBucketEnd, slot.start+minuteMS)
		lastUploadAt = nowMS
		err = w.Add(storage.Row{Device: payload.DeviceID, Start: slot.start, Origin: slot.id, Destination: b.DestinationIP,
			Path:   storage.Path{Source: b.SourceIP, Host: b.Host, Process: b.Process, Outbound: b.Outbound, Chains: defaultString(strings.TrimSpace(b.Chains), "[]"), Rule: b.RuleGroup},
			Values: storage.Values{Upload: b.Upload, Download: b.Download, Count: b.Count}})
		if err != nil {
			return 0, err
		}
	}
	// 采样位图不能证明同一批次的其余路径已经抵达。同代次空心跳不清除待续状态。
	if payload.More {
		if _, err = tx.ExecContext(ctx, "INSERT INTO app_settings VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "partial_batch:"+payload.DeviceID, payload.Epoch); err != nil {
			return 0, err
		}
	} else if _, err = tx.ExecContext(ctx, "DELETE FROM app_settings WHERE key=? AND (value<>? OR ?)", "partial_batch:"+payload.DeviceID, payload.Epoch, len(payload.Buckets) > 0); err != nil {
		return 0, err
	}
	// 新设备即使只有心跳，也会改变全部设备的历史采样覆盖率。
	var known bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE device_id=?)", payload.DeviceID).Scan(&known); err != nil {
		return 0, err
	}
	if !known {
		earliest = 0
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
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if payload.Health != nil {
		if s.remoteHealth == nil {
			s.remoteHealth = map[string]replication.Health{}
		}
		s.remoteHealth[payload.DeviceID] = *payload.Health
	} else {
		delete(s.remoteHealth, payload.DeviceID)
	}
	if payload.Providers != nil {
		s.mu.Lock()
		if previous := s.providers[payload.DeviceID]; previous == nil || previous.Fetched <= payload.Providers.Fetched {
			s.setProvidersLocked(payload.DeviceID, payload.Providers)
		}
		s.mu.Unlock()
	}
	if earliest != math.MaxInt64 {
		s.reads.invalidate(earliest)
	}
	return expired, nil
}
