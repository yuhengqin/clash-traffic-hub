package monitor

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"traffic-monitor/internal/storage"
)

func (s *service) querySummaryAggregate(dimension string, start, end int64, raw bool, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}

	data, err := s.querySummaryByDimension(dimension, start, end, device...)
	if err != nil {
		return nil, err
	}
	if column == "host" && !raw && s.currentDomainGroupingEnabled() {
		data = groupHostRows(data)
	}
	if column == "rule_group" {
		data = hideUnknownRuleGroup(data)
	}
	return data, nil
}

// A breakdown uses the same labels and predicates for stored days, minutes
// outside the rollups, and live traffic still in the collector buffer.
type breakdown struct {
	dimension, dailyColumn, minuteColumn string
	dailyFilter, minuteFilter            string
	args                                 []any
}

func (s *service) querySummaryByDimension(dimension string, start, end int64, device ...string) ([]aggregatedData, error) {
	d, label, err := summaryDimensionParts(dimension)
	if err != nil {
		return nil, err
	}
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	return s.summaryBreakdown(breakdown{dimension: d, dailyColumn: label, minuteColumn: column}, start, end, device)
}

func (s *service) summaryBreakdown(q breakdown, start, end int64, device []string) ([]aggregatedData, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	w, err := s.summaryWindow(start, end, device)
	if err != nil {
		return nil, err
	}
	merged := make(map[string]*aggregatedData)
	readMinutes := func(lo, hi int64, filter string) error {
		where, args := deviceFilter(device, filter, q.args)
		items, err := s.queryByFiltersFromAggregates(q.minuteColumn, where, args, lo, hi)
		if err != nil {
			return err
		}
		mergeAggregatedDataRows(merged, items)
		return nil
	}
	if w.first < w.through {
		rows, err := s.querySummaryRows(q.dimension, q.dailyColumn, q.dailyFilter, q.args, w.first, w.through-1, device...)
		if err != nil {
			return nil, err
		}
		mergeAggregatedDataRows(merged, rows)
		lo, err := s.summaryFallbackStart(w.first, w.through-1, device)
		if err != nil {
			return nil, err
		}
		if lo >= 0 {
			filter := storage.UncoveredSummaryDay
			if q.minuteFilter != "" {
				filter = q.minuteFilter + " AND " + filter
			}
			if err := readMinutes(lo, w.through-1, filter); err != nil {
				return nil, err
			}
		}
	}
	for _, edge := range w.edges {
		if err := readMinutes(edge[0], edge[1], q.minuteFilter); err != nil {
			return nil, err
		}
	}
	mergeAggregatedDataRows(merged, s.queryByFiltersFromBuffer(q.minuteColumn, q.minuteFilter, q.args, start, end, device...))
	return sortedAggregatedDataRows(merged), nil
}

func (s *service) querySummaryRows(dimension, labelColumn, filter string, args []any, start, end int64, device ...string) ([]aggregatedData, error) {
	deviceWhere, deviceArgs := deviceFilter(device, "", nil)
	if deviceWhere != "" {
		filter += " AND " + deviceWhere
		args = append(append([]any{}, args...), deviceArgs...)
	}
	query := `
		SELECT ` + labelColumn + ` AS label,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       COALESCE(SUM(count), 0) AS count
		FROM traffic_summary
		WHERE dimension = ? AND bucket_end > ? AND bucket_start <= ?` + filter + `
		GROUP BY ` + labelColumn + `
		ORDER BY total DESC, label ASC
	`

	rows, err := s.db.Query(query, append([]any{dimension, start, end}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]aggregatedData, 0)
	for rows.Next() {
		var item aggregatedData
		if err := rows.Scan(&item.Label, &item.Upload, &item.Download, &item.Total, &item.Count); err != nil {
			return nil, err
		}
		results = append(results, item)
	}
	return results, rows.Err()
}

