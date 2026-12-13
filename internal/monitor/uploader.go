package monitor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

var directUploadClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil},
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *service) runUploader(ctx context.Context) {
	interval := uploadIntervalOrDefault(s.uploadInterval)
	var backoff time.Duration
	var wait time.Duration
	var nextCheck time.Time
	for ctx.Err() == nil {
		var err error
		if s.watching && backoff == 0 && time.Now().Before(nextCheck) {
			err = s.flushAndUpload(ctx)
		} else {
			err = s.syncAfter(ctx, wait)
			nextCheck = time.Now().Add(5 * time.Minute)
		}
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.deliveryFailed = err != nil
		if err == nil {
			s.lastDeliveryMS = s.currentTime().UnixMilli()
		}
		s.mu.Unlock()
		if err != nil {
			if backoff == 0 {
				backoff = 30 * time.Second
			} else {
				backoff = min(backoff*2, 5*time.Minute)
			}
			log.Printf("上报失败，%s 后重试：%v", backoff, err)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			wait = 0
			continue
		}
		backoff = 0
		wait = interval
		if s.watching {
			// 有人在看时跟随有效采样，不为空闲连接重复上报。
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-s.sampled:
				timer.Stop()
			case <-timer.C:
			}
			wait = 0
		}
	}
}

func (s *service) uploaderClient() *http.Client {
	if s.uploadClient != nil {
		return s.uploadClient
	}
	return directUploadClient
}

func (s *service) flushAndUpload(ctx context.Context) error {
	if err := s.flushForUpload(ctx); err != nil {
		return err
	}
	return s.uploadPending(ctx, s.uploaderClient())
}

func (s *service) syncOnce(ctx context.Context) error { return s.syncAfter(ctx, 0) }

func (s *service) syncAfter(ctx context.Context, wait time.Duration) error {
	client := s.uploaderClient()
	// 空闲时由 Hub 持有等待请求，新打开的看板会立即唤醒所有等待的 Agent。
	if wait > 0 {
		if err := s.checkHub(ctx, client, wait); err != nil {
			return errors.Join(err, s.flushForUpload(ctx))
		}
	}
	if err := s.flushForUpload(ctx); err != nil {
		return err
	}
	if wait == 0 {
		if err := s.checkHub(ctx, client, 0); err != nil {
			return err
		}
	}
	return s.uploadPending(ctx, client)
}

func (s *service) flushForUpload(ctx context.Context) error {
	select {
	case <-s.sampled:
	default:
	}
	return s.flushAggregateEntriesContext(ctx, func(*aggregatedEntry) bool { return true })
}

func (s *service) checkHub(ctx context.Context, client *http.Client, wait time.Duration) error {
	device := localDeviceID(s.deviceID)
	target := fmt.Sprintf("%s/api/time?waitMs=%d", s.uploadURL, wait.Milliseconds())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if err := s.signUpload(req); err != nil {
		return err
	}
	c := *client
	c.Timeout = wait + 10*time.Second
	t0 := s.currentTime().UnixMilli()
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result replication.HubTime
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return errors.New("Hub 未接受设备凭据，请核对设备 ID 和上报令牌")
	}
	if resp.StatusCode != http.StatusOK || len(data) > 4096 || json.Unmarshal(data, &result) != nil ||
		!result.Metering || result.ProtocolVersion != replication.ProtocolVersion || result.ServerTimeMS <= 0 || result.HubID == "" || result.WaitMS < 0 || result.WaitMS > wait.Milliseconds()+2000 {
		return errors.New("无法验证 Hub，请检查地址并先升级 Hub")
	}
	s.clockOffsetMS = result.Offset(t0, s.currentTime().UnixMilli(), s.clockOffsetMS)
	return s.bindHub(ctx, device, result)
}

// 首次绑定或更换 Hub 时，同名设备的心跳不能证明历史已完整接收。重放所有仍保留的分钟。
func (s *service) bindHub(ctx context.Context, device string, hub replication.HubTime) error {
	key := "upload_hub_id:" + device
	var old string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key=?", key).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old != hub.HubID {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "UPDATE app_settings SET value='0' WHERE key=?", storage.CursorKey(device)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO app_settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, hub.HubID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	s.remoteInstance = hub.HubID
	return nil
}

func readUploadCursor(ctx context.Context, db *sql.DB, deviceID string) (int64, error) {
	var value string
	err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, storage.CursorKey(deviceID)).Scan(&value)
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

