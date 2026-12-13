package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxTrendSeries        = 5
	maxGroupedTrendPoints = 10_000
	maxTrendGroups        = 100_000
	maxTrendGroupBytes    = 8 << 20
)

var (
	errTrendPoints = errors.New("分组趋势的时间点过多，请扩大时间间隔或缩短查询范围")
	errTrendGroups = errors.New("分组过多，请缩短查询范围或指定要查看的分组")
)

type trendGrouping struct {
	column  string
	domains bool
	labels  []string
}

type groupedTrend struct {
	Points []trendPoint  `json:"points"`
	Series []trendSeries `json:"series"`
}

type trendSeries struct {
	Label  string       `json:"label"`
	Points []trendPoint `json:"points"`
	Other  bool         `json:"other,omitempty"`
}

func (s *service) parseTrendGrouping(v url.Values) (trendGrouping, error) {
	var group trendGrouping
	if !v.Has("groupBy") && !v.Has("labels") {
		return group, nil
	}
	column, err := dimensionColumn(v.Get("groupBy"))
	if err != nil || column == "source_ip" || len(v["groupBy"]) != 1 {
		return group, errors.New("请选择有效的趋势分组维度")
	}
	if v.Has("dimension") || v.Has("label") {
		return group, errors.New("聚焦单项时不能同时按维度分组")
	}
	if id := v.Get("device"); id != normalizeDeviceQuery(id) || len(v["device"]) > 1 {
		return group, errors.New("请选择有效的设备")
	}
	group.column = column
	group.domains = column == "host" && s.currentDomainGroupingEnabled()
	if !v.Has("labels") {
		return group, nil
	}
	raw := v.Get("labels")
	invalid := errors.New("请指定 1 至 5 个互不重复的有效分组名称")
	if len(v["labels"]) != 1 || len(raw) > 16<<10 || !utf8.ValidString(raw) ||
		json.Unmarshal([]byte(raw), &group.labels) != nil || len(group.labels) < 1 || len(group.labels) > maxTrendSeries {
		return group, invalid
	}
	for i, label := range group.labels {
		if strings.TrimSpace(label) == "" || len(label) > 1024 || strings.ContainsRune(label, 0) ||
			slices.Contains(group.labels[:i], label) || group.hidden(label) {
			return group, invalid
		}
	}
	return group, nil
}

func (g trendGrouping) hidden(label string) bool {
	return g.column == "rule_group" && label == unknownRuleGroup
}

func (s *service) queryGroupedTrend(ctx context.Context, grid trendGrid, group trendGrouping, device ...string) (groupedTrend, error) {
	var result groupedTrend
	if grid.slot(grid.end) >= maxGroupedTrendPoints {
		return result, errTrendPoints
	}
	q, err := s.readTraffic(ctx, grid.start, grid.end, device)
	if err != nil {
		return result, err
	}
	defer q.tx.Rollback()
	selected := specificDevice(device)
	cov, err := grid.prepare(ctx, q, selected)
	if err != nil {
		return result, err
	}
	labels := group.labels
	var other bool
	var rest coverage
	if labels == nil {
		labels, other, rest, err = group.top(ctx, q, grid, selected, cov)
		if err != nil {
			return result, err
		}
	}
	result.Points, err = grid.points(ctx, cov)
	if err != nil {
		return result, err
	}
	result.Series = make([]trendSeries, len(labels), len(labels)+1)
	for i, label := range labels {
		result.Series[i].Label = label
	}
	if other {
		result.Series = append(result.Series, trendSeries{Other: true})
	}
	for i := range result.Series {
		series := &result.Series[i]
		if group.column == "device_id" {
			devices := rest
			if !series.Other {
				devices = coverage{series.Label: cov[series.Label]}
			}
			series.Points, err = grid.points(ctx, devices)
			if err != nil {
				return result, err
			}
		} else {
			series.Points = slices.Clone(result.Points)
		}
	}

	// 全量包含未识别规则，规则系列和“其他”都只累计已识别的规则。
	err = group.walk(ctx, q, grid, selected, true, func(slot int64, label string, up, down int64, unplaced bool) error {
		result.Points[slot].add(up, down, unplaced)
		if group.hidden(label) {
			return nil
		}
		i := slices.Index(labels, label)
		if i < 0 {
			if !other {
				return nil
			}
			i = len(labels)
		}
		result.Series[i].Points[slot].add(up, down, unplaced)
		return nil
	})
	return result, err
}

