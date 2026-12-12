package monitor

import (
	"context"
	"fmt"
	"strings"
)

func autoRestoreEligible(nowMS, lastTriggeredAt, quietMinutes int64) bool {
	if lastTriggeredAt <= 0 || quietMinutes <= 0 {
		return false
	}

	currentBucketStart := (nowMS / 60000) * 60000
	triggerBucketStart := (lastTriggeredAt / 60000) * 60000
	return currentBucketStart >= triggerBucketStart+quietMinutes*60000
}

func (s *service) evaluateAutoRestore(ctx context.Context, nowMS int64) error {
	settings, err := loadAutoSwitchSettings(s.db)
	if err != nil {
		return err
	}
	if !settings.RestoreEnabled || settings.RestoreQuietMinutes <= 0 {
		return nil
	}

	sessions, err := listAutoRestoreSessions(s.db)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return nil
	}

	pending := make([]autoRestoreSession, 0, len(sessions))
	for _, session := range sessions {
		if autoRestoreEligible(nowMS, session.LastTriggeredAt, settings.RestoreQuietMinutes) {
			pending = append(pending, session)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	mihomo := s.currentMihomoSettings()
	groups, err := s.listControllableProxyGroups(ctx, mihomo)
	if err != nil {
		return err
	}

	groupByName := make(map[string]controllableProxyGroup, len(groups))
	for _, group := range groups {
		groupByName[group.Name] = group
	}

	results := make([]autoSwitchExecutionResult, 0, len(pending))
	var eventErrs []string
	for _, session := range pending {
		group, ok := groupByName[session.GroupName]
		if !ok {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     "group not found",
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: group not found", session.GroupName))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if group.Now != session.CurrentProxy {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_skipped",
				Message:     "selection changed manually",
			})
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if !containsString(group.All, session.OriginalProxy) {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     "original proxy is no longer available",
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: original proxy unavailable", session.GroupName))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		if err := s.switchProxyGroup(ctx, mihomo, group, session.OriginalProxy); err != nil {
			results = append(results, autoSwitchExecutionResult{
				GroupName:   session.GroupName,
				TargetProxy: session.OriginalProxy,
				Status:      "restore_error",
				Message:     err.Error(),
			})
			eventErrs = append(eventErrs, fmt.Sprintf("%s: %v", session.GroupName, err))
			if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
				return err
			}
			continue
		}

		results = append(results, autoSwitchExecutionResult{
			GroupName:   session.GroupName,
			TargetProxy: session.OriginalProxy,
			Status:      "restored",
		})
		if err := deleteAutoRestoreSession(s.db, session.GroupName); err != nil {
			return err
		}
	}

	if len(results) == 0 {
		return nil
	}

	bucketStart := (nowMS / 60000) * 60000
	event := autoSwitchEvent{
		TriggeredAt: nowMS,
		Host:        "",
		TotalBytes:  0,
		WindowStart: bucketStart,
		WindowEnd:   bucketStart + 60000,
		Results:     results,
	}
	if len(eventErrs) > 0 {
		event.Error = strings.Join(eventErrs, "; ")
	}

	return insertAutoSwitchEvent(s.db, event)
}
