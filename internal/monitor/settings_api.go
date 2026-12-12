package monitor

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func validControllerURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (s *service) handleDashboardSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_, h, d := s.retentionPolicy()
		s.mu.Lock()
		snapshot := map[string]any{
			"plan": s.plan, "hourlyDays": h, "dailyDays": d, "mihomo": s.mihomoSettings, "domainGroupingEnabled": s.domainGroupingEnabled,
			"filterDirectTraffic": s.filterDirectTraffic, "retentionDays": s.aggregateRetentionDays,
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, snapshot)
		return
	}
	if r.Method != http.MethodPut {
		writeMethodNotAllowed(w)
		return
	}
	var input struct {
		policyInput
		Plan   json.RawMessage `json:"plan"`
		Mihomo struct {
			URL    *string `json:"url"`
			Secret *string `json:"secret"`
		} `json:"mihomo"`
		Grouping        *bool `json:"domainGroupingEnabled"`
		Direct          *bool `json:"filterDirectTraffic"`
		Retention       int   `json:"retentionDays"`
		PreferencesOnly bool  `json:"preferencesOnly"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if decoder.Decode(&input) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF ||
		input.Mihomo.URL == nil || input.Mihomo.Secret == nil || input.Grouping == nil || input.Direct == nil ||
		input.Retention < 1 || input.Retention > 365 {
		writeError(w, 400, errors.New("请检查设置是否完整，保留天数应为 1 至 365 天"))
		return
	}
	settings := normalizeMihomoSettings(mihomoSettings{URL: *input.Mihomo.URL, Secret: *input.Mihomo.Secret})
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	// 跳过首次连接后可以先保存显示偏好，但不能用过期的空表单清掉已有采集配置。
	controller := &settings
	if input.PreferencesOnly {
		if settings != (mihomoSettings{}) || s.currentMihomoSettings() != (mihomoSettings{}) {
			writeError(w, 400, errors.New("控制器配置已变化，请重新载入看板后再保存。"))
			return
		}
		controller = nil
	} else if !validControllerURL(settings.URL) && !(s.hubMode && settings == (mihomoSettings{})) {
		writeError(w, 400, errors.New("请填写有效的 HTTP 或 HTTPS 控制器地址，未配置控制器时请将密钥留空"))
		return
	}
	if status, err := s.savePolicy(input.Retention, input.policyInput, input.Plan, controller, map[string]string{
		"domain_grouping_enabled": strconv.FormatBool(*input.Grouping), "filter_direct_traffic": strconv.FormatBool(*input.Direct),
	}); err != nil {
		policyError(w, status, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "url": settings.URL})
}

func (s *service) handleMihomoSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings := s.currentMihomoSettings()
		if local, _ := s.requestAccess(r); s.hubMode && !local {
			settings.Secret = ""
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		var payload mihomoSettings
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}

		payload = normalizeMihomoSettings(payload)
		if !validControllerURL(payload.URL) {
			writeError(w, http.StatusBadRequest, errors.New("mihomo url is required"))
			return
		}

		if err := s.updateMihomoSettings(payload); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}

		writeJSON(w, http.StatusOK, s.currentMihomoSettings())
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleDomainGroupingSettings(w http.ResponseWriter, r *http.Request) {
	type domainGroupingResponse struct {
		Enabled bool `json:"enabled"`
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, domainGroupingResponse{Enabled: s.currentDomainGroupingEnabled()})
	case http.MethodPut:
		var payload domainGroupingResponse
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if err := s.updateDomainGroupingEnabled(payload.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, domainGroupingResponse{Enabled: s.currentDomainGroupingEnabled()})
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleDirectTrafficFilterSettings(w http.ResponseWriter, r *http.Request) {
	type directTrafficFilterResponse struct {
		Enabled bool `json:"enabled"`
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, directTrafficFilterResponse{Enabled: s.currentFilterDirectTraffic()})
	case http.MethodPut:
		var payload directTrafficFilterResponse
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid json body"))
			return
		}
		if err := s.updateFilterDirectTraffic(payload.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, directTrafficFilterResponse{Enabled: s.currentFilterDirectTraffic()})
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleRetentionSettings(w http.ResponseWriter, r *http.Request) {
	type payload struct {
		policyInput
		Days int `json:"days"`
	}
	if r.Method == http.MethodPut {
		var input payload
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			writeError(w, 400, err)
			return
		}
		s.controlMu.Lock()
		defer s.controlMu.Unlock()
		if status, err := s.savePolicy(input.Days, input.policyInput, nil, nil, map[string]string{}); err != nil {
			policyError(w, status, err)
			return
		}
	} else if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	m, h, d := s.retentionPolicy()
	writeJSON(w, 200, payload{Days: m, policyInput: policyInput{Hourly: &h, Daily: &d}})
}

func policyError(w http.ResponseWriter, status int, err error) {
	if status == 500 {
		err = errors.New("无法写入本地设置，本次修改未生效")
	}
	writeError(w, status, err)
}

func validateAutoSwitchSettings(settings autoSwitchSettings) error {
	if settings.Enabled && settings.ThresholdBytesPerMinute <= 0 {
		return errors.New("thresholdBytesPerMinute must be greater than 0 when auto switch is enabled")
	}
	if settings.SustainedMinutes < 1 || settings.SustainedMinutes > 60 || len(settings.Process) > 512 || len(settings.HostSuffix) > 253 ||
		strings.TrimSpace(settings.Process) != settings.Process || strings.TrimSpace(settings.HostSuffix) != settings.HostSuffix ||
		strings.ContainsAny(settings.HostSuffix, "/ *") || settings.HostSuffix == "." || strings.HasPrefix(settings.HostSuffix, ".") || (settings.Enabled && len(settings.GroupTargets) > 256) {
		return errors.New("连续分钟数须在 1 至 60 之间，应用名和域名请使用完整名称")
	}
	if settings.CooldownSeconds < 0 || (settings.Enabled && settings.CooldownSeconds > 365*24*3600) {
		return errors.New("冷却时间应在 0 至 365 天之间")
	}
	if settings.RestoreQuietMinutes < 0 {
		return errors.New("restoreQuietMinutes must be 0 or greater")
	}

	seen := map[string]bool{}
	for _, target := range settings.GroupTargets {
		name := strings.TrimSpace(target.GroupName)
		if settings.Enabled && (seen[name] || name != target.GroupName) {
			return errors.New("请检查重复的策略组或首尾空格")
		}
		seen[name] = true
		if strings.TrimSpace(target.GroupName) == "" {
			return errors.New("groupName is required")
		}
		if strings.TrimSpace(target.TargetProxy) == "" {
			return errors.New("targetProxy is required")
		}
	}
	return nil
}

func (s *service) handleAutoSwitchSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := loadAutoSwitchSettings(s.db)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		payload := autoSwitchSettings{SustainedMinutes: 1}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&payload) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			writeError(w, http.StatusBadRequest, errors.New("请检查自动切换设置的格式"))
			return
		}
		if err := validateAutoSwitchSettings(payload); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		s.controlMu.Lock()
		defer s.controlMu.Unlock()
		if len(payload.GroupTargets) == 0 {
			var hasTargets bool
			if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM auto_switch_group_targets)").Scan(&hasTargets); err != nil {
				writeError(w, 500, err)
				return
			}
			if hasTargets {
				writeError(w, 400, errors.New("策略组列表为空，已保留原配置。请刷新策略组后再保存。"))
				return
			}
		}
		if err := saveAutoSwitchSettings(s.db, payload); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		s.mu.Lock()
		clear(s.hostMinuteWindows)
		s.lastObservedAt = 0
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, payload)
	default:
		writeMethodNotAllowed(w)
	}
}

func (s *service) handleAutoSwitchGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	groups, err := s.listControllableProxyGroups(r.Context(), s.currentMihomoSettings())
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

func (s *service) handleAutoSwitchEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	events, err := listAutoSwitchEvents(s.db, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}
