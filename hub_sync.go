package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	minuteMS              = int64(time.Minute / time.Millisecond)
	defaultUploadInterval = time.Minute
	uploadBatchSize       = 500
	uploadCursorKey       = "upload_last_synced_ver"
)

func normalizeDeviceID(value string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(value)))
}

func localDeviceID(value string) string {
	return defaultString(normalizeDeviceID(value), "local")
}

func normalizeDeviceQuery(value string) string {
	return normalizeDeviceID(value)
}

func clampUploadInterval(interval time.Duration) time.Duration {
	if interval < 10*time.Second {
		return 10 * time.Second
	}
	return interval
}

func uploadIntervalOrDefault(interval time.Duration) time.Duration {
	if interval == 0 {
		return defaultUploadInterval
	}
	return clampUploadInterval(interval)
}

type syncBucket struct {
	BucketStart      int64  `json:"bucketStart"`
	AgentBucketStart int64  `json:"agentBucketStart,omitempty"`
	BucketEnd        int64  `json:"bucketEnd"`
	SourceIP         string `json:"sourceIP"`
	Host             string `json:"host"`
	DestinationIP    string `json:"destinationIP"`
	Process          string `json:"process"`
	Outbound         string `json:"outbound"`
	Chains           string `json:"chains"`
	RuleGroup        string `json:"ruleGroup"`
	Upload           int64  `json:"upload"`
	Download         int64  `json:"download"`
	Count            int64  `json:"count"`
}

type ingestPayload struct {
	DeviceID       string       `json:"deviceId"`
	DisplayName    string       `json:"displayName"`
	ClientSentAtMS int64        `json:"clientSentAtMs"`
	ClockOffsetMS  int64        `json:"clockOffsetMs"`
	Buckets        []syncBucket `json:"buckets"`
}

type ingestResult struct {
	OK           bool  `json:"ok"`
	Accepted     int   `json:"accepted"`
	ServerTimeMS int64 `json:"serverTimeMs"`
}

type deviceInfo struct {
	DeviceID          string `json:"deviceId"`
	DisplayName       string `json:"displayName"`
	IsLocal           bool   `json:"isLocal"`
	LastSeenAt        int64  `json:"lastSeenAt"`
	LastUploadAt      int64  `json:"lastUploadAt"`
	LastClockOffsetMS int64  `json:"lastClockOffsetMs"`
	LastBucketEnd     int64  `json:"lastBucketEnd"`
}

type devicesResponse struct {
	HubMode       bool         `json:"hubMode"`
	LocalDeviceID string       `json:"localDeviceId"`
	Devices       []deviceInfo `json:"devices"`
}

func (s *service) handleTime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"serverTimeMs": s.currentTime().UnixMilli()})
}

