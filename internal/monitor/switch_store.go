package monitor

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

type autoSwitchSettings struct {
	ObserveOnly             bool                    `json:"observeOnly"`
	SustainedMinutes        int64                   `json:"sustainedMinutes,omitempty"`
	Process                 string                  `json:"process"`
	HostSuffix              string                  `json:"hostSuffix"`
	Enabled                 bool                    `json:"enabled"`
	ThresholdBytesPerMinute int64                   `json:"thresholdBytesPerMinute"`
	CooldownSeconds         int64                   `json:"cooldownSeconds"`
	RestoreEnabled          bool                    `json:"restoreEnabled"`
	RestoreQuietMinutes     int64                   `json:"restoreQuietMinutes"`
	GroupTargets            []autoSwitchGroupTarget `json:"groupTargets"`
}

type autoSwitchGroupTarget struct {
	GroupName   string `json:"groupName"`
	TargetProxy string `json:"targetProxy"`
	Enabled     bool   `json:"enabled"`
}

type autoSwitchExecutionResult struct {
	GroupName   string `json:"groupName"`
	TargetProxy string `json:"targetProxy"`
	Status      string `json:"status"`
	Message     string `json:"message,omitempty"`
}

type autoSwitchEvent struct {
	ID          int64                       `json:"id"`
	TriggeredAt int64                       `json:"triggeredAt"`
	Host        string                      `json:"host"`
	TotalBytes  int64                       `json:"totalBytes"`
	WindowStart int64                       `json:"windowStart"`
	WindowEnd   int64                       `json:"windowEnd"`
	Results     []autoSwitchExecutionResult `json:"results"`
	Error       string                      `json:"error"`
}

type autoRestoreSession struct {
	GroupName          string `json:"groupName"`
	OriginalProxy      string `json:"originalProxy"`
	CurrentProxy       string `json:"currentProxy"`
	LastTriggeredAt    int64  `json:"lastTriggeredAt"`
	LastTriggeredHost  string `json:"lastTriggeredHost"`
	LastTriggeredBytes int64  `json:"lastTriggeredBytes"`
}

