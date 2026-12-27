package monitor

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

func (s *service) handleAggregate(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}

	if dimension == "outbound" && r.URL.Query().Get("sources") == "1" {
		if device != r.URL.Query().Get("device") || end-start > 1462*summaryBucketSize || end > 253402300799999 {
			return trafficResult{400, errRange}
		}
		rows, err := s.outletRanking(r.Context(), start, end, device)
		if err != nil {
			return trafficResult{500, errors.New("无法读取代理来源，请重试")}
		}
		return trafficResult{200, rows}
	}
	raw := r.URL.Query().Get("raw") == "1"
	data, err := s.queryAggregate(r.Context(), dimension, start, end, raw, device)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}

	return trafficResult{http.StatusOK, data}
}

func (s *service) handleSubstats(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	label := r.URL.Query().Get("label")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	if label == "" {
		return trafficResult{http.StatusBadRequest, errors.New("label is required")}
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		if dimension == "host" && s.currentDomainGroupingEnabled() {
			dimension = "subdomain"
		}
		data, err = s.querySummarySecondary(r.Context(), dimension, label, start, end, device)
	} else {
		data, err = s.querySubstats(r.Context(), dimension, label, start, end, device)
	}
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleProxyStats(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	parentLabel := r.URL.Query().Get("parentLabel")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	if parentLabel == "" || host == "" {
		return trafficResult{http.StatusBadRequest, errors.New("parentLabel and host are required")}
	}

	var data []aggregatedData
	if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummaryProxyStats(r.Context(), dimension, parentLabel, host, start, end, device)
	} else {
		data, err = s.queryProxyStats(r.Context(), dimension, parentLabel, host, start, end, device)
	}
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleDevicesByHost(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	if host == "" {
		return trafficResult{http.StatusBadRequest, errors.New("host is required")}
	}

	hostFilter := pathFilter{s.hostTerm(host)}
	var data []aggregatedData
	if r.URL.Query().Get("group") == "device" {
		if r.URL.Query().Get("summary") == "1" {
			data, err = s.querySummarySecondary(r.Context(), "hostDevice", host, start, end, device)
		} else {
			data, err = s.queryByFilters(r.Context(), "device_id", hostFilter, start, end, device)
		}
	} else if r.URL.Query().Get("summary") == "1" {
		data, err = s.querySummarySecondary(r.Context(), "host", host, start, end, device)
	} else {
		data, err = s.queryByFilters(r.Context(), "source_ip", hostFilter, start, end, device)
	}
	if err != nil {
		return trafficResult{http.StatusInternalServerError, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleDevicesByProxyHost(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	proxy := r.URL.Query().Get("proxy")
	host := r.URL.Query().Get("host")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	if proxy == "" || host == "" {
		return trafficResult{http.StatusBadRequest, errors.New("proxy and host are required")}
	}

	data, err := s.queryByFilters(r.Context(),
		"source_ip",
		pathFilter{equal("outbound", proxy), equal("host", host)},
		start,
		end,
		device,
	)
	if err != nil {
		return trafficResult{http.StatusInternalServerError, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleTrend(r *http.Request) trafficResult {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return trafficResult{http.StatusBadRequest, errors.New("趋势查询参数无效")}
	}
	device := normalizeDeviceQuery(q.Get("device"))
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	bucket, err := strconv.ParseInt(defaultString(q.Get("bucket"), "60000"), 10, 64)
	if err != nil || bucket <= 0 {
		return trafficResult{http.StatusBadRequest, errors.New("bucket must be positive")}
	}

	offset, err := strconv.ParseInt(defaultString(q.Get("utcOffset"), "0"), 10, 32)
	if err != nil || offset < -14*60 || offset > 14*60 || bucket > 365*summaryBucketSize || (end-start)/bucket > 2_200_000 {
		return trafficResult{http.StatusBadRequest, errors.New("时间间隔或时区无效，请缩小查询范围")}
	}
	scope, err := s.trendScope(q.Get("dimension"), q.Get("label"), q.Get("summary") == "1")
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	scope.zone, err = queryZone(q.Get("zone"))
	if err != nil || scope.zone != nil && (bucket != summaryBucketSize && bucket != 7*summaryBucketSize || end-start > 1462*summaryBucketSize || end > 253402300799999) {
		return trafficResult{400, errors.New("请选择有效的日或周时区与时段")}
	}
	scope.offset = offset * minuteMS
	if q.Has("weekStart") {
		if len(q["weekStart"]) != 1 || q.Get("weekStart") != "1" || bucket != 7*summaryBucketSize {
			return trafficResult{http.StatusBadRequest, errors.New("按周一对齐时请选择七天的时间间隔")}
		}
		// Unix 纪元从周四开始，距所在周的周一零点三天。
		scope.offset += 3 * summaryBucketSize
	}
	group, err := s.parseTrendGrouping(q)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	var data any
	if q.Has("calendar") {
		if q.Get("calendar") != "1" || group.column != "" || len(scope.filter) > 0 || bucket != summaryBucketSize || end-start > 57*summaryBucketSize || start%minuteMS != 0 || device != q.Get("device") {
			return trafficResult{400, errors.New("日历只支持按设备查看近八周以内的日期范围")}
		}
		scope.calendar = true
	}
	if group.column == "" {
		data, err = s.queryTrend(r.Context(), start, end, bucket, scope, device)
	} else {
		grid := newTrendGrid(start, end, bucket, scope.offset, s.currentTime().UnixMilli()).calendar(scope.zone)
		data, err = s.queryGroupedTrend(r.Context(), grid, group, device)
	}
	if err != nil {
		if errors.Is(err, errRange) || errors.Is(err, errTrendPoints) || errors.Is(err, errTrendGroups) {
			return trafficResult{http.StatusBadRequest, err}
		}
		return trafficResult{http.StatusInternalServerError, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleConnectionDetails(r *http.Request) trafficResult {
	device := normalizeDeviceQuery(r.URL.Query().Get("device"))

	dimension := r.URL.Query().Get("dimension")
	primary := r.URL.Query().Get("primary")
	secondary := r.URL.Query().Get("secondary")
	start, end, err := parseTimeRange(r)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	if primary == "" || secondary == "" {
		return trafficResult{http.StatusBadRequest, errors.New("primary and secondary are required")}
	}

	if r.URL.Query().Get("summary") == "1" {
		return trafficResult{http.StatusOK, []connectionDetail{}}
	}

	data, err := s.queryConnectionDetails(r.Context(), dimension, primary, secondary, start, end, device)
	if err != nil {
		return trafficResult{http.StatusBadRequest, err}
	}
	return trafficResult{http.StatusOK, data}
}

func (s *service) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeMethodNotAllowed(w)
		return
	}

	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM app_settings WHERE key GLOB 'partial_batch:*'; DELETE FROM upload_epochs; DELETE FROM minutes; DELETE FROM meter_minutes; DELETE FROM idle_uploads; DELETE FROM observations;
 DELETE FROM rollups; DELETE FROM receipts; DELETE FROM agent_minutes; DELETE FROM retired;
 DELETE FROM paths; DELETE FROM labels;
 UPDATE devices SET last_upload_at=0, last_bucket_end=0;
		UPDATE app_settings SET value=lower(hex(randomblob(16))) WHERE key='upload_epoch'`); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// 保留连接基线和单调递增的同步版本，清除前在途的确认不会跳过新分钟。
	clear(s.aggregateBuffer)
	clear(s.observed)
	clear(s.meters)
	s.reads.invalidate(0)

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
