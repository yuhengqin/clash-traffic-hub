package monitor

import (
	"database/sql"
	"strconv"
	"strings"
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
	if controller != nil {
		settings := normalizeMihomoSettings(*controller)
		// 待恢复的节点只属于创建任务的控制器。
		if _, err := tx.Exec(`DELETE FROM auto_restore_sessions
			WHERE COALESCE((SELECT value FROM app_settings WHERE key='mihomo_url'),'') <> ?`, settings.URL); err != nil {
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
	return tx.Commit()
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

func loadRetentionDays(db *sql.DB) int {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'aggregate_retention_days'`).Scan(&value)
	if err != nil {
		return defaultRetentionDays
	}
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 {
		return defaultRetentionDays
	}
	return days
}

func saveRetentionDays(db *sql.DB, days int) error {
	return storeSettings(db, nil, map[string]string{"aggregate_retention_days": strconv.Itoa(days)})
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
		clear(s.hostMinuteWindows)
		s.lastAutoSwitchAt, s.lastAutoSwitchMin = 0, 0
		s.lastConnections = make(map[string]connection)
		s.collectorBaselineReady = false
		s.samplingStatus = ""
		s.lastUploadTotal = 0
		s.lastDownloadTotal = 0
	}

	s.mihomoSettings = settings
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

func (s *service) updateRetentionDays(days int) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if err := saveRetentionDays(s.db, days); err != nil {
		return err
	}
	s.mu.Lock()
	s.aggregateRetentionDays = days
	s.mu.Unlock()
	return nil
}
