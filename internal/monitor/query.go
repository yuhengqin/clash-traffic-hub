package monitor

import (
	"context"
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
	Interrupted        bool   `json:"interrupted,omitempty"`
	MissingSourceBytes int64  `json:"missingSourceBytes,omitempty"`
	Coverage           string `json:"coverage,omitempty"`
	Precision          string `json:"precision,omitempty"`
	Inexact            bool   `json:"inexact,omitempty"`
	NoDetails          bool   `json:"noDetails,omitempty"`
	Archived           bool   `json:"archived,omitempty"`
	ArchivedUpload     int64  `json:"archivedUpload,omitempty"`
	ArchivedDownload   int64  `json:"archivedDownload,omitempty"`
	Timestamp          int64  `json:"timestamp"`
	Upload             int64  `json:"upload"`
	Download           int64  `json:"download"`
}

type connectionDetail struct {
	RuleGroup     string   `json:"ruleGroup"`
	Providers     []string `json:"providers,omitempty"`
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

func (s *service) queryAggregate(ctx context.Context, dimension string, start, end int64, raw bool, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryByFilters(ctx, column, nil, start, end, device...)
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

// 仅隐藏缺少命中规则的连接。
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

func (s *service) querySubstats(ctx context.Context, dimension, label string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		if !s.currentDomainGroupingEnabled() {
			return nil, errors.New("host substats require domain grouping to be enabled")
		}
		return s.queryByFilters(ctx, "host", pathFilter{s.hostTerm(label)}, start, end, device...)
	}
	return s.queryByFilters(ctx, "host", pathFilter{equal(column, label)}, start, end, device...)
}

func (s *service) queryProxyStats(ctx context.Context, dimension, parentLabel, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	column, err := dimensionColumn(dimension)
	if err != nil {
		return nil, err
	}
	if column == "host" {
		return nil, errors.New("host is not supported for proxy stats")
	}
	return s.queryByFilters(ctx, "outbound", pathFilter{equal(column, parentLabel), equal("host", host)}, start, end, device...)
}

func (s *service) queryByFilters(ctx context.Context, groupColumn string, extraFilter pathFilter, start, end int64, device ...string) ([]aggregatedData, error) {
	q, err := s.readTraffic(ctx, start, end, device)
	if err != nil {
		return nil, err
	}
	defer q.tx.Rollback()
	plan, err := q.selectRange(ctx, start, end, 0, 0)
	if err != nil {
		return nil, err
	}
	merged := make(map[string]*aggregatedData)
	filter, args := extraFilter.sql(device)
	for _, part := range plan.spans {
		items, err := part.group(ctx, groupColumn, filter, args, q.tx)
		if err != nil {
			return nil, err
		}
		mergeAggregatedDataRows(merged, items)
	}
	mergeAggregatedDataRows(merged, q.queryByFiltersFromBuffer(groupColumn, extraFilter))
	return sortedAggregatedDataRows(merged), nil
}

func (q *trafficSnapshot) queryByFiltersFromBuffer(groupColumn string, extraFilter pathFilter) []aggregatedData {
	merged := make(map[string]*aggregatedData)
	for _, entry := range q.entries {
		if !extraFilter.match(entry) {
			continue
		}
		label := aggregateEntryFieldValue(entry, groupColumn)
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

type rankedOutlet struct {
	aggregatedData
	Sources     []usageSlice `json:"sources"`
	SourceCount int          `json:"sourceCount"`
}

// 从相同的选区和快照计算排行与归属，避免借用近 30 天或当前配置推测来源。
func (s *service) outletRanking(ctx context.Context, start, end int64, device string) ([]rankedOutlet, error) {
	q, err := s.readTraffic(ctx, start, end, []string{device})
	if err != nil {
		return nil, err
	}
	defer q.tx.Rollback()
	totals := map[string]*aggregatedData{}
	sources := map[usageKey]int64{}
	_, err = q.walkPaths(ctx, start, end, 0, 0, device, nil, func(e aggregatedEntry, _ bool) error {
		row := totals[e.Outbound]
		if row == nil {
			row = &aggregatedData{Label: e.Outbound}
			totals[e.Outbound] = row
		}
		row.Upload += e.Upload
		row.Download += e.Download
		row.Total += e.Upload + e.Download
		row.Count += e.Count
		sources[outletKey(e, q.route(e.Chains))] += e.Upload + e.Download
		return nil
	})
	if err != nil {
		return nil, err
	}
	byName := map[string][]usageSlice{}
	for key, n := range sources {
		byName[key.name] = append(byName[key.name], key.row(n))
	}
	rows := make([]rankedOutlet, 0, len(totals))
	for _, item := range sortedAggregatedDataRows(totals) {
		items := byName[item.Label]
		rows = append(rows, rankedOutlet{item, topUsage(items), len(items)})
	}
	return rows, nil
}
