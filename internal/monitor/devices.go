package monitor

import (
	"database/sql"
	"net/http"
)

func (s *service) handleTime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"serverTimeMs": s.currentTime().UnixMilli()})
}

func (s *service) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	deviceID := localDeviceID(s.deviceID)
	rows, err := s.db.QueryContext(r.Context(), `
		WITH ids(device_id) AS (
			SELECT device_id FROM devices
			UNION SELECT DISTINCT device_id FROM traffic_aggregated
			UNION SELECT :local
		)
		SELECT ids.device_id, COALESCE(NULLIF(d.display_name, ''), ids.device_id),
		       ids.device_id = :local, COALESCE(d.last_seen_at, 0), COALESCE(d.last_upload_at, 0),
		       COALESCE(d.last_clock_offset_ms, 0), MAX(COALESCE(d.last_bucket_end, 0), COALESCE((
		           SELECT bucket_end FROM traffic_aggregated AS a WHERE a.device_id = ids.device_id
		           ORDER BY bucket_start DESC, bucket_end DESC LIMIT 1
		       ), 0))
		FROM ids LEFT JOIN devices AS d USING (device_id)
		ORDER BY ids.device_id = :local DESC, ids.device_id
	`, sql.Named("local", deviceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	result := devicesResponse{HubMode: s.hubMode, LocalDeviceID: deviceID, Devices: make([]deviceInfo, 0)}
	for rows.Next() {
		var device deviceInfo
		if err := rows.Scan(&device.DeviceID, &device.DisplayName, &device.IsLocal, &device.LastSeenAt,
			&device.LastUploadAt, &device.LastClockOffsetMS, &device.LastBucketEnd); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if device.IsLocal {
			device.LastSeenAt = maxInt64(device.LastSeenAt, s.currentTime().UnixMilli())
		}
		result.Devices = append(result.Devices, device)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