func (s *service) uploadPending(ctx context.Context, client *http.Client) error {
	cursor, err := s.loadUploadCursor(ctx)
	if err != nil {
		return err
	}

	shift := replication.MinuteShift(s.clockOffsetMS)
	if shift != 0 && shift != s.lastLoggedShiftMS {
		log.Printf("align uploaded traffic for %s by %s (clock offset %d ms)",
			localDeviceID(s.deviceID), time.Duration(shift)*time.Millisecond, s.clockOffsetMS)
	}
	s.lastLoggedShiftMS = shift

	for {
		payload, batchMax, err := s.readUploadBatch(ctx, cursor, shift)
		if err != nil {
			return err
		}
		deviceID := payload.DeviceID
		payload.HubID = s.remoteInstance
		payload.HeartbeatMS = uploadIntervalOrDefault(s.uploadInterval).Milliseconds()
		payload.DisplayName = deviceID
		payload.ClientSentAtMS = s.currentTime().UnixMilli()
		payload.ClockOffsetMS = s.clockOffsetMS
		health := s.healthSummary(ctx, &batchMax)
		payload.Health = &health
		if !payload.More {
			s.mu.Lock()
			payload.Providers = s.providers[deviceID]
			s.mu.Unlock()
			// 重启后尚未读取到订阅（含停用授权或控制器不可用）时明确撤回旧报告。
			if payload.Providers == nil {
				payload.Providers = &replication.ProviderSnapshot{Fetched: payload.ClientSentAtMS, Items: []replication.ProviderUsage{}}
			}
		}
		if err := s.sendUpload(ctx, client, payload); err != nil {
			return err
		}
		if len(payload.Buckets) == 0 {
			return nil
		}
		value := strconv.FormatInt(batchMax, 10)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, storage.CursorKey(deviceID), value); err != nil {
			return fmt.Errorf("save upload cursor: %w", err)
		}
		if !payload.More {
			return nil
		}
		cursor = batchMax
	}
}

func (s *service) readUploadBatch(ctx context.Context, cursor, shift int64) (replication.Batch, int64, error) {
	device := localDeviceID(s.deviceID)
	batch := replication.Batch{ProtocolVersion: replication.ProtocolVersion, DeviceID: device, Buckets: make([]replication.Bucket, 0, replication.BatchSize)}
	// 同一 SQLite 读取快照确保清空前的行不会携带清空后的标识。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return replication.Batch{}, 0, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='upload_epoch'").Scan(&batch.Epoch); err != nil {
		return replication.Batch{}, 0, fmt.Errorf("读取上报标识失败: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound,
		       chains, rule_group, upload, download, count, sync_ver,0
 FROM traffic_aggregated WHERE device_id = ?1 AND sync_ver > ?2 AND sync_ver>0
 UNION ALL SELECT bucket_start,bucket_start+60000,'','','','','','[]','unknown',0,0,0,sync_ver,1
 FROM idle_uploads WHERE device_id=?1 AND sync_ver>?2
 UNION ALL SELECT bucket_start,bucket_start+60000,'','','','','','[]','unknown',0,0,0,sync_ver,2
 FROM meter_minutes WHERE device_id=?1 AND sync_ver>?2 AND sync_ver>0 ORDER BY sync_ver ASC LIMIT ?3
	`, device, cursor, replication.BatchSize+1)
	if err != nil {
		return replication.Batch{}, 0, err
	}
	defer rows.Close()

	batchMax := cursor
	var through int64
	for rows.Next() {
		if len(batch.Buckets) == replication.BatchSize {
			batch.More = true
			break
		}
		var b replication.Bucket
		var kind int
		var version int64
		if err := rows.Scan(&b.BucketStart, &b.BucketEnd, &b.SourceIP, &b.Host, &b.DestinationIP, &b.Process,
			&b.Outbound, &b.Chains, &b.RuleGroup, &b.Upload, &b.Download, &b.Count, &version, &kind); err != nil {
			return replication.Batch{}, 0, err
		}
		// 以实际读到的首行选代次，不能用游标加一推测，保留期可能已清除中间版本。
		if len(batch.Buckets) == 0 {
			var historical string
			err := tx.QueryRowContext(ctx, "SELECT through_ver,epoch FROM upload_epochs WHERE device_id=? AND through_ver>=? ORDER BY through_ver LIMIT 1", device, version).Scan(&through, &historical)
			if err == nil {
				batch.Epoch = historical
			} else if !errors.Is(err, sql.ErrNoRows) {
				return replication.Batch{}, 0, err
			}
		}
		if through > 0 && version > through {
			batch.More = true
			break
		}
		batchMax = version
		b.ObservedOnly = kind != 0
		if kind == 2 {
			b.Meter, err = readMeter(ctx, tx, device, batchMax)
			if err != nil {
				return replication.Batch{}, 0, err
			}
		}
		b.AgentBucketStart = b.BucketStart
		b.BucketStart += shift
		b.BucketEnd += shift
		batch.Buckets = append(batch.Buckets, b)
	}
	return batch, batchMax, rows.Err()
}

func (s *service) sendUpload(ctx context.Context, client *http.Client, payload replication.Batch) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.uploadURL+"/api/ingest/buckets", bytes.NewReader(body))
	if err != nil {
		return err
	}
	if err := s.signUpload(req); err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return errors.New("Hub 拒绝上报，请核对授权设备、令牌和地址")
		}
		return fmt.Errorf("hub returned HTTP %d", resp.StatusCode)
	}
	// 心跳的合法确认是 0，缺少 accepted 字段不能解释为 0。
	ack := replication.Ack{Accepted: -1, Expired: -1}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil {
		return err
	}
	if len(data) > 4096 || json.Unmarshal(data, &ack) != nil || !ack.Confirms(payload) {
		return errors.New("Hub 未确认完整批次，保留本地记录等待重试")
	}
	if ack.Expired > 0 {
		log.Printf("Hub 已明确跳过保留期外的 %d 条记录", ack.Expired)
	}
	s.watching = ack.Watching
	return nil
}
