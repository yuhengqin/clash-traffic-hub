package monitor

import (
	"context"
	"fmt"
	"log"
	"strings"
)

type hostTrafficWindow struct {
	BucketStart int64
	BucketEnd   int64
	TotalBytes  int64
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

	triggerHost, triggerGroup, triggerTotal, bucketStart, bucketEnd := s.updateHostMinuteWindows(
		logs,
		nowMS,
		settings.ThresholdBytesPerMinute,
		enabledTargets,
	)
	if triggerHost == "" {
		return nil
	}

	log.Printf("auto switch debug: trigger reached host=%q group=%q total=%d threshold=%d bucket=%d-%d",
		triggerHost, triggerGroup, triggerTotal, settings.ThresholdBytesPerMinute, bucketStart, bucketEnd)

	if reason, suppressed := s.autoSwitchSuppressionReason(bucketStart, nowMS, settings.CooldownSeconds); suppressed {
		log.Printf("auto switch debug: suppressed trigger host=%q group=%q reason=%s cooldown_seconds=%d",
			triggerHost, triggerGroup, reason, settings.CooldownSeconds)
		return nil
	}

	results, execErr := s.executeAutoSwitch(ctx, settings, enabledTargets[triggerGroup], nowMS, triggerHost, triggerTotal)
	event := autoSwitchEvent{
		TriggeredAt: nowMS,
		Host:        triggerHost,
		TotalBytes:  triggerTotal,
		WindowStart: bucketStart,
		WindowEnd:   bucketEnd,
		Results:     results,
	}
	if execErr != nil {
		event.Error = execErr.Error()
	}
	if err := insertAutoSwitchEvent(s.db, event); err != nil {
		return err
	}

	s.mu.Lock()
	s.lastAutoSwitchAt = nowMS
	s.lastAutoSwitchMin = bucketStart
	s.mu.Unlock()
	return execErr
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

func (s *service) updateHostMinuteWindows(
	logs []trafficLog,
	nowMS int64,
	threshold int64,
	enabledTargets map[string]autoSwitchGroupTarget,
) (string, string, int64, int64, int64) {
	bucketStart := (nowMS / 60000) * 60000
	bucketEnd := bucketStart + 60000
	if threshold <= 0 {
		return "", "", 0, bucketStart, bucketEnd
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.hostMinuteWindows == nil {
		s.hostMinuteWindows = make(map[string]*hostTrafficWindow)
	}

	for _, entry := range logs {
		total := entry.Upload + entry.Download
		if total <= 0 {
			continue
		}

		target, ok := firstMatchingAutoSwitchGroup(entry.Chains, enabledTargets)
		if !ok {
			continue
		}

		windowKey := fmt.Sprintf("%s\x00%s", entry.Host, target.GroupName)
		window := s.hostMinuteWindows[windowKey]
		if window == nil || window.BucketStart != bucketStart {
			window = &hostTrafficWindow{
				BucketStart: bucketStart,
				BucketEnd:   bucketEnd,
			}
			s.hostMinuteWindows[windowKey] = window
		}

		previousTotal := window.TotalBytes
		window.TotalBytes += total
		if previousTotal < threshold && window.TotalBytes >= threshold && s.lastAutoSwitchMin != bucketStart {
			return entry.Host, target.GroupName, window.TotalBytes, bucketStart, bucketEnd
		}
	}

	return "", "", 0, bucketStart, bucketEnd
}

func (s *service) autoSwitchSuppressionReason(bucketStart, nowMS, cooldownSeconds int64) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lastAutoSwitchMin == bucketStart {
		return "same_bucket", true
	}
	if cooldownSeconds > 0 && s.lastAutoSwitchAt > 0 && nowMS < s.lastAutoSwitchAt+cooldownSeconds*1000 {
		return "cooldown", true
	}
	return "", false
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
		return results, err
	}

	if group.Now == target.TargetProxy {
		log.Printf("auto switch debug: group=%q already selected target=%q host=%q total=%d",
			target.GroupName, target.TargetProxy, triggerHost, triggerTotal)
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
		log.Printf("auto switch debug: switch failed group=%q from=%q to=%q host=%q total=%d err=%v",
			target.GroupName, group.Now, target.TargetProxy, triggerHost, triggerTotal, err)
		results = append(results, autoSwitchExecutionResult{
			GroupName:   target.GroupName,
			TargetProxy: target.TargetProxy,
			Status:      "error",
			Message:     err.Error(),
		})
		return results, nil
	}

	log.Printf("auto switch debug: switched group=%q from=%q to=%q host=%q total=%d",
		target.GroupName, group.Now, target.TargetProxy, triggerHost, triggerTotal)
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
