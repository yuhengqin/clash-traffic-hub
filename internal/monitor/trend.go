package monitor

import (
	"errors"
	"strings"
)

type trendFilter struct {
	summary                                   bool
	offset                                    int64
	deviceID                                  string
	minuteFilter, dailyDimension, dailyFilter string
	args                                      []any
}

func (s *service) trendScope(dimension, label string, summary bool) (trendFilter, error) {
	q := trendFilter{summary: summary, dailyDimension: "total"}
	if dimension == "" && label == "" {
		return q, nil
	}
	if dimension == "" || label == "" {
		return q, errors.New("请选择要查看的分组")
	}
	column, err := dimensionColumn(dimension)
	if err != nil {
		return q, err
	}
	q.minuteFilter, q.args = column+" = ?", []any{label}
	if dimension == "device" {
		q.deviceID = label
	}
	if column == "host" {
		q.minuteFilter, q.args = s.hostFilterArgs(label)
	}
	if summary {
		d, field, err := summaryDimensionParts(dimension)
		if err != nil {
			return q, err
		}
		q.dailyDimension, q.dailyFilter = d, strings.ReplaceAll(q.minuteFilter, column, field)
	}
	return q, nil
}

type trendDay struct {
	device string
	start  int64
}

func (s *service) queryTrend(start, end, bucket int64, scope trendFilter, device ...string) ([]trendPoint, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	// Align to the dashboard's civil clock. A partial first bucket is labelled
	// with the requested start, and a partial last bucket still gets a point.
	first := start - ((start%bucket + scope.offset%bucket + bucket) % bucket)
	points := make([]trendPoint, (end-first)/bucket+1)
	for i := range points {
		points[i].Timestamp = maxInt64(start, first+int64(i)*bucket)
	}
	add := func(at, up, down int64) {
		p := &points[(maxInt64(start, at)-first)/bucket]
		p.Upload += up
		p.Download += down
	}
	// Rebucket minutes instead of moving UTC rollups to local midnight.
	// Historical totals whose minutes expired are reconciled per device/day.
	var w summaryWindow
	var err error
	dayKeys, groupBy := "'', 0", "slot"
	coverageDevice := device
	if scope.deviceID != "" && specificDevice(device) == "" {
		coverageDevice = []string{scope.deviceID}
	}
	if scope.summary {
		w, err = s.summaryWindow(start, end, coverageDevice)
		if err != nil {
			return nil, err
		}
		dayKeys = "device_id, (bucket_start/86400000)*86400000 AS utc_day"
		groupBy = "device_id, utc_day, slot"
	} else {
		archivedDays, err := s.archivedMinuteDays(start, end, coverageDevice)
		if err != nil {
			return nil, err
		}
		for _, dayStart := range archivedDays {
			dayEnd := dayStart + summaryBucketSize
			for i := range points {
				pStart := points[i].Timestamp
				pEnd := end + 1
				if i+1 < len(points) {
					pEnd = points[i+1].Timestamp
				}
				if pStart < dayEnd && pEnd > dayStart {
					points[i].Archived = true
				}
			}
		}
	}
	filter, args := deviceFilter(device, scope.minuteFilter, scope.args)
	if filter != "" {
		filter = " AND " + filter
	}
	rows, err := s.db.Query(`
		SELECT `+dayKeys+`,
			(MAX(bucket_start, ?) - ?) / ? AS slot, SUM(upload), SUM(download)
		FROM traffic_aggregated
		WHERE bucket_end > ? AND bucket_start BETWEEN ? AND ?`+filter+`
		GROUP BY `+groupBy, append([]any{start, first, bucket, start, start - minuteMS + 1, end}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	minutes := make(map[trendDay]trendPoint)
	for rows.Next() {
		var key trendDay
		var slot, up, down int64
		if err := rows.Scan(&key.device, &key.start, &slot, &up, &down); err != nil {
			return nil, err
		}
		add(first+slot*bucket, up, down)
		if scope.summary {
			total := minutes[key]
			total.Upload += up
			total.Download += down
			minutes[key] = total
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if scope.summary && w.first < w.through {
		filter, args = deviceFilter(device, scope.dailyFilter, scope.args)
		if filter != "" {
			filter = " AND " + filter
		}
		days, err := s.db.Query(`
			SELECT device_id,bucket_start,SUM(upload),SUM(download) FROM traffic_summary
			WHERE dimension=? AND bucket_start>=? AND bucket_start<?`+filter+`
			GROUP BY device_id,bucket_start`, append([]any{scope.dailyDimension, w.first, w.through}, args...)...)
		if err != nil {
			return nil, err
		}
		defer days.Close()
		for days.Next() {
			var key trendDay
			var up, down int64
			if err := days.Scan(&key.device, &key.start, &up, &down); err != nil {
				return nil, err
			}
			up -= minutes[key].Upload
			down -= minutes[key].Download
			if up < 0 || down < 0 {
				return nil, errors.New("历史汇总与分钟记录不一致，无法显示准确走势")
			}
			if up != 0 || down != 0 {
				// Keep complete UTC days in the total, but separate the portion
				// that cannot be assigned to an exact slot on the local chart.
				add(key.start, up, down)
				slot := (key.start - first) / bucket
				p := &points[slot]
				if bucket < summaryBucketSize || first+(slot+1)*bucket < key.start+summaryBucketSize {
					p.Archived = true
					p.ArchivedUpload += up
					p.ArchivedDownload += down
				}
			}
		}
		if err := days.Err(); err != nil {
			return nil, err
		}
	}
	if s.includesLocalDevice(device) {
		for _, entry := range s.aggregateBuffer {
			if aggregateEntryOverlapsRange(*entry, start, end) && matchesAggregateEntryFilters(*entry, scope.minuteFilter, scope.args) {
				add(entry.BucketStart, entry.Upload, entry.Download)
			}
		}
	}
	return points, nil
}
