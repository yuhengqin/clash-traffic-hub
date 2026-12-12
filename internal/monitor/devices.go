package monitor

import (
	"database/sql"
	"net/http"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

// Agent 最新的流量可能已归档，本机则可能只有分钟明细。
const devicesQuery = `
	SELECT d.device_id, COALESCE(NULLIF(d.display_name, ''), d.device_id),
	       d.device_id = :local, d.heartbeat_ms, d.last_seen_at, d.last_upload_at, d.last_clock_offset_ms,
	       MAX(d.last_bucket_end, COALESCE((
	           SELECT m.bucket_start + :minute FROM minutes AS m
	           WHERE m.device_id = d.device_id ORDER BY m.bucket_start DESC LIMIT 1
	       ), 0))
	FROM devices AS d
	ORDER BY d.device_id = :local DESC, d.device_id
`

func (s *service) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	now := s.currentTime()
	if s.hubMode && r.URL.Query().Get("live") == "1" {
		s.watch.Touch(now)
	}
	deviceID := localDeviceID(s.deviceID)
	localControls, _ := s.requestAccess(r)
	var bufferedEnd int64
	s.trafficMu.RLock()
	limits, err := storage.ReadLimitsContext(r.Context(), s.db)
	if err != nil {
		s.trafficMu.RUnlock()
		writeError(w, 500, err)
		return
	}
	for _, entry := range s.aggregateBuffer {
		bufferedEnd = max(bufferedEnd, entry.BucketEnd)
	}
	s.trafficMu.RUnlock()
	rows, err := s.db.QueryContext(r.Context(), devicesQuery, sql.Named("local", deviceID), sql.Named("minute", minuteMS))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	_, h, d := s.retentionPolicy()
	s.mu.Lock()
	cycle := s.plan.cycles(now)
	s.mu.Unlock()
	result := devicesResponse{
		MinuteStart: limits.Minute, HourStart: limits.Hour,
		Cycles: cycle, HourlyDays: h, DailyDays: d,
		LocalControls: localControls, RetentionDays: s.currentRetentionDays(), DomainGroupingEnabled: s.currentDomainGroupingEnabled(),
		HubMode: s.hubMode, LocalDeviceID: deviceID, Devices: make([]deviceInfo, 0),
	}
	if localControls {
		// 只公开状态类别，控制器地址、密钥和原始错误都不进入设备目录。
		s.mu.Lock()
		result.SamplingStatus = s.samplingStatus
		if s.mihomoSettings.URL == "" {
			result.SamplingStatus = "unconfigured"
		} else if result.SamplingStatus == "" {
			result.SamplingStatus = "waiting"
		}
		s.mu.Unlock()
	}
	for rows.Next() {
		var device deviceInfo
		if err := rows.Scan(&device.DeviceID, &device.DisplayName, &device.IsLocal, &device.HeartbeatMS, &device.LastSeenAt,
			&device.LastUploadAt, &device.LastClockOffsetMS, &device.LastBucketEnd); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if device.IsLocal {
			device.LastSeenAt = now.UnixMilli()
			device.LastBucketEnd = max(bufferedEnd, device.LastBucketEnd)
		}
		device.Status = replication.Status(now.UnixMilli(), device.LastSeenAt, device.HeartbeatMS)
		result.Devices = append(result.Devices, device)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type deviceInfo struct {
	Status            string `json:"status"`
	HeartbeatMS       int64  `json:"heartbeatMs"`
	DeviceID          string `json:"deviceId"`
	DisplayName       string `json:"displayName"`
	IsLocal           bool   `json:"isLocal"`
	LastSeenAt        int64  `json:"lastSeenAt"`
	LastUploadAt      int64  `json:"lastUploadAt"`
	LastClockOffsetMS int64  `json:"lastClockOffsetMs"`
	LastBucketEnd     int64  `json:"lastBucketEnd"`
}

type devicesResponse struct {
	MinuteStart           int64        `json:"minuteStart"`
	HourStart             int64        `json:"hourStart"`
	Cycles                *cycles      `json:"cycles,omitempty"`
	HourlyDays            int          `json:"hourlyDays"`
	DailyDays             int          `json:"dailyDays"`
	SamplingStatus        string       `json:"samplingStatus,omitempty"`
	LocalControls         bool         `json:"localControls"`
	RetentionDays         int          `json:"retentionDays"`
	DomainGroupingEnabled bool         `json:"domainGroupingEnabled"`
	HubMode               bool         `json:"hubMode"`
	LocalDeviceID         string       `json:"localDeviceId"`
	Devices               []deviceInfo `json:"devices"`
}