func (s *service) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	deviceID := localDeviceID(s.deviceID)
	rows, err := s.db.QueryContext(r.Context(), `
		WITH ids(device_id) AS (
			SELECT device_id FROM devices
			UNION SELECT DISTINCT device_id FROM traffic_aggregated
			UNION SELECT :local
		)
		SELECT ids.device_id, COALESCE(NULLIF(d.display_name, ''), ids.device_id),
		       ids.device_id = :local, COALESCE(d.last_seen_at, 0), COALESCE(d.last_upload_at, 0),
		       COALESCE(d.last_clock_offset_ms, 0), MAX(COALESCE(d.last_bucket_end, 0), COALESCE((
		           SELECT bucket_end FROM traffic_aggregated AS a WHERE a.device_id = ids.device_id
		           ORDER BY bucket_start DESC, bucket_end DESC LIMIT 1
		       ), 0))
		FROM ids LEFT JOIN devices AS d USING (device_id)
		ORDER BY ids.device_id = :local DESC, ids.device_id
	`, sql.Named("local", deviceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	result := devicesResponse{HubMode: s.hubMode, LocalDeviceID: deviceID, Devices: make([]deviceInfo, 0)}
	for rows.Next() {
		var device deviceInfo
		if err := rows.Scan(&device.DeviceID, &device.DisplayName, &device.IsLocal, &device.LastSeenAt,
			&device.LastUploadAt, &device.LastClockOffsetMS, &device.LastBucketEnd); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if device.IsLocal {
			device.LastSeenAt = maxInt64(device.LastSeenAt, s.currentTime().UnixMilli())
		}
		result.Devices = append(result.Devices, device)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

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
	if err := rebuildSummaryDays(ctx, tx, payload.DeviceID, days); err != nil {
		return err
	}
	return tx.Commit()
}

var directUploadClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil},
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *service) runUploader(ctx context.Context) {
	interval := uploadIntervalOrDefault(s.uploadInterval)
	var backoff time.Duration
	for ctx.Err() == nil {
		delay := interval
		if err := s.syncOnce(ctx); err != nil && ctx.Err() == nil {
			if backoff == 0 {
				backoff = 30 * time.Second
			} else {
				backoff *= 2
				if backoff > 5*time.Minute {
					backoff = 5 * time.Minute
				}
			}
			delay = backoff
			log.Printf("upload traffic: %v; retry in %s", err, delay)
		} else {
			backoff = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func deviceUploadCursorKey(deviceID string) string {
	return uploadCursorKey + ":" + deviceID
}

func readUploadCursor(ctx context.Context, db *sql.DB, deviceID string) (int64, error) {
	var value string
	err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, deviceUploadCursorKey(deviceID)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cursor, err := strconv.ParseInt(value, 10, 64)
	if err != nil || cursor < 0 {
		return 0, errors.New("invalid stored upload cursor")
	}
	return cursor, nil
}

func (s *service) loadUploadCursor(ctx context.Context) (int64, error) {
	return readUploadCursor(ctx, s.db, localDeviceID(s.deviceID))
}

func (s *service) syncOnce(ctx context.Context) error {
	nowMS := s.currentTime().UnixMilli()
	currentMinuteStart := nowMS / minuteMS * minuteMS
	if err := s.flushAggregateEntriesContext(ctx, func(entry *aggregatedEntry) bool {
		return entry.BucketEnd <= currentMinuteStart
	}); err != nil {
		return fmt.Errorf("flush completed minutes: %w", err)
	}
	cursor, err := s.loadUploadCursor(ctx)
	if err != nil {
		return err
	}

	client := s.uploadClient
	if client == nil {
		client = directUploadClient
	}
	s.measureClockOffset(ctx, client)
	var shift int64
	if s.clockOffsetMS < -15000 || s.clockOffsetMS > 15000 {
		shift = int64(math.Round(float64(s.clockOffsetMS)/float64(minuteMS))) * minuteMS
	}
	if shift != 0 && shift != s.lastLoggedShiftMS {
		log.Printf("align uploaded traffic for %s by %s (clock offset %d ms)",
			localDeviceID(s.deviceID), time.Duration(shift)*time.Millisecond, s.clockOffsetMS)
	}
	s.lastLoggedShiftMS = shift

	hasSentBatch := false
	for {
		buckets, batchMax, err := s.readUploadBatch(ctx, cursor, shift)
		if err != nil {
			return err
		}
		if len(buckets) == 0 && hasSentBatch {
			return nil
		}
		deviceID := localDeviceID(s.deviceID)
		payload := ingestPayload{
			DeviceID: deviceID, DisplayName: deviceID, ClientSentAtMS: s.currentTime().UnixMilli(),
			ClockOffsetMS: s.clockOffsetMS, Buckets: buckets,
		}
		if err := s.sendUpload(ctx, client, payload); err != nil {
			return err
		}
		if len(buckets) == 0 {
			return nil
		}
		value := strconv.FormatInt(batchMax, 10)
		// Keep the last acknowledged version visible under the standard key.
		// Resume and retention use the device's own checkpoint.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (key, value) VALUES (?, ?), (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, uploadCursorKey, value, deviceUploadCursorKey(deviceID), value); err != nil {
			return fmt.Errorf("save upload cursor: %w", err)
		}
		cursor, hasSentBatch = batchMax, true
	}
}

func (s *service) measureClockOffset(ctx context.Context, client *http.Client) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.uploadURL+"/api/time", nil)
	if err != nil {
		return
	}
	t0 := s.currentTime().UnixMilli()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var result struct {
		ServerTimeMS int64 `json:"serverTimeMs"`
	}
	if resp.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&result) != nil || result.ServerTimeMS <= 0 {
		return
	}
	rtt := s.currentTime().UnixMilli() - t0
	if rtt >= 0 && rtt < 2000 {
		s.clockOffsetMS = result.ServerTimeMS - (t0 + rtt/2)
	}
}

func (s *service) readUploadBatch(ctx context.Context, cursor, shift int64) ([]syncBucket, int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		       chains, rule_group, upload, download, count, sync_ver
		FROM traffic_aggregated WHERE device_id = ? AND sync_ver > ? ORDER BY sync_ver ASC LIMIT ?
	`, localDeviceID(s.deviceID), cursor, uploadBatchSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	buckets := make([]syncBucket, 0, uploadBatchSize)
	batchMax := cursor
	for rows.Next() {
		var b syncBucket
		if err := rows.Scan(&b.BucketStart, &b.BucketEnd, &b.SourceIP, &b.Host, &b.DestinationIP, &b.Process,
			&b.Outbound, &b.Chains, &b.RuleGroup, &b.Upload, &b.Download, &b.Count, &batchMax); err != nil {
			return nil, 0, err
		}
		b.AgentBucketStart = b.BucketStart
		b.BucketStart += shift
		b.BucketEnd += shift
		buckets = append(buckets, b)
	}
	return buckets, batchMax, rows.Err()
}

func (s *service) sendUpload(ctx context.Context, client *http.Client, payload ingestPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.uploadURL+"/api/ingest/buckets", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("hub returned HTTP %d", resp.StatusCode)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return err
}