func loadAutoSwitchSettings(db *sql.DB) (autoSwitchSettings, error) {
	rows, err := db.Query(`
		SELECT key, value
		FROM app_settings
		WHERE key IN (
			'auto_switch_enabled', 'auto_switch_observe', 'auto_switch_sustained', 'auto_switch_process', 'auto_switch_suffix',
			'auto_switch_threshold_bytes_per_minute',
			'auto_switch_cooldown_seconds',
			'auto_restore_enabled',
			'auto_restore_quiet_minutes'
		)
	`)
	if err != nil {
		return autoSwitchSettings{}, err
	}
	defer rows.Close()

	settings := autoSwitchSettings{}
	for rows.Next() {
		var key string
		var value string
		if err := rows.Scan(&key, &value); err != nil {
			return autoSwitchSettings{}, err
		}

		switch key {
		case "auto_switch_observe":
			settings.ObserveOnly = value == "1"
		case "auto_switch_process":
			settings.Process = value
		case "auto_switch_suffix":
			settings.HostSuffix = value
		case "auto_switch_sustained":
			settings.SustainedMinutes, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		case "auto_switch_enabled":
			settings.Enabled = value == "1"
		case "auto_switch_threshold_bytes_per_minute":
			settings.ThresholdBytesPerMinute, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		case "auto_switch_cooldown_seconds":
			settings.CooldownSeconds, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		case "auto_restore_enabled":
			settings.RestoreEnabled = value == "1"
		case "auto_restore_quiet_minutes":
			settings.RestoreQuietMinutes, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return autoSwitchSettings{}, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return autoSwitchSettings{}, err
	}

	groupRows, err := db.Query(`
		SELECT group_name, target_proxy, enabled
		FROM auto_switch_group_targets
		ORDER BY rowid ASC
	`)
	if err != nil {
		return autoSwitchSettings{}, err
	}
	defer groupRows.Close()

	for groupRows.Next() {
		var target autoSwitchGroupTarget
		var enabled int
		if err := groupRows.Scan(&target.GroupName, &target.TargetProxy, &enabled); err != nil {
			return autoSwitchSettings{}, err
		}
		target.Enabled = enabled == 1
		settings.GroupTargets = append(settings.GroupTargets, target)
	}
	if err := groupRows.Err(); err != nil {
		return autoSwitchSettings{}, err
	}

	return settings, nil
}

func saveAutoSwitchSettings(db *sql.DB, settings autoSwitchSettings) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}

	values := map[string]string{
		"auto_switch_observe":                    "0",
		"auto_switch_process":                    settings.Process,
		"auto_switch_suffix":                     settings.HostSuffix,
		"auto_switch_sustained":                  strconv.FormatInt(settings.SustainedMinutes, 10),
		"auto_switch_enabled":                    "0",
		"auto_switch_threshold_bytes_per_minute": strconv.FormatInt(settings.ThresholdBytesPerMinute, 10),
		"auto_switch_cooldown_seconds":           strconv.FormatInt(settings.CooldownSeconds, 10),
		"auto_restore_enabled":                   "0",
		"auto_restore_quiet_minutes":             strconv.FormatInt(settings.RestoreQuietMinutes, 10),
	}
	if settings.ObserveOnly {
		values["auto_switch_observe"] = "1"
	}
	if settings.Enabled {
		values["auto_switch_enabled"] = "1"
	}
	if settings.RestoreEnabled {
		values["auto_restore_enabled"] = "1"
	}

	for key, value := range values {
		if _, err := tx.Exec(`
			INSERT INTO app_settings (key, value)
			VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, key, value); err != nil {
			tx.Rollback()
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM auto_switch_group_targets`); err != nil {
		tx.Rollback()
		return err
	}

	stmt, err := tx.Prepare(`
		INSERT INTO auto_switch_group_targets (group_name, target_proxy, enabled)
		VALUES (?, ?, ?)
	`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()

	for _, target := range settings.GroupTargets {
		enabled := 0
		if target.Enabled {
			enabled = 1
		}
		if _, err := stmt.Exec(target.GroupName, target.TargetProxy, enabled); err != nil {
			tx.Rollback()
			return err
		}
	}

	return tx.Commit()
}

func insertAutoSwitchEvent(db *sql.DB, event autoSwitchEvent) error {
	resultsJSON, err := json.Marshal(event.Results)
	if err != nil {
		return err
	}

	_, err = db.Exec(`
		INSERT INTO auto_switch_events
		(triggered_at, host, total_bytes, window_start, window_end, results_json, error)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, event.TriggeredAt, event.Host, event.TotalBytes, event.WindowStart, event.WindowEnd, string(resultsJSON), event.Error)
	return err
}

func upsertAutoRestoreSession(db *sql.DB, session autoRestoreSession) error {
	_, err := db.Exec(`
		INSERT INTO auto_restore_sessions
		(group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(group_name) DO UPDATE SET
			original_proxy = excluded.original_proxy,
			current_proxy = excluded.current_proxy,
			last_triggered_at = excluded.last_triggered_at,
			last_triggered_host = excluded.last_triggered_host,
			last_triggered_bytes = excluded.last_triggered_bytes
	`, session.GroupName, session.OriginalProxy, session.CurrentProxy, session.LastTriggeredAt, session.LastTriggeredHost, session.LastTriggeredBytes)
	return err
}

func listAutoRestoreSessions(db *sql.DB) ([]autoRestoreSession, error) {
	rows, err := db.Query(`
		SELECT group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes
		FROM auto_restore_sessions
		ORDER BY group_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sessions := make([]autoRestoreSession, 0)
	for rows.Next() {
		var session autoRestoreSession
		if err := rows.Scan(
			&session.GroupName,
			&session.OriginalProxy,
			&session.CurrentProxy,
			&session.LastTriggeredAt,
			&session.LastTriggeredHost,
			&session.LastTriggeredBytes,
		); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}

	return sessions, rows.Err()
}

func deleteAutoRestoreSession(db *sql.DB, groupName string) error {
	_, err := db.Exec(`DELETE FROM auto_restore_sessions WHERE group_name = ?`, groupName)
	return err
}

func getAutoRestoreSession(db *sql.DB, groupName string) (autoRestoreSession, bool, error) {
	row := db.QueryRow(`
		SELECT group_name, original_proxy, current_proxy, last_triggered_at, last_triggered_host, last_triggered_bytes
		FROM auto_restore_sessions
		WHERE group_name = ?
	`, groupName)

	var session autoRestoreSession
	if err := row.Scan(
		&session.GroupName,
		&session.OriginalProxy,
		&session.CurrentProxy,
		&session.LastTriggeredAt,
		&session.LastTriggeredHost,
		&session.LastTriggeredBytes,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return autoRestoreSession{}, false, nil
		}
		return autoRestoreSession{}, false, err
	}

	return session, true, nil
}

func listAutoSwitchEvents(db *sql.DB, limit int) ([]autoSwitchEvent, error) {
	if limit <= 0 {
		limit = 50
	}

	rows, err := db.Query(`
		SELECT id, triggered_at, host, total_bytes, window_start, window_end, results_json, error
		FROM auto_switch_events
		ORDER BY triggered_at DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]autoSwitchEvent, 0)
	for rows.Next() {
		var event autoSwitchEvent
		var resultsJSON string
		if err := rows.Scan(
			&event.ID,
			&event.TriggeredAt,
			&event.Host,
			&event.TotalBytes,
			&event.WindowStart,
			&event.WindowEnd,
			&resultsJSON,
			&event.Error,
		); err != nil {
			return nil, err
		}

		if resultsJSON != "" {
			if err := json.Unmarshal([]byte(resultsJSON), &event.Results); err != nil {
				return nil, err
			}
		}

		events = append(events, event)
	}

	return events, rows.Err()
}
