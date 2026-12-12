package monitor

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

type mihomoSettings struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

func normalizeMihomoSettings(settings mihomoSettings) mihomoSettings {
	settings.URL = strings.TrimRight(strings.TrimSpace(settings.URL), "/")
	settings.Secret = strings.TrimSpace(settings.Secret)
	return settings
}

func loadMihomoSettings(db *sql.DB) (mihomoSettings, error) {
	rows, err := db.Query(`SELECT key, value FROM app_settings WHERE key IN ('mihomo_url', 'mihomo_secret')`)
	if err != nil {
		return mihomoSettings{}, err
	}
	defer rows.Close()

	var settings mihomoSettings
	for rows.Next() {
		var (
			key   string
			value string
		)
		if err := rows.Scan(&key, &value); err != nil {
			return mihomoSettings{}, err
		}
		switch key {
		case "mihomo_url":
			settings.URL = value
		case "mihomo_secret":
			settings.Secret = value
		}
	}
	if err := rows.Err(); err != nil {
		return mihomoSettings{}, err
	}

	return normalizeMihomoSettings(settings), nil
}

func saveMihomoSettings(db *sql.DB, settings mihomoSettings) error {
	return storeSettings(db, &settings, make(map[string]string))
}

func storeSettings(db *sql.DB, controller *mihomoSettings, values map[string]string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := storeInTx(tx, controller, values); err != nil {
		return err
	}
	return tx.Commit()
}
func storeInTx(tx *sql.Tx, controller *mihomoSettings, values map[string]string) error {
	if controller != nil {
		settings := normalizeMihomoSettings(*controller)
		// 待恢复的节点只属于创建任务的控制器。
		if _, err := tx.Exec(`DELETE FROM auto_restore_sessions
			WHERE COALESCE((SELECT value FROM app_settings WHERE key='mihomo_url'),'') <> ?`, settings.URL); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM app_settings WHERE key='auto_switch_guard'
 AND COALESCE((SELECT value FROM app_settings WHERE key='mihomo_url'),'')<>?`, settings.URL); err != nil {
			return err
		}
		values["mihomo_url"], values["mihomo_secret"] = settings.URL, settings.Secret
	}
	for key, value := range values {
		if _, err := tx.Exec(`INSERT INTO app_settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}
	return nil
}

func loadDomainGroupingEnabled(db *sql.DB) bool {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'domain_grouping_enabled'`).Scan(&value)
	if err != nil {
		return true // default on
	}
	return value == "true"
}

func saveDomainGroupingEnabled(db *sql.DB, enabled bool) error {
	return storeSettings(db, nil, map[string]string{"domain_grouping_enabled": strconv.FormatBool(enabled)})
}

func loadFilterDirectTraffic(db *sql.DB) bool {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'filter_direct_traffic'`).Scan(&value)
	if err != nil {
		return false // default off
	}
	return value == "true"
}

func saveFilterDirectTraffic(db *sql.DB, enabled bool) error {
	return storeSettings(db, nil, map[string]string{"filter_direct_traffic": strconv.FormatBool(enabled)})
}

func resolveMihomoSettings(db *sql.DB, envURL, envSecret string) (mihomoSettings, error) {
	stored, err := loadMihomoSettings(db)
	if err != nil {
		return mihomoSettings{}, err
	}

	resolved := stored
	if strings.TrimSpace(envURL) != "" {
		resolved.URL = envURL
	}
	if strings.TrimSpace(envSecret) != "" {
		resolved.Secret = envSecret
	}
	resolved = normalizeMihomoSettings(resolved)

	if strings.TrimSpace(envURL) != "" || strings.TrimSpace(envSecret) != "" {
		if err := saveMihomoSettings(db, resolved); err != nil {
			return mihomoSettings{}, err
		}
	}

	return resolved, nil
}

func (s *service) currentMihomoSettings() mihomoSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mihomoSettings
}

func (s *service) setMihomoSettings(settings mihomoSettings) {
	settings = normalizeMihomoSettings(settings)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.setMihomoSettingsLocked(settings)
}

func (s *service) setMihomoSettingsLocked(settings mihomoSettings) {
	if settings != s.mihomoSettings {
		s.controllerGeneration++
		s.setProvidersLocked(localDeviceID(s.deviceID), &replication.ProviderSnapshot{Fetched: s.currentTime().UnixMilli(), Items: []replication.ProviderUsage{}})
		s.providerUnavailable = false
		select {
		case s.providerChanged <- struct{}{}:
		default:
		}
		clear(s.hostMinuteWindows)
		if settings.URL != s.mihomoSettings.URL {
			s.lastAutoSwitchAt = 0
		}
		s.lastObservedAt = 0
		s.lastConnections = make(map[string]connectionCounters)
		s.collectorBaselineReady = false
		s.samplingStatus = ""
		s.lastSampleMS = 0
		s.lastUploadTotal = 0
		s.lastDownloadTotal = 0
	}

	s.mihomoSettings = settings
	s.reads.invalidate(0)
}