// 自动选择仅为每个候选项保留一个总量，不为每个标签分配整条时间序列。
func (g trendGrouping) top(ctx context.Context, q *trafficSnapshot, grid trendGrid, device string, cov coverage) ([]string, bool, coverage, error) {
	totals := map[string]int64{}
	names := 0
	err := g.walk(ctx, q, grid, device, false, func(_ int64, label string, up, down int64, _ bool) error {
		if g.hidden(label) {
			return nil
		}
		if _, ok := totals[label]; !ok {
			names += len(label)
			if len(totals) >= maxTrendGroups || names > maxTrendGroupBytes {
				return errTrendGroups
			}
		}
		totals[label] += up + down
		return nil
	})
	if err != nil {
		return nil, false, nil, err
	}
	labels := make([]string, 0, maxTrendSeries)
	active := 0
	for label, total := range totals {
		if total > 0 {
			active++
		}
		labels = keepTop(labels, label, func(a, b string) bool {
			if totals[a] == totals[b] {
				return a < b
			}
			return totals[a] > totals[b]
		})
	}
	other := active > maxTrendSeries
	var rest coverage
	if other && g.column == "device_id" {
		rest = coverage{}
		for id, total := range totals {
			if total > 0 && !slices.Contains(labels, id) {
				rest[id] = cov[id]
			}
		}
	}
	return labels, other, rest, nil
}

// 不随标签数重复查库。自动选择先按名称统计，再按刻度累计指定系列。
// 两轮共用快照与分段，SQL 按字典 ID 合计后再取名称，缓冲增量沿用相同的域名口径。
func (g trendGrouping) walk(ctx context.Context, q *trafficSnapshot, grid trendGrid, device string, bySlot bool, visit func(int64, string, int64, int64, bool) error) error {
	accumulate := func(slot int64, label string, up, down int64, unplaced bool) error {
		if g.domains {
			label = normalizeHost(label)
		}
		return visit(slot, label, up, down, unplaced)
	}
	byDevice := g.column == "device_id"
	for _, part := range grid.plan.spans {
		from, args := part.sourceFor(byDevice)
		if device != "" {
			from += " AND device_id=?"
			args = append(args, device)
		}
		slot, key := "0", "device_id"
		if bySlot {
			slot = "(MAX(bucket_start,?)-?)/?"
			args = append([]any{grid.start, grid.first, grid.bucket}, args...)
		}
		if !byDevice {
			from = "(SELECT bucket_start,path_id,upload,download FROM " + from + ") f JOIN paths p ON p.id=f.path_id"
			key = "p." + pathGroupField(g.column)
		}
		sql := "SELECT " + slot + " AS slot," + key + " AS label,SUM(upload) AS up,SUM(download) AS down FROM " + from + " GROUP BY 1,2"
		if !byDevice {
			sql = "SELECT slot,l.value,up,down FROM (" + sql + ") JOIN labels l ON l.id=label"
		}
		rows, err := q.tx.QueryContext(ctx, sql, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var index, up, down int64
			var label string
			if err := rows.Scan(&index, &label, &up, &down); err != nil {
				rows.Close()
				return err
			}
			if err := accumulate(index, label, up, down, part.unplaced); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i, e := range q.entries {
		if i%256 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if err := accumulate(grid.slot(e.BucketStart), aggregateEntryFieldValue(e, g.column), e.Upload, e.Download, false); err != nil {
			return err
		}
	}
	return ctx.Err()
}
