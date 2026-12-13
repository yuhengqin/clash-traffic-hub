package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
)

type hostTrafficWindow struct {
	BucketStart int64
	BucketEnd   int64
	TotalBytes  int64
	Streak      int64
}

func (s *service) evaluateAutoSwitch(ctx context.Context, logs []trafficLog, nowMS int64) error {
	settings, err := loadAutoSwitchSettings(s.db)
	if err != nil {
		return err
	}
	if !settings.Enabled || settings.ThresholdBytesPerMinute <= 0 {
		return nil
	}

	enabledTargets := enabledAutoSwitchTargets(settings)
	if len(enabledTargets) == 0 {
		return nil
	}

	s.mu.Lock()
	hit := s.trackMinute(logs, nowMS, settings, enabledTargets)
	last := s.lastAutoSwitchAt
	if settings.ObserveOnly {
		last = s.lastObservedAt
	}
	s.mu.Unlock()
	if hit.Host == "" || last/minuteMS == nowMS/minuteMS {
		return nil
	}
	target := enabledTargets[hit.Group]
	event := autoSwitchEvent{TriggeredAt: nowMS, Host: hit.Host, TotalBytes: hit.Total, WindowStart: hit.At, WindowEnd: hit.At + minuteMS}
	result := autoSwitchExecutionResult{GroupName: hit.Group, TargetProxy: target.TargetProxy}
	if inCooldown(last, nowMS, settings.CooldownSeconds) {
		result.Status = "skipped"
		result.Message = "cooldown"
		event.Results = []autoSwitchExecutionResult{result}
		return insertAutoSwitchEvent(s.db, event)
	}
	if settings.ObserveOnly {
		result.Status = "observed"
		event.Results = []autoSwitchExecutionResult{result}
		if err := insertAutoSwitchEvent(s.db, event); err != nil {
			return err
		}
		s.mu.Lock()
		s.lastObservedAt = nowMS
		s.mu.Unlock()
		return nil
	}
	// 控制器的写入不能与 SQLite 同时提交。先记录执行意图，进程中断后
	// 保留「结果待核对」并继续遵守冷却时间，避免重复切换。
	id, err := s.reserveSwitch(event, result)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.lastAutoSwitchAt = nowMS
	s.mu.Unlock()
	results, execErr := s.executeAutoSwitch(ctx, settings, target, nowMS, hit.Host, hit.Total)
	if execErr != nil {
		if len(results) == 0 {
			result.Status = "error"
			result.Message = "controller request failed"
			results = []autoSwitchExecutionResult{result}
			event.Error = result.Message
		} else {
			event.Error = "restore record failed"
		}
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec("UPDATE auto_switch_events SET results_json=?,error=? WHERE id=?", string(raw), event.Error, id); err != nil {
		return errors.Join(execErr, err)
	}
	return execErr
}

func (s *service) reserveSwitch(event autoSwitchEvent, result autoSwitchExecutionResult) (int64, error) {
	result.Status = "pending"
	raw, err := json.Marshal([]autoSwitchExecutionResult{result})
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	row, err := tx.Exec("INSERT INTO auto_switch_events(triggered_at,host,total_bytes,window_start,window_end,results_json) VALUES(?,?,?,?,?,?)", event.TriggeredAt, event.Host, event.TotalBytes, event.WindowStart, event.WindowEnd, string(raw))
	if err != nil {
		return 0, err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec("INSERT INTO app_settings VALUES('auto_switch_guard',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", strconv.FormatInt(event.TriggeredAt, 10)); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
func (s *service) loadSwitchGuard() error {
	err := s.db.QueryRow("SELECT value FROM app_settings WHERE key='auto_switch_guard'").Scan(&s.lastAutoSwitchAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
func inCooldown(last, now, seconds int64) bool {
	return last > 0 && seconds > 0 && (now-last)/1000 < seconds
}

func enabledAutoSwitchTargets(settings autoSwitchSettings) map[string]autoSwitchGroupTarget {
	targets := make(map[string]autoSwitchGroupTarget, len(settings.GroupTargets))
	for _, target := range settings.GroupTargets {
		if !target.Enabled {
			continue
		}
		groupName := strings.TrimSpace(target.GroupName)
		if groupName == "" {
			continue
		}
		targets[groupName] = target
	}
	return targets
}

func firstMatchingAutoSwitchGroup(chains []string, enabledTargets map[string]autoSwitchGroupTarget) (autoSwitchGroupTarget, bool) {
	for _, name := range chains {
		target, ok := enabledTargets[strings.TrimSpace(name)]
		if ok {
			return target, true
		}
	}
	return autoSwitchGroupTarget{}, false
}

// 同一快照内先累计所有连接。多项同时越线时取分钟总量最大的一项，再按名称稳定排序。
func (s *service) trackMinute(logs []trafficLog, now int64, settings autoSwitchSettings, targets map[string]autoSwitchGroupTarget) ruleHit {
	at := now / minuteMS * minuteMS
	if s.windowStart != at {
		for k, w := range s.hostMinuteWindows {
			if w.BucketStart+minuteMS != at || w.TotalBytes < settings.ThresholdBytesPerMinute {
				delete(s.hostMinuteWindows, k)
			}
		}
		s.windowStart = at
	}
	if s.hostMinuteWindows == nil {
		s.hostMinuteWindows = map[string]*hostTrafficWindow{}
	}
	var hit ruleHit
	var crossed []ruleHit
	for _, entry := range logs {
		if !matchesSwitch(entry, settings) {
			continue
		}
		target, ok := firstMatchingAutoSwitchGroup(entry.Chains, targets)
		if !ok {
			continue
		}
		key := entry.Host + "\x00" + target.GroupName
		w := s.hostMinuteWindows[key]
		if w == nil {
			w = &hostTrafficWindow{}
			s.hostMinuteWindows[key] = w
		}
		if w.BucketStart != at {
			*w = hostTrafficWindow{BucketStart: at, BucketEnd: at + minuteMS, Streak: w.Streak + 1}
		}
		prev := w.TotalBytes
		w.TotalBytes += entry.Upload + entry.Download
		if prev >= settings.ThresholdBytesPerMinute || w.TotalBytes < settings.ThresholdBytesPerMinute || w.Streak < settings.SustainedMinutes {
			continue
		}
		crossed = append(crossed, ruleHit{At: at, Host: entry.Host, Group: target.GroupName})
	}
	for _, candidate := range crossed {
		candidate.Total = s.hostMinuteWindows[candidate.Host+"\x00"+candidate.Group].TotalBytes
		if candidate.precedes(hit) {
			hit = candidate
		}
	}
	return hit
}

func (s *service) executeAutoSwitch(
	ctx context.Context,
	settings autoSwitchSettings,
	target autoSwitchGroupTarget,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
) ([]autoSwitchExecutionResult, error) {
	mihomo := s.currentMihomoSettings()
	groups, err := s.listControllableProxyGroups(ctx, mihomo)
	if err != nil {
		return nil, err
	}
	enabledTargets := enabledAutoSwitchTargets(settings)
	groupByName := make(map[string]controllableProxyGroup, len(groups))
	for _, group := range groups {
		groupByName[group.Name] = group
	}

	results := make([]autoSwitchExecutionResult, 0, 1)
	visited := make(map[string]struct{})
	return s.executeAutoSwitchChain(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		target,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}

func (s *service) executeAutoSwitchChain(
	ctx context.Context,
	settings autoSwitchSettings,
	mihomo mihomoSettings,
	groupByName map[string]controllableProxyGroup,
	enabledTargets map[string]autoSwitchGroupTarget,
	target autoSwitchGroupTarget,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
	visited map[string]struct{},
	results []autoSwitchExecutionResult,
) ([]autoSwitchExecutionResult, error) {
	if _, seen := visited[target.GroupName]; seen {
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     "cyclic auto switch target chain",
		})
		return results, nil
	}
	visited[target.GroupName] = struct{}{}

	group, ok := groupByName[target.GroupName]
	if !ok {
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     "group not found",
		})
		return results, nil
	}

	session, hasSession, err := getAutoRestoreSession(s.db, target.GroupName)
	if err != nil {
		return append(results, autoSwitchExecutionResult{GroupName: target.GroupName, TargetProxy: target.TargetProxy, Status: "error", Message: "restore read failed"}), err
	}
	if hasSession && group.Now != session.CurrentProxy {
		if err := deleteAutoRestoreSession(s.db, target.GroupName); err != nil {
			return results, err
		}
		hasSession = false
	}
	if group.Now == target.TargetProxy {
		log.Printf("自动切换目标已选中")
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "skipped",
			Message:     "already selected",
		})
		if settings.RestoreEnabled && settings.RestoreQuietMinutes > 0 && hasSession {
			session.CurrentProxy = target.TargetProxy
			session.LastTriggeredAt = triggeredAt
			session.LastTriggeredHost = triggerHost
			session.LastTriggeredBytes = triggerTotal
			if err := upsertAutoRestoreSession(s.db, session); err != nil {
				return results, err
			}
		}
		return s.continueAutoSwitchChainIfNeeded(
			ctx,
			settings,
			mihomo,
			groupByName,
			enabledTargets,
			target.TargetProxy,
			triggeredAt,
			triggerHost,
			triggerTotal,
			visited,
			results,
		)
	}

	if err := s.switchProxyGroup(ctx, mihomo, group, target.TargetProxy); err != nil {
		log.Printf("自动切换失败")
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     "controller request failed",
		})
		return results, nil
	}

	log.Printf("自动切换成功")
	results = append(results, autoSwitchExecutionResult{
		GroupName:   target.GroupName,
		TargetProxy: target.TargetProxy,
		Status:      "switched",
	})

	if settings.RestoreEnabled && settings.RestoreQuietMinutes > 0 {
		originalProxy := group.Now
		if hasSession && strings.TrimSpace(session.OriginalProxy) != "" {
			originalProxy = session.OriginalProxy
		}
		if err := upsertAutoRestoreSession(s.db, autoRestoreSession{
			GroupName:          target.GroupName,
			OriginalProxy:      originalProxy,
			CurrentProxy:       target.TargetProxy,
			LastTriggeredAt:    triggeredAt,
			LastTriggeredHost:  triggerHost,
			LastTriggeredBytes: triggerTotal,
		}); err != nil {
			return results, err
		}
	}

	group.Now = target.TargetProxy
	groupByName[target.GroupName] = group
	return s.continueAutoSwitchChainIfNeeded(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		target.TargetProxy,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}

func (s *service) continueAutoSwitchChainIfNeeded(
	ctx context.Context,
	settings autoSwitchSettings,
	mihomo mihomoSettings,
	groupByName map[string]controllableProxyGroup,
	enabledTargets map[string]autoSwitchGroupTarget,
	nextGroupName string,
	triggeredAt int64,
	triggerHost string,
	triggerTotal int64,
	visited map[string]struct{},
	results []autoSwitchExecutionResult,
) ([]autoSwitchExecutionResult, error) {
	nextTarget, ok := enabledTargets[strings.TrimSpace(nextGroupName)]
	if !ok {
		return results, nil
	}

	return s.executeAutoSwitchChain(
		ctx,
		settings,
		mihomo,
		groupByName,
		enabledTargets,
		nextTarget,
		triggeredAt,
		triggerHost,
		triggerTotal,
		visited,
		results,
	)
}
