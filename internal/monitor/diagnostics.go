package monitor

import (
	"context"
	"database/sql"
	"errors"
	"math/bits"
	"net"
	"net/http"
	"os"
	"runtime/debug"

	"traffic-monitor/internal/replication"
)

func (s *service) samplingLocked() string {
	if s.mihomoSettings.URL == "" {
		return "unconfigured"
	}
	if s.samplingStatus == "" {
		return "waiting"
	}
	return s.samplingStatus
}

var buildRevision, buildModified = func() (string, bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	var revision string
	var modified bool
	for _, item := range info.Settings {
		if item.Key == "vcs.revision" && len(item.Value) >= 12 {
			revision = item.Value[:12]
		}
		if item.Key == "vcs.modified" {
			modified = item.Value == "true"
		}
	}
	return revision, modified
}()

// 仅在索引上向后读取至上限。发送批次表示这批之后的待发量，不能把尚未收到的确认提前计入游标。
func (s *service) healthSummary(ctx context.Context, after *int64) replication.Health {
	s.mu.Lock()
	h := replication.Health{Sampling: s.samplingLocked(), LastSample: s.lastSampleMS, FilterDirect: s.filterDirectTraffic, PollMS: s.cfg.PollInterval.Milliseconds(), Revision: buildRevision, Modified: buildModified}
	s.mu.Unlock()
	if h.Sampling != "unconfigured" && s.captureFrom > s.currentTime().UnixMilli() {
		h.ResumeAt = s.captureFrom
		h.Sampling = "waiting"
	}
	if h.PollMS == 0 {
		h.PollMS = defaultPollInterval.Milliseconds()
	}
	// 辅助指标不可用时省略该字段，不能阻塞正常上报或将缺失解释为 0。
	var size int64
	if err := s.db.QueryRowContext(ctx, "SELECT page_count*page_size FROM pragma_page_count,pragma_page_size").Scan(&size); err == nil {
		h.DatabaseBytes = &size
	}
	if after != nil {
		var queued int64
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
    SELECT sync_ver FROM minutes WHERE device_id=?1 AND sync_ver>?2 AND sync_ver>0
    UNION ALL SELECT sync_ver FROM meter_minutes WHERE device_id=?1 AND sync_ver>?2 AND sync_ver>0
    UNION ALL SELECT sync_ver FROM idle_uploads WHERE device_id=?1 AND sync_ver>?2 LIMIT ?3
   )`, localDeviceID(s.deviceID), *after, replication.QueueLimit+1).Scan(&queued); err == nil {
			h.Queued = &queued
		}
	}
	return h
}

type deviceCheck struct {
	deviceInfo
	Health      *replication.Health `json:"health,omitempty"`
	Covered     int                 `json:"covered"`
	Interrupted bool                `json:"interrupted"`
	Pending     bool                `json:"pending"`
}

// 仅核对明确配置的私网 IP。代理和容器可能使用宿主机的地址，不自动更改允许的 Host。
func missingLANAddress(host string, addresses []net.Addr) bool {
	ip := net.ParseIP(host)
	if !ip.IsPrivate() || len(addresses) == 0 {
		return false
	}
	for _, a := range addresses {
		if network, ok := a.(*net.IPNet); ok && ip.Equal(network.IP) {
			return false
		}
	}
	return true
}

type diagnostics struct {
	AddressChanged bool          `json:"addressChanged,omitempty"`
	Backup         *backupStatus `json:"backup,omitempty"`
	Now            int64         `json:"now"`
	Protocol       int           `json:"protocol"`
	Upload         bool          `json:"upload"`
	LastDelivery   int64         `json:"lastDelivery"`
	DeliveryFailed bool          `json:"deliveryFailed"`
	Devices        []deviceCheck `json:"devices"`
}

func (s *service) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	d, err := s.diagnostics(r.Context())
	if err != nil {
		writeError(w, 500, errors.New("无法读取设备诊断，请稍后重试"))
		return
	}
	writeJSON(w, 200, d)
}

func (s *service) diagnostics(ctx context.Context) (diagnostics, error) {
	d := diagnostics{Now: s.currentTime().UnixMilli(), Protocol: replication.ProtocolVersion, Upload: s.uploadURL != "", Devices: []deviceCheck{}}
	s.mu.Lock()
	d.LastDelivery, d.DeliveryFailed = s.lastDeliveryMS, s.deliveryFailed
	if s.cfg.BackupDir != "" {
		b := s.backup
		d.Backup = &b
	}
	s.mu.Unlock()
	if host := os.Getenv("TRAFFIC_MONITOR_LAN_HOST"); s.hubMode && net.ParseIP(host).IsPrivate() && !isContainerRuntime() {
		if addrs, err := net.InterfaceAddrs(); err == nil {
			d.AddressChanged = missingLANAddress(host, addrs)
		}
	}
	var after *int64
	if d.Upload {
		cursor, err := s.loadUploadCursor(ctx)
		if err != nil {
			return d, err
		}
		after = &cursor
	}
	local := s.healthSummary(ctx, after)
	until := d.Now / minuteMS * minuteMS
	lo := until - hourMS
	s.trafficMu.RLock()
	q, err := s.readTrafficLocked(ctx, lo, until-1, nil)
	reports := make(map[string]replication.Health, len(s.remoteHealth))
	for id, h := range s.remoteHealth {
		reports[id] = h
	}
	s.trafficMu.RUnlock()
	if err != nil {
		return d, err
	}
	defer q.tx.Rollback()
	cov, err := q.observedRange(ctx, lo, until-1, "")
	if err != nil {
		return d, err
	}
	gaps, err := q.interruptions(ctx, lo, until, "")
	if err != nil {
		return d, err
	}
	rows, err := q.tx.QueryContext(ctx, devicesQuery, sql.Named("local", q.local), sql.Named("minute", minuteMS))
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var v deviceCheck
		if err = rows.Scan(&v.DeviceID, &v.DisplayName, &v.IsLocal, &v.HeartbeatMS, &v.LastSeenAt, &v.LastUploadAt, &v.LastClockOffsetMS, &v.LastBucketEnd); err != nil {
			return d, err
		}
		if v.IsLocal {
			v.Health = &local
			v.LastSeenAt = d.Now
		} else if h, ok := reports[v.DeviceID]; ok {
			v.Health = &h
		}
		v.Status = replication.Status(d.Now, v.LastSeenAt, v.HeartbeatMS)
		v.Interrupted = gaps[v.DeviceID]
		for at := lo / hourMS * hourMS; at < until; at += hourMS {
			a, b := (max(lo, at)-at)/minuteMS, (min(until, at+hourMS)-at)/minuteMS
			v.Covered += bits.OnesCount64(cov[v.DeviceID][at] & (uint64(1)<<b - uint64(1)<<a))
		}
		d.Devices = append(d.Devices, v)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	for i := range d.Devices {
		d.Devices[i].Pending, err = q.awaitingUpload(ctx, d.Devices[i].DeviceID)
		if err != nil {
			return d, err
		}
	}
	return d, nil
}
