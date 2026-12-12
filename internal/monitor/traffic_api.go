package monitor

import (
	"errors"
	"net/http"
	"strconv"

	"traffic-monitor/internal/storage"
)

func (s *service) handleAggregate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	raw := r.URL.Query().Get("raw") == "1"
	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummaryAggregate(dimension, start, end, raw, device)
	} else {
		data, err = s.queryAggregate(dimension, start, end, raw, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleSubstats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	label := r.URL.Query().Get("label")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if label == "" {
		writeError(w, http.StatusBadRequest, errors.New("label is required"))
		return
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		if dimension == "host" && s.currentDomainGroupingEnabled() {
			dimension = "subdomain"
		}
		data, err = s.querySummarySecondary(dimension, label, start, end, device)
	} else {
		data, err = s.querySubstats(dimension, label, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleProxyStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	parentLabel := r.URL.Query().Get("parentLabel")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if parentLabel == "" || host == "" {
		writeError(w, http.StatusBadRequest, errors.New("parentLabel and host are required"))
		return
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummaryProxyStats(dimension, parentLabel, host, start, end, device)
	} else {
		data, err = s.queryProxyStats(dimension, parentLabel, host, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleDevicesByHost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if host == "" {
		writeError(w, http.StatusBadRequest, errors.New("host is required"))
		return
	}

	hostFilter, hostArgs := s.hostFilterArgs(host)
	var data []aggregatedData
	if r.URL.Query().Get("group") == "device" {
		if r.URL.Query().Get("summary") == "1" {
			data, err = s.querySummarySecondary("hostDevice", host, start, end, device)
		} else {
			data, err = s.queryByFilters("device_id", hostFilter, hostArgs, start, end, device)
		}
	} else if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummarySecondary("host", host, start, end, device)
	} else {
		data, err = s.queryByFilters("source_ip", hostFilter, hostArgs, start, end, device)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleDevicesByProxyHost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	proxy := r.URL.Query().Get("proxy")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if proxy == "" || host == "" {
		writeError(w, http.StatusBadRequest, errors.New("proxy and host are required"))
		return
	}

	data, err := s.queryByFilters(
		"source_ip",
		"outbound = ? AND host = ?",
		[]any{proxy, host},
		start,
		end,
		device,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleTrend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	bucket, err := strconv.ParseInt(defaultString(q.Get("bucket"), "60000"), 10, 64)
	if err != nil || bucket <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("bucket must be positive"))
		return
	}

	offset, err := strconv.ParseInt(defaultString(q.Get("utcOffset"), "0"), 10, 32)
	if err != nil || offset < -14*60 || offset > 14*60 || bucket > 365*summaryBucketSize || (end-start)/bucket > 2_200_000 {
		writeError(w, http.StatusBadRequest, errors.New("时间间隔或时区无效，请缩小查询范围"))
		return
	}
	scope, err := s.trendScope(q.Get("dimension"), q.Get("label"), q.Get("summary") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	scope.offset = offset * minuteMS
	data, err := s.queryTrend(start, end, bucket, scope, device)
	if err != nil {
		if errors.Is(err, errPartialArchive) {
			writeError(w, http.StatusBadRequest, err)
		} else {
			writeError(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleConnectionDetails(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	primary := r.URL.Query().Get("primary")
	secondary := r.URL.Query().Get("secondary")
	start, end, err := parseTimeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if primary == "" || secondary == "" {
		writeError(w, http.StatusBadRequest, errors.New("primary and secondary are required"))
		return
	}

	if r.URL.Query().Get("summary") == "1" {
		writeJSON(w, http.StatusOK, []connectionDetail{})
		return
	}

	data, err := s.queryConnectionDetails(dimension, primary, secondary, start, end, device)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *service) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeMethodNotAllowed(w)
		return
	}

	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM traffic_logs; DELETE FROM traffic_aggregated;
        DELETE FROM traffic_summary; DELETE FROM agent_bucket_times; DELETE FROM agent_epoch_minutes`); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// 只保留新的上报标识，不保存已清空的连接明细或累计值。
	if _, err := tx.Exec(`INSERT INTO app_settings(key,value) VALUES (?,lower(hex(randomblob(16))))
        ON CONFLICT(key) DO UPDATE SET value=excluded.value`, storage.EpochKey(localDeviceID(s.deviceID))); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	s.aggregateBuffer = make(map[bucketKey]*aggregatedEntry)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func parseTimeRange(r *http.Request) (int64, int64, error) {
	start := parseInt64(r.URL.Query().Get("start"), 0)
	end := parseInt64(r.URL.Query().Get("end"), 0)
	if start <= 0 || end <= 0 {
		return 0, 0, errors.New("start and end are required")
	}
	if end < start {
		return 0, 0, errors.New("end must be greater than or equal to start")
	}
	return start, end, nil
}

func parseInt64(value string, fallback int64) int64 {
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}