func (s *service) updateMihomoSettings(settings mihomoSettings) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	settings = normalizeMihomoSettings(settings)
	if err := saveMihomoSettings(s.db, settings); err != nil {
		return err
	}
	s.setMihomoSettings(settings)
	return nil
}

func (s *service) currentDomainGroupingEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.domainGroupingEnabled
}

func (s *service) updateDomainGroupingEnabled(enabled bool) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if err := saveDomainGroupingEnabled(s.db, enabled); err != nil {
		return err
	}
	s.mu.Lock()
	s.domainGroupingEnabled = enabled
	s.reads.invalidate(0)
	s.mu.Unlock()
	return nil
}

func (s *service) currentFilterDirectTraffic() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filterDirectTraffic
}

func (s *service) updateFilterDirectTraffic(enabled bool) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if err := saveFilterDirectTraffic(s.db, enabled); err != nil {
		return err
	}
	s.mu.Lock()
	s.filterDirectTraffic = enabled
	s.mu.Unlock()
	return nil
}

func (s *service) currentRetentionDays() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aggregateRetentionDays
}

func (s *service) retentionPolicy() (int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, d := s.hourlyDays, s.dailyDays
	if h == 0 {
		h = max(31, s.aggregateRetentionDays)
	}
	if d == 0 {
		d = max(63, h)
	}
	return s.aggregateRetentionDays, h, d
}

func (s *service) loadPolicy() error {
	var raw string
	err := s.db.QueryRow(`SELECT COALESCE((SELECT value FROM app_settings WHERE key='billing_plan'),'null'),
 COALESCE((SELECT value FROM app_settings WHERE key='aggregate_retention_days'),?),
 COALESCE((SELECT value FROM app_settings WHERE key='hourly_days'),31),
 COALESCE((SELECT value FROM app_settings WHERE key='daily_days'),63)`, defaultRetentionDays).Scan(&raw, &s.aggregateRetentionDays, &s.hourlyDays, &s.dailyDays)
	if err != nil {
		return err
	}
	s.plan, err = parsePlan([]byte(raw))
	if err != nil {
		return err
	}
	if !validRetention(s.aggregateRetentionDays, s.hourlyDays, s.dailyDays) {
		return errors.New("无效的分层保留设置")
	}
	return nil
}
func validRetention(m, h, d int) bool { return m >= 1 && m <= h && h <= d && d <= 365 }

type policyInput struct {
	Hourly  *int `json:"hourlyDays"`
	Daily   *int `json:"dailyDays"`
	Confirm bool `json:"confirmShortening"`
}

// 由 controlMu 串行化。配置、账期切点与内存快照一次生效。
func (s *service) savePolicy(m int, input policyInput, raw json.RawMessage, controller *mihomoSettings, values map[string]string) (int, error) {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()
	before, oldH, oldD := s.retentionPolicy()
	h := max(oldH, m)
	if input.Hourly != nil {
		h = *input.Hourly
	}
	d := max(oldD, h)
	if input.Daily != nil {
		d = *input.Daily
	}
	if !validRetention(m, h, d) {
		return 400, errors.New("保留天数应在 1 至 365 之间，分钟不超过小时，小时不超过日汇总")
	}
	if (m < before || h < oldH || d < oldD) && !input.Confirm {
		return 409, errors.New("缩短保留期将清理较早的记录，请确认后再保存")
	}
	p := s.plan
	if raw != nil {
		var err error
		p, err = parsePlan(raw)
		if err != nil {
			return 400, err
		}
		normalized, err := json.Marshal(p)
		if err != nil {
			return 500, err
		}
		values["billing_plan"] = string(normalized)
	}
	values["aggregate_retention_days"], values["hourly_days"], values["daily_days"] = strconv.Itoa(m), strconv.Itoa(h), strconv.Itoa(d)
	tx, err := s.db.Begin()
	if err != nil {
		return 500, err
	}
	defer tx.Rollback()
	if err = storeInTx(tx, controller, values); err != nil {
		return 500, err
	}
	limits, err := storage.ReadLimits(tx)
	if err != nil {
		return 500, err
	}
	if err = s.prepareCuts(tx, p, limits, s.currentTime().UnixMilli()); err != nil {
		return 500, err
	}
	if err = tx.Commit(); err != nil {
		return 500, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aggregateRetentionDays, s.hourlyDays, s.dailyDays, s.plan = m, h, d, p
	s.reads.invalidate(0)
	if controller != nil {
		s.setMihomoSettingsLocked(*controller)
	}
	if v, ok := values["domain_grouping_enabled"]; ok {
		s.domainGroupingEnabled = v == "true"
		s.filterDirectTraffic = values["filter_direct_traffic"] == "true"
	}
	return 200, nil
}
