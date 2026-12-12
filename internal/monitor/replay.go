package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/bits"
	"net/http"
	"sort"
	"strings"
)

type ruleHit struct {
	At    int64  `json:"at"`
	Host  string `json:"host"`
	Group string `json:"group"`
	Total int64  `json:"total"`
}

func (h ruleHit) precedes(prev ruleHit) bool {
	if h.Total != prev.Total {
		return h.Total > prev.Total
	}
	if h.Host != prev.Host {
		return h.Host < prev.Host
	}
	return h.Group < prev.Group
}

func matchesSwitch(entry trafficLog, s autoSwitchSettings) bool {
	if entry.Host == "" || entry.Upload+entry.Download <= 0 || s.Process != "" && entry.Process != s.Process {
		return false
	}
	if s.HostSuffix == "" {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(entry.Host, "."))
	suffix := strings.ToLower(strings.TrimSuffix(s.HostSuffix, "."))
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}

type switchReplay struct {
	Start      int64     `json:"start"`
	End        int64     `json:"end"`
	Observed   int64     `json:"observedMinutes"`
	Expired    int64     `json:"expiredMinutes"`
	Eligible   int       `json:"eligible"`
	Suppressed int       `json:"suppressed"`
	Total      int64     `json:"totalBytes"`
	Recent     []ruleHit `json:"recent"`
}

func (s *service) handleSwitchReplay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}
	var input struct {
		Days     int64              `json:"days"`
		Settings autoSwitchSettings `json:"settings"`
	}
	input.Settings.SustainedMinutes = 1
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || input.Days < 1 || input.Days > 30 {
		writeError(w, 400, errors.New("请选择最近 1 至 30 天并检查规则格式"))
		return
	}
	cfg := input.Settings
	cfg.Enabled = true
	if err := validateAutoSwitchSettings(cfg); err != nil || len(enabledAutoSwitchTargets(cfg)) == 0 {
		writeError(w, 400, errors.New("请检查触发条件并选择至少一个策略组及目标节点"))
		return
	}
	end := s.currentTime().UnixMilli() / minuteMS * minuteMS
	res, err := s.replay(r.Context(), end-input.Days*summaryBucketSize, end, cfg)
	if err != nil {
		writeError(w, 500, errors.New("无法回放分钟记录，请缩短时段后重试"))
		return
	}
	writeJSON(w, 200, res)
}

// 只按本机已结束的自然分钟回放。用每分钟的最终累计值替代不可还原的采样先后，
// 不推断后续连接是否会改道，也不访问控制器或修改实时策略状态。
func (s *service) replay(ctx context.Context, start, end int64, cfg autoSwitchSettings) (switchReplay, error) {
	result := switchReplay{Start: start, End: end, Recent: []ruleHit{}}
	local := localDeviceID(s.deviceID)
	q, err := s.readTraffic(ctx, start, end-1, []string{local})
	if err != nil {
		return result, err
	}
	defer q.tx.Rollback()
	lo := min(max(q.limits.Minute, start), end)
	result.Expired = (lo - start) / minuteMS
	if lo >= end {
		return result, nil
	}
	cov, err := q.observedRange(ctx, lo, end-1, local)
	if err != nil {
		return result, err
	}
	for hour, mask := range cov[local] {
		if hour+hourMS <= lo || hour >= end {
			continue
		}
		left := max(lo-hour, 0) / minuteMS
		right := min(end-hour, hourMS) / minuteMS
		result.Observed += int64(bits.OnesCount64(mask & ((1 << right) - (1 << left))))
	}
	rows, err := q.tx.QueryContext(ctx, `SELECT bucket_start,host,process,chains,SUM(upload),SUM(download)
 FROM traffic_aggregated WHERE device_id=? AND bucket_start>=? AND bucket_start<?
 GROUP BY bucket_start,host,process,chains ORDER BY bucket_start`, local, lo, end)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	targets := enabledAutoSwitchTargets(cfg)
	var state service
	var last, minute int64
	var logs []trafficLog
	finish := func() {
		if len(logs) == 0 {
			return
		}
		hit := state.trackMinute(logs, minute, cfg, targets)
		logs = logs[:0]
		if hit.Host == "" {
			return
		}
		if inCooldown(last, minute, cfg.CooldownSeconds) {
			result.Suppressed++
			return
		}
		last = minute
		result.Eligible++
		result.Total += hit.Total
		if len(result.Recent) >= 20 {
			result.Recent = result.Recent[1:]
		}
		result.Recent = append(result.Recent, hit)
	}
	add := func(e aggregatedEntry) {
		if e.BucketStart < lo {
			return
		}
		if e.BucketStart != minute {
			finish()
			minute = e.BucketStart
		}
		logs = append(logs, trafficLog{Host: e.Host, Process: e.Process, Upload: e.Upload, Download: e.Download, Chains: parseChains(e.Chains)})
	}
	sort.Slice(q.entries, func(i, j int) bool { return q.entries[i].BucketStart < q.entries[j].BucketStart })
	for rows.Next() {
		var e aggregatedEntry
		if err = rows.Scan(&e.BucketStart, &e.Host, &e.Process, &e.Chains, &e.Upload, &e.Download); err != nil {
			return result, err
		}
		for len(q.entries) > 0 && q.entries[0].BucketStart <= e.BucketStart {
			add(q.entries[0])
			q.entries = q.entries[1:]
		}
		add(e)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	for _, e := range q.entries {
		add(e)
	}
	finish()
	return result, nil
}
