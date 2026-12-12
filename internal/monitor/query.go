package monitor

import (
	"errors"
	"net"
	"sort"
	"strings"
)

type aggregatedData struct {
	Label    string `json:"label"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Count    int64  `json:"count"`
}

type trendPoint struct {
	Archived         bool  `json:"archived,omitempty"`
	ArchivedUpload   int64 `json:"archivedUpload,omitempty"`
	ArchivedDownload int64 `json:"archivedDownload,omitempty"`
	Timestamp        int64 `json:"timestamp"`
	Upload           int64 `json:"upload"`
	Download         int64 `json:"download"`
}

type connectionDetail struct {
	DeviceID      string   `json:"deviceId"`
	DestinationIP string   `json:"destinationIP"`
	SourceIP      string   `json:"sourceIP"`
	Process       string   `json:"process"`
	Outbound      string   `json:"outbound"`
	Chains        []string `json:"chains"`
	Upload        int64    `json:"upload"`
	Download      int64    `json:"download"`
	Total         int64    `json:"total"`
	Count         int64    `json:"count"`
}

// 对常见的多级后缀保留站点名。其余域名按最后两段分组。
func normalizeHost(host string) string {
	// Strip port if present (e.g. "example.com:443").
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Return bare IPs unchanged.
	if net.ParseIP(host) != nil {
		return host
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	suffix := strings.Join(parts[len(parts)-2:], ".")
	switch strings.ToLower(suffix) {
	case "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn", "ac.cn", "com.hk", "com.tw",
		"co.uk", "org.uk", "ac.uk", "gov.uk", "co.jp", "ne.jp", "com.au", "net.au", "co.nz", "com.sg", "co.kr":
		return parts[len(parts)-3] + "." + suffix
	}
	return suffix
}

func (s *service) queryAggregate(dimension string, start, end int64, raw bool, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryByFilters(column, "", nil, start, end, device...)
	if err != nil {
		return nil, err
	}
	if column == "host" && !raw && s.currentDomainGroupingEnabled() {
		rows = groupHostRows(rows)
	}
	if column == "rule_group" {
		rows = hideUnknownRuleGroup(rows)
	}
	return rows, nil
}

// hideUnknownRuleGroup drops rows whose matched rule was never recorded
// (legacy data and connections without rule info) from the 规则 view. A real
// catch-all MATCH rule is labelled "match" and is still shown.
func hideUnknownRuleGroup(rows []aggregatedData) []aggregatedData {
	out := make([]aggregatedData, 0, len(rows))
	for _, row := range rows {
		if row.Label != unknownRuleGroup {
			out = append(out, row)
		}
	}
	return out
}

func groupHostRows(rows []aggregatedData) []aggregatedData {
	merged := make(map[string]*aggregatedData, len(rows))
	for _, row := range rows {
		key := normalizeHost(row.Label)
		existing, ok := merged[key]
		if !ok {
			copyRow := row
			copyRow.Label = key
			merged[key] = &copyRow
			continue
		}
		existing.Upload += row.Upload
		existing.Download += row.Download
		existing.Total += row.Total
		existing.Count += row.Count
	}
	return sortedAggregatedDataRows(merged)
}

// hostFilterArgs returns a SQL filter and args for matching a host column.
// When domain grouping is enabled, expands a normalized host to also match subdomains via LIKE.
func (s *service) hostFilterArgs(host string) (string, []any) {
	if s.currentDomainGroupingEnabled() {
		return "(host = ? OR host LIKE ?)", []any{host, "%." + host}
	}
	return "host = ?", []any{host}
}

func (s *service) querySubstats(dimension, label string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		if !s.currentDomainGroupingEnabled() {
			return nil, errors.New("host substats require domain grouping to be enabled")
		}
		hostFilter, hostArgs := s.hostFilterArgs(label)
		return s.queryByFilters("host", hostFilter, hostArgs, start, end, device...)
	}
	return s.queryByFilters("host", column+" = ?", []any{label}, start, end, device...)
}

func (s *service) queryProxyStats(dimension, parentLabel, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		return nil, errors.New("host is not supported for proxy stats")
	}
	return s.queryByFilters("outbound", column+" = ? AND host = ?", []any{parentLabel, host}, start, end, device...)
}

func (s *service) queryByFilters(groupColumn, extraFilter string, extraArgs []any, start, end int64, device ...string) ([]aggregatedData, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	return s.queryByFiltersLocked(groupColumn, extraFilter, extraArgs, start, end, device...)
}

func (s *service) queryByFiltersLocked(groupColumn, extraFilter string, extraArgs []any, start, end int64, device ...string) ([]aggregatedData, error) {

	merged := make(map[string]*aggregatedData)

	filter, args := deviceFilter(device, extraFilter, extraArgs)
	items, err := s.queryByFiltersFromAggregates(groupColumn, filter, args, start, end)
	if err != nil {
		return nil, err
	}
	mergeAggregatedDataRows(merged, items)

	mergeAggregatedDataRows(merged, s.queryByFiltersFromBuffer(groupColumn, extraFilter, extraArgs, start, end, device...))

	return sortedAggregatedDataRows(merged), nil
}

func (s *service) queryByFiltersFromAggregates(groupColumn, extraFilter string, extraArgs []any, start, endExclusive int64) ([]aggregatedData, error) {
	if start < 0 || start > endExclusive {
		return []aggregatedData{}, nil
	}
	return s.queryByFiltersFromTable(
		"traffic_aggregated",
		"bucket_end > ? AND bucket_start BETWEEN ? AND ?",
		[]any{start, start - minuteMS + 1, endExclusive},
		groupColumn,
		extraFilter,
		extraArgs,
		"COALESCE(SUM(count), 0)",
	)
}

func (s *service) queryByFiltersFromBuffer(groupColumn, extraFilter string, extraArgs []any, start, end int64, device ...string) []aggregatedData {
	if !s.includesLocalDevice(device) {
		return nil
	}
	items := s.snapshotAggregateEntries(func(entry *aggregatedEntry) bool {
		return aggregateEntryOverlapsRange(*entry, start, end)
	})

	merged := make(map[string]*aggregatedData)
	for _, entry := range items {
		if !matchesAggregateEntryFilters(entry, extraFilter, extraArgs) {
			continue
		}
		label := aggregateEntryFieldValue(entry, groupColumn)
		if label == "" {
			continue
		}
		row, ok := merged[label]
		if !ok {
			row = &aggregatedData{Label: label}
			merged[label] = row
		}
		row.Upload += entry.Upload
		row.Download += entry.Download
		row.Total += entry.Upload + entry.Download
		row.Count += entry.Count
	}

	return sortedAggregatedDataRows(merged)
}

func (s *service) queryByFiltersFromTable(table, timeFilter string, timeArgs []any, groupColumn, extraFilter string, extraArgs []any, countExpr string) ([]aggregatedData, error) {
	fromClause := table
	// Unfiltered GROUP BY over traffic_aggregated: without a hint the planner
	// picks a covering scan of the single-column dimension index, which touches
	// every row and makes query time proportional to the whole table. Forcing the
	// bucket index bounds the scan to the requested time range (e.g. ~35x faster
	// for a 7-day view on a 1M+ row table).
	if table == "traffic_aggregated" {
		switch extraFilter {
		case "":
			fromClause += " INDEXED BY idx_traffic_aggregated_bucket"
		case "device_id = ?":
			fromClause += " INDEXED BY idx_traffic_aggregated_device_bucket"
		}
	}
	base := `
		SELECT ` + groupColumn + ` AS label,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       ` + countExpr + ` AS count
		FROM ` + fromClause + `
		WHERE ` + timeFilter

	args := append([]any{}, timeArgs...)
	if extraFilter != "" {
		base += " AND " + extraFilter
		args = append(args, extraArgs...)
	}
	base += `
		GROUP BY ` + groupColumn + `
		ORDER BY total DESC, label ASC
	`

	rows, err := s.db.Query(base, args...)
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

func mergeAggregatedDataRows(target map[string]*aggregatedData, items []aggregatedData) {
	for _, item := range items {
		existing, ok := target[item.Label]
		if !ok {
			copyItem := item
			target[item.Label] = &copyItem
			continue
		}
		existing.Upload += item.Upload
		existing.Download += item.Download
		existing.Total += item.Total
		existing.Count += item.Count
	}
}

func sortedAggregatedDataRows(items map[string]*aggregatedData) []aggregatedData {
	results := make([]aggregatedData, 0, len(items))
	for _, item := range items {
		results = append(results, *item)
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Total == results[j].Total {
			return results[i].Label < results[j].Label
		}
		return results[i].Total > results[j].Total
	})
	return results
}
