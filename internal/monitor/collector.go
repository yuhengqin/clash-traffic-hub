package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"traffic-monitor/internal/replication"
)

type trafficLog struct {
	Providers     []string `json:"providers,omitempty"`
	Timestamp     int64    `json:"timestamp"`
	SourceIP      string   `json:"sourceIP"`
	Host          string   `json:"host"`
	DestinationIP string   `json:"destinationIP"`
	Process       string   `json:"process"`
	Outbound      string   `json:"outbound"`
	Chains        []string `json:"chains"`
	RuleGroup     string   `json:"-"`
	Upload        int64    `json:"upload"`
	Download      int64    `json:"download"`
}

func (s *service) runCollector(ctx context.Context) {
	s.collectOnce(ctx)

	interval := s.cfg.PollInterval
	if interval == 0 {
		interval = defaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.collectOnce(ctx)
		}
	}
}

func (s *service) collectOnce(ctx context.Context) {
	defer func() {
		if ctx.Err() != nil {
			return
		}
		now := s.currentTime()
		if err := s.flushCompletedAggregateBuckets(now.UnixMilli()); err != nil {
			log.Printf("写入本地分钟记录失败：%v", err)
		}
		s.maintainTraffic(now)
	}()
	s.mu.Lock()
	settings, generation := s.mihomoSettings, s.controllerGeneration
	s.mu.Unlock()
	if settings.URL == "" || s.currentTime().UnixMilli() < s.captureFrom {
		return
	}
	resp, err := s.fetchConnections(ctx, settings)
	if err != nil {
		if ctx.Err() == nil {
			s.mu.Lock()
			if generation == s.controllerGeneration {
				s.samplingStatus = "failed"
				if errors.Is(err, errControllerDenied) {
					s.samplingStatus = "denied"
				}
			}
			s.mu.Unlock()
			log.Printf("读取 Mihomo 连接失败：%v", err)
		}
		return
	}
	// 锁内确认配置仍有效，旧控制器的返回不能参与新控制器的基线、统计或自动切换。
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.mu.Lock()
	if generation != s.controllerGeneration || s.currentTime().UnixMilli() < s.captureFrom {
		s.mu.Unlock()
		return
	}
	if !s.collectorBaselineReady {
		s.lastConnections = make(map[string]connectionCounters, len(resp.Connections))
		for _, conn := range resp.Connections {
			s.lastConnections[conn.ID] = conn.baseline()
		}
		s.lastUploadTotal = resp.UploadTotal
		s.lastDownloadTotal = resp.DownloadTotal
		s.collectorBaselineReady = true
		s.lastSampleMS = s.currentTime().UnixMilli()
		s.samplingStatus = "baseline"
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	status := "active"
	if err := s.processConnections(ctx, resp); err != nil {
		status = "failed"
		log.Printf("process connections: %v", err)
	}
	s.mu.Lock()
	s.samplingStatus = status
	s.mu.Unlock()
}

func (s *service) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// 后续采样只用计数器计算增量，基线不持有整份快照的元数据和代理链。
type connectionCounters struct{ Upload, Download int64 }

func (c connection) baseline() connectionCounters {
	return connectionCounters{Upload: c.Upload, Download: c.Download}
}

func (s *service) processConnections(ctx context.Context, payload *connectionsResponse) error {
	now := s.currentTime()
	nowMS := now.UnixMilli()
	if nowMS < s.captureFrom {
		return errors.New("尚未到达恢复后的首个完整分钟")
	}
	at := nowMS / minuteMS * minuteMS
	used, err := s.meterUsage(ctx, at)
	if err != nil {
		return err
	}

	s.mu.Lock()
	reset := payload.UploadTotal < s.lastUploadTotal || payload.DownloadTotal < s.lastDownloadTotal
	meter := replication.Meter{Samples: 1}
	interval := s.cfg.PollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	if s.lastSampleMS > 0 && (nowMS < s.lastSampleMS || nowMS-s.lastSampleMS > 2*interval.Milliseconds()) {
		meter.Gaps = 1
	}
	if !reset {
		meter.ControllerUp = payload.UploadTotal - s.lastUploadTotal
		meter.ControllerDown = payload.DownloadTotal - s.lastDownloadTotal
	}
	if reset {
		meter.Resets = 1
		log.Printf("detected Mihomo counter reset, clearing in-memory baselines")
	}
	remaining := replication.MaxMinuteBytes - used.LinkedUp - used.LinkedDown
	if meter.ControllerUp > replication.MaxMinuteBytes-used.ControllerUp-used.ControllerDown-meter.ControllerDown {
		s.mu.Unlock()
		return errMeterLimit
	}

	var logs []trafficLog
	for i, conn := range payload.Connections {
		prev, hasPrev := s.lastConnections[conn.ID]

		uploadDelta := conn.Upload
		downloadDelta := conn.Download

		if hasPrev && !reset {
			uploadDelta = conn.Upload - prev.Upload
			downloadDelta = conn.Download - prev.Download
		}

		if uploadDelta < 0 {
			uploadDelta = conn.Upload
		}
		if downloadDelta < 0 {
			downloadDelta = conn.Download
		}
		if uploadDelta == 0 && downloadDelta == 0 {
			continue
		}
		if uploadDelta > remaining || downloadDelta > remaining-uploadDelta {
			s.mu.Unlock()
			return errMeterLimit
		}
		remaining -= uploadDelta + downloadDelta
		explicit, known := false, false
		for _, hop := range conn.Chains {
			hop = strings.TrimSpace(hop)
			explicit = explicit || strings.EqualFold(hop, directOutboundName)
			known = known || hop != ""
		}
		filtered := s.filterDirectTraffic && explicit
		// 总量回退的这一帧仅沿用原排行语义，不能将重置前后的流量硬凑成差额。
		if !reset {
			meter.LinkedUp += uploadDelta
			meter.LinkedDown += downloadDelta

			if explicit {
				meter.DirectUp += uploadDelta
				meter.DirectDown += downloadDelta
			}
			if !known {
				meter.UnknownUp += uploadDelta
				meter.UnknownDown += downloadDelta
			}
			if filtered {
				meter.FilteredUp += uploadDelta
				meter.FilteredDown += downloadDelta
			}
		}
		if filtered {
			continue
		}
		if logs == nil {
			logs = make([]trafficLog, 0, len(payload.Connections)-i)
		}
		chains := sanitizeChains(conn.Chains)
		if !known {
			chains = []string{"Unknown"}
		}
		logs = append(logs, trafficLog{
			Timestamp:     nowMS,
			SourceIP:      defaultString(conn.Metadata.SourceIP, "Inner"),
			Host:          defaultString(firstNonEmpty(conn.Metadata.Host, conn.Metadata.DestinationIP), "Unknown"),
			DestinationIP: strings.TrimSpace(conn.Metadata.DestinationIP),
			Process:       defaultString(conn.Metadata.Process, "Unknown"),
			Outbound:      outboundName(chains),
			Chains:        chains,
			Providers:     providerNames(conn.ProviderChains),
			RuleGroup:     ruleGroupLabel(conn.Rule, conn.RulePayload),
			Upload:        uploadDelta,
			Download:      downloadDelta,
		})
	}

	// 所有计数都通过检查后才推进基线，包括被过滤的连接。
	s.lastSampleMS = nowMS
	s.lastUploadTotal = payload.UploadTotal
	s.lastDownloadTotal = payload.DownloadTotal
	if reset || len(s.lastConnections) == 0 {
		s.lastConnections = make(map[string]connectionCounters, len(payload.Connections))
	}
	for _, conn := range payload.Connections {
		s.lastConnections[conn.ID] = conn.baseline()
	}

	// 已校验连接 ID 唯一。插入所有活跃连接后，只有基线更大时才需要查找已关闭的连接。
	if len(s.lastConnections) > len(payload.Connections) {
		activeIDs := make(map[string]struct{}, len(payload.Connections))
		for i := range payload.Connections {
			activeIDs[payload.Connections[i].ID] = struct{}{}
		}
		for id := range s.lastConnections {
			if _, ok := activeIDs[id]; !ok {
				delete(s.lastConnections, id)
			}
		}
	}
	s.mu.Unlock()

	s.trafficMu.Lock()
	if s.meters == nil {
		s.meters = make(map[int64]replication.Meter)
	}
	total := s.meters[at]
	total.Add(meter)
	s.meters[at] = total
	if len(logs) == 0 {
		if s.observed == nil {
			s.observed = make(map[int64]bool)
		}
		s.observed[nowMS/minuteMS*minuteMS] = true
		s.reads.invalidate(nowMS / hourMS * hourMS)
		if meter.ControllerUp > 0 || meter.ControllerDown > 0 {
			select {
			case s.sampled <- struct{}{}:
			default:
			}
		}
		s.trafficMu.Unlock()
	} else {
		err := s.addToAggregateBufferLocked(logs, nowMS)
		s.trafficMu.Unlock()
		if err != nil {
			return err
		}
		select {
		case s.sampled <- struct{}{}:
		default:
		}
		if err := s.evaluateAutoSwitch(ctx, logs, nowMS); err != nil {
			log.Printf("auto switch evaluation: %v", err)
		}
	}
	if err := s.evaluateAutoRestore(ctx, nowMS); err != nil {
		log.Printf("auto restore evaluation: %v", err)
	}

	return nil
}

// 未返回规则的连接不显示在规则视图中，实际命中的 MATCH 仍正常显示。
const unknownRuleGroup = "unknown"

// ruleGroupLabel derives a display group from the Clash rule that matched a
// connection. Rule type and payload come straight from Mihomo's /connections
// (e.g. rule="GeoSite", rulePayload="telegram"), so a bare IP like
// 91.108.56.108 can be surfaced as "geosite:telegram" instead of an opaque IP.
func ruleGroupLabel(rule, rulePayload string) string {
	rule = strings.ToLower(strings.TrimSpace(rule))
	rulePayload = strings.TrimSpace(rulePayload)
	if rule == "" {
		return unknownRuleGroup
	}
	if rulePayload == "" {
		return rule
	}
	return rule + ":" + rulePayload
}

func outboundName(chains []string) string {
	if len(chains) == 0 || chains[0] == "" {
		return directOutboundName
	}
	return chains[0]
}

// directOutboundName is the outbound Clash/Mihomo reports for connections that
// bypass every proxy node. A chain that contains it never reached a proxy, so
// the connection counts as direct traffic.
const directOutboundName = "DIRECT"

func sanitizeChains(chains []string) []string {
	if len(chains) == 0 {
		return []string{directOutboundName}
	}

	// 调用方只读。常见的完整代理链可直接复用。
	var cleaned []string
	for i, chain := range chains {
		hop := strings.TrimSpace(chain)
		if cleaned == nil {
			if hop != "" && hop == chain {
				continue
			}
			cleaned = make([]string, i, len(chains))
			copy(cleaned, chains[:i])
		}
		if hop != "" {
			cleaned = append(cleaned, hop)
		}
	}
	if cleaned == nil {
		return chains
	}
	if len(cleaned) == 0 {
		return []string{directOutboundName}
	}
	return cleaned
}

type trafficRoute struct {
	Nodes     []string `json:"nodes"`
	Providers []string `json:"providers"`
}

func providerNames(raw []string) []string {
	var names []string
	for _, name := range raw {
		name = strings.TrimSpace(name)
		if name != "" && !strings.Contains(name, "://") && !containsString(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// 无订阅信息时沿用节点数组。存在来源时一起纳入统计路径和去重指纹，
// 同名节点属于不同订阅时不会合并。无来源的旧记录保持未知。
func decodeRoute(raw string) trafficRoute {
	var r trafficRoute
	if strings.HasPrefix(raw, "{") && json.Unmarshal([]byte(raw), &r) == nil {
		return r
	}
	if json.Unmarshal([]byte(raw), &r.Nodes) != nil && strings.TrimSpace(raw) != "" {
		r.Nodes = []string{raw}
	}
	return r
}
func parseChains(raw string) []string {
	return sanitizeChains(decodeRoute(raw).Nodes)
}
