package monitor

import (
	"traffic-monitor/internal/storage"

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
	"time"
)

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
	return storage.CursorKey(deviceID)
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