func (s *service) querySummarySecondary(dimension, primary string, start, end int64, device ...string) ([]aggregatedData, error) {
	q := breakdown{dimension: "source_ip", dailyColumn: "secondary_label", minuteColumn: "host", args: []any{primary}}
	switch dimension {
	case "device":
		q.dailyFilter, q.minuteFilter = " AND device_id = ?", "device_id = ?"
	case "host", "hostDevice", "subdomain":
		q.minuteFilter, q.args = s.hostFilterArgs(primary)
		q.dailyFilter = " AND " + strings.ReplaceAll(q.minuteFilter, "host", "secondary_label")
		if dimension == "host" {
			q.dailyColumn, q.minuteColumn = "label", "source_ip"
		}
		if dimension == "hostDevice" {
			q.dailyColumn, q.minuteColumn = "device_id", "device_id"
		}
	case "sourceIP", "outbound", "rule":
		q.dimension, _, _ = summaryDimensionParts(dimension)
		column, _ := dimensionColumn(dimension)
		q.dailyFilter, q.minuteFilter = " AND label = ?", column+" = ?"
	default:
		return nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
	return s.summaryBreakdown(q, start, end, device)
}

func summaryDimensionParts(dimension string) (string, string, error) {
	switch dimension {
	case "device":
		return "total", "device_id", nil
	case "sourceIP":
		return "source_ip", "label", nil
	case "host":
		return "source_ip", "secondary_label", nil
	case "outbound":
		return "outbound", "label", nil
	case "rule":
		return "rule", "label", nil
	default:
		return "", "", fmt.Errorf("unsupported dimension %q", dimension)
	}
}

func (s *service) querySummaryProxyStats(dimension, parentLabel, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	// 按来源和主机汇总的日记录没有节点维度，只能使用完整的分钟明细。
	if dimension == "sourceIP" {
		s.trafficMu.RLock()
		defer s.trafficMu.RUnlock()
		incomplete, err := s.hasArchivedMinutes(start, end, device)
		if err != nil {
			return nil, err
		}
		if incomplete {
			return nil, errors.New("所选日期的分钟明细已过期，无法按来源查看节点。请缩短时间范围。")
		}
		return s.queryByFiltersLocked("outbound", "source_ip = ? AND host = ?", []any{parentLabel, host}, start, end, device...)
	}
	if dimension != "outbound" {
		return nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
	d, _, _ := summaryDimensionParts(dimension)
	column, _ := dimensionColumn(dimension)
	return s.summaryBreakdown(breakdown{dimension: d, dailyColumn: "label", minuteColumn: column,
		dailyFilter: " AND label = ? AND secondary_label = ?", minuteFilter: column + " = ? AND host = ?", args: []any{parentLabel, host}}, start, end, device)
}

func (s *service) summaryFallbackStart(start, end int64, device []string) (int64, error) {
	firstDay, err := storage.SummaryScanStart(s.db, start, end, specificDevice(device))
	if !firstDay.Valid {
		return -1, err
	}
	return maxInt64(start, firstDay.Int64), err
}

// Only whole UTC days can be read from traffic_summary. Resolve the two
// edges from the same minute buckets as the detail view.
type summaryWindow struct {
	first, through int64      // complete UTC days, inclusive start and exclusive end
	edges          [][2]int64 // inclusive minute ranges
}

var errPartialArchive = errors.New("所选时段的部分早期记录只保留了整日汇总，无法精确拆分。请扩大时间范围以包含完整的 UTC 日期，或选择较近的日期。")

// Retention can expire only part of a day. A single remaining minute
// does not imply the whole day's detail is still available.
const archivedMinuteDaysFrom = `
	FROM traffic_summary d
	WHERE d.dimension = 'total'
	  AND d.bucket_start BETWEEN ? AND ?
	  AND (? = '' OR d.device_id = ?)
	  AND d.upload + d.download > COALESCE((
		SELECT SUM(a.upload + a.download)
		FROM traffic_aggregated a
		WHERE a.device_id = d.device_id
		  AND a.bucket_start >= d.bucket_start
		  AND a.bucket_start < d.bucket_end
	  ), 0)`

func (s *service) hasArchivedMinutes(start, end int64, device []string) (bool, error) {
	id := specificDevice(device)
	var incomplete bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1`+archivedMinuteDaysFrom+`)`,
		start/summaryBucketSize*summaryBucketSize, end, id, id).Scan(&incomplete)
	return incomplete, err
}

func loadExpiredBefore(db *sql.DB) (int64, error) {
	var value string
	err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'aggregate_expired_before'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}

type archiveSpan struct{ start, end int64 }

func (s *service) archivedMinuteSpans(start, end int64, device []string) ([]archiveSpan, error) {
	expiredBefore, err := loadExpiredBefore(s.db)
	if err != nil {
		return nil, err
	}
	var retentionCutoff int64
	if !s.hubMode {
		nowMS := s.currentTime().UnixMilli()
		retentionMS := int64(s.currentRetentionDays()) * summaryBucketSize
		if nowMS > retentionMS+minuteMS {
			retentionCutoff = (nowMS - retentionMS - 1) / minuteMS * minuteMS
		}
	}
	localID := localDeviceID(s.deviceID)
	id := specificDevice(device)
	rows, err := s.db.Query(`
		SELECT d.device_id, d.bucket_start, (
			SELECT MIN(a.bucket_start)
			FROM traffic_aggregated a
			WHERE a.device_id = d.device_id
			  AND a.bucket_start >= d.bucket_start
			  AND a.bucket_start < d.bucket_end
		)`+archivedMinuteDaysFrom+` ORDER BY d.bucket_start ASC, d.device_id ASC`,
		start/summaryBucketSize*summaryBucketSize, end, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var spans []archiveSpan
	for rows.Next() {
		var deviceID string
		var dayStart int64
		var minBucketStart sql.NullInt64
		if err := rows.Scan(&deviceID, &dayStart, &minBucketStart); err != nil {
			return nil, err
		}
		dayEnd := dayStart + summaryBucketSize
		spanEnd := dayEnd
		if expiredBefore > dayStart && (!s.hubMode || deviceID == localID || expiredBefore >= dayEnd) {
			spanEnd = minInt64(dayEnd, expiredBefore)
		} else {
			// 旧库和远端设备的日内缺口只能根据该设备保留的分钟推断。
			if minBucketStart.Valid && minBucketStart.Int64 > dayStart && minBucketStart.Int64 < spanEnd {
				spanEnd = minBucketStart.Int64
			}
			if !s.hubMode && retentionCutoff > dayStart && retentionCutoff < spanEnd {
				spanEnd = retentionCutoff
			}
		}
		if spanEnd > dayStart {
			spans = append(spans, archiveSpan{start: dayStart, end: spanEnd})
		}
	}
	return spans, rows.Err()
}

func (s *service) summaryWindow(start, end int64, device []string) (summaryWindow, error) {
	const day = summaryBucketSize
	lo, hi := start/minuteMS*minuteMS, end/minuteMS*minuteMS+minuteMS
	first, through := (lo+day-1)/day*day, hi/day*day
	w := summaryWindow{first: first, through: through}
	if lo < first {
		w.edges = append(w.edges, [2]int64{lo, minInt64(hi, first) - 1})
	}
	if through < hi && through >= first {
		w.edges = append(w.edges, [2]int64{through, hi - 1})
	}
	for _, edge := range w.edges {
		incomplete, err := s.hasArchivedMinutes(edge[0], edge[1], device)
		if err != nil {
			return w, err
		}
		if incomplete {
			return w, errPartialArchive
		}
	}
	return w, nil
}
