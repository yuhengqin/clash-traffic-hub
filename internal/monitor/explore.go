package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

// 所有公开维度先转为白名单列名，不从查询参数拼接 SQL。
type queryCondition struct {
	Field   string   `json:"field"`
	Values  []string `json:"values"`
	Exclude bool     `json:"exclude"`
}
type pathGroup struct {
	Field  string   `json:"field"`
	Name   string   `json:"name"`
	Values []string `json:"values"`
}
type exploreSpec struct {
	Conditions []queryCondition `json:"conditions"`
	Groups     []pathGroup      `json:"groups"`
	Compare    string           `json:"compare"`
}

type pathSelector struct {
	zone   *time.Location
	filter pathFilter
	extra  []queryCondition
	groups []pathGroup
}

func parseExplore(raw string) (pathSelector, string, error) {
	var selector pathSelector
	var spec exploreSpec
	invalid := errors.New("请检查筛选字段、分组和比较时段")
	if raw != "" {
		d := json.NewDecoder(strings.NewReader(raw))
		d.DisallowUnknownFields()
		if !strings.HasPrefix(strings.TrimSpace(raw), "{") || len(raw) > 16384 || d.Decode(&spec) != nil || d.Decode(new(json.RawMessage)) != io.EOF {
			return selector, "", invalid
		}
	}
	if spec.Compare != "" && spec.Compare != "previous" && spec.Compare != "week" && spec.Compare != "none" {
		return selector, "", invalid
	}
	if len(spec.Conditions) > 24 || len(spec.Groups) > 32 {
		return selector, "", invalid
	}
	valid := func(names []string) bool {
		if len(names) == 0 || len(names) > 64 {
			return false
		}
		for _, v := range names {
			if v == "" || strings.TrimSpace(v) != v || len(v) > 512 || strings.ContainsRune(v, 0) {
				return false
			}
		}
		return true
	}
	for _, c := range spec.Conditions {
		if !valid(c.Values) {
			return selector, "", invalid
		}
		if c.Field == "provider" || c.Field == "node" || c.Field == "route" {
			if c.Field == "route" {
				for _, v := range c.Values {
					if v != "proxy" && v != "direct" && v != "unknown" {
						return selector, "", invalid
					}
				}
			}
			selector.extra = append(selector.extra, c)
			continue
		}
		column := c.Field
		if column == "hostExact" {
			column = "host"
		}
		col, err := dimensionColumn(column)
		if err != nil || col == "device_id" {
			return selector, "", invalid
		}
		selector.filter = append(selector.filter, pathTerm{column: col, values: c.Values, exclude: c.Exclude, suffix: c.Field == "host"})
	}
	used := map[[2]string]bool{}
	for _, g := range spec.Groups {
		if g.Field != "process" && g.Field != "host" || !valid(g.Values) || !valid([]string{g.Name}) {
			return selector, "", invalid
		}
		for _, v := range g.Values {
			k := [2]string{g.Field, v}
			if used[k] {
				return selector, "", invalid
			}
			used[k] = true
		}
	}
	selector.groups = spec.Groups
	return selector, spec.Compare, nil
}

func routeType(e aggregatedEntry, r trafficRoute) string {
	if e.Outbound == "Unknown" || e.Outbound == "" && len(r.Nodes) == 0 {
		return "unknown"
	}
	if strings.EqualFold(e.Outbound, directOutboundName) {
		return "direct"
	}
	for _, hop := range r.Nodes {
		if strings.EqualFold(hop, directOutboundName) {
			return "direct"
		}
	}
	return "proxy"
}

// 来源缺失时，包含和排除都不能判为匹配。其他条件不符的行不计入未知用量。
func (s pathSelector) matchRoute(e aggregatedEntry, r trafficRoute) (bool, bool) {
	missing := false
	for _, term := range s.extra {
		if term.Field == "provider" && len(r.Providers) == 0 && routeType(e, r) != "direct" {
			missing = true
			continue
		}
		matched := false
		for _, v := range term.Values {
			switch term.Field {
			case "route":
				matched = routeType(e, r) == v
			case "node":
				matched = e.Outbound == v || containsString(r.Nodes, v)
			case "provider":
				matched = containsString(r.Providers, v)
			}
			if matched {
				break
			}
		}
		if matched == term.Exclude {
			return false, false
		}
	}
	return !missing, missing
}

// 过滤始终使用原始名称。显示分组重叠时，更具体的域名后缀优先。
func (s pathSelector) group(e *aggregatedEntry) {
	proc, host, best := e.Process, e.Host, 0
	for _, g := range s.groups {
		for _, v := range g.Values {
			if g.Field == "process" && e.Process == v {
				proc = g.Name
			}
			if g.Field == "host" && len(v) > best && (v == e.Host || strings.HasSuffix(e.Host, "."+v)) {
				host, best = g.Name, len(v)
			}
		}
	}
	e.Process, e.Host = proc, host
}

type pathKey struct {
	Device   string `json:"device"`
	Process  string `json:"process"`
	Host     string `json:"host"`
	Outbound string `json:"outbound"`
	Rule     string `json:"rule"`
	Provider string `json:"provider"`
}
type pathUsage struct {
	pathKey
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
}

func (p pathUsage) total() int64 { return p.Upload + p.Download }

type comparisonRow struct {
	Label    string `json:"label"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Previous int64  `json:"previous"`
}
type exploreResult struct {
	UTC                 bool                       `json:"utc,omitempty"`
	Interrupted         bool                       `json:"interrupted"`
	MissingSource       int64                      `json:"missingSourceBytes"`
	PreviousMissing     int64                      `json:"previousMissingBytes"`
	PreviousInterrupted bool                       `json:"previousInterrupted"`
	Start               int64                      `json:"start"`
	End                 int64                      `json:"end"`
	Bucket              int64                      `json:"bucket"`
	Coverage            string                     `json:"coverage"`
	Pending             bool                       `json:"pending"`
	Inexact             bool                       `json:"inexact"`
	Expired             bool                       `json:"expired"`
	Upload              int64                      `json:"upload"`
	Download            int64                      `json:"download"`
	Unplaced            int64                      `json:"unplaced"`
	Previous            *int64                     `json:"previous"`
	CompareStart        int64                      `json:"compareStart"`
	Points              []trendPoint               `json:"points"`
	Ranks               map[string][]comparisonRow `json:"ranks"`
	Paths               []pathUsage                `json:"paths"`
}

var exploreFields = []string{"device", "process", "host", "outbound", "rule", "provider"}

func (s *service) handleExplore(r *http.Request) trafficResult {
	start, end, err := parseTimeRange(r)
	id := r.URL.Query().Get("device")
	if id == "all" {
		id = ""
	}
	if err != nil || id != normalizeDeviceQuery(id) || start%minuteMS != 0 || end > 253402300799999 || end-start >= 366*summaryBucketSize {
		return trafficResult{400, errors.New("请选择有效设备和一年以内的分钟范围")}
	}
	spec, compare, err := parseExplore(r.URL.Query().Get("spec"))
	if err != nil {
		return trafficResult{400, err}
	}
	spec.zone, err = queryZone(r.URL.Query().Get("zone"))
	if err != nil {
		return trafficResult{400, errors.New("请选择有效时区")}
	}
	// 只比较完整分钟，避免把正在增长的一分钟与已经结束的一分钟直接相比。
	end = min(end/minuteMS*minuteMS+minuteMS, s.currentTime().UnixMilli()/minuteMS*minuteMS)
	if end <= start {
		return trafficResult{400, errors.New("选区还没有已结束的分钟，请稍后再试或扩大范围")}
	}
	length := end - start
	before := start - length
	if compare == "week" {
		if length > 7*summaryBucketSize {
			return trafficResult{400, errors.New("与上周比较时请选择七天以内的时段")}
		}
		before = start - 7*summaryBucketSize
	}
	if compare == "none" || before <= 0 {
		before = 0
	}
	data, err := s.explore(r.Context(), id, start, end, before, spec)
	if err != nil {
		return trafficResult{500, errors.New("无法读取联合统计，请稍后重试")}
	}
	return trafficResult{200, data}
}

func (s *service) explore(ctx context.Context, device string, start, end, before int64, spec pathSelector) (exploreResult, error) {
	u := exploreResult{Start: start, End: end, CompareStart: before, Paths: []pathUsage{}, Ranks: map[string][]comparisonRow{}}
	lo := start
	if before > 0 {
		lo = before
	}
	q, err := s.readTraffic(ctx, lo, end-1, []string{device})
	if err != nil {
		return u, err
	}
	defer q.tx.Rollback()
	u.Pending, err = q.awaitingUpload(ctx, device)
	if err != nil {
		return u, err
	}
	cov, err := q.observedRange(ctx, start, end-1, device)
	if err != nil {
		return u, err
	}
	u.Coverage = cov.status(start, end, q.limits.Day)
	gaps, err := q.interruptions(ctx, start, end, device)
	if err != nil {
		return u, err
	}
	u.Interrupted = len(gaps) > 0
	u.Expired = start < q.limits.Day
	duration := end - start
	switch {
	case duration > 7*summaryBucketSize || start < q.limits.Hour:
		u.Bucket = summaryBucketSize
	case duration > summaryBucketSize || start < q.limits.Minute:
		u.Bucket = hourMS
	case duration > 3*hourMS:
		u.Bucket = 10 * minuteMS
	default:
		u.Bucket = minuteMS
	}
	grid := newTrendGrid(start, end-1, u.Bucket, 0, end-1)
	if u.Bucket == summaryBucketSize {
		u.UTC = start < q.limits.Hour || spec.zone == nil
		if !u.UTC {
			grid = grid.calendar(spec.zone)
		}
	}
	grid.plan.limits = q.limits
	u.Points, err = grid.points(ctx, cov)
	if err != nil {
		return u, err
	}
	type totals struct{ Upload, Download int64 }
	paths := map[pathKey]totals{}
	byField := map[string]map[string]*comparisonRow{}
	for _, field := range exploreFields {
		byField[field] = map[string]*comparisonRow{}
	}
	var prior int64
	visit := func(previous bool) func(aggregatedEntry, bool) error {
		return func(e aggregatedEntry, unplaced bool) error {
			route := q.route(e.Chains)
			ok, missing := spec.matchRoute(e, route)
			if missing {
				if previous {
					u.PreviousMissing += e.Upload + e.Download
				} else {
					u.MissingSource += e.Upload + e.Download
					if !unplaced {
						u.Points[grid.slot(e.BucketStart)].MissingSourceBytes += e.Upload + e.Download
					}
				}
			}
			if !ok {
				return nil
			}
			spec.group(&e)
			provider := strings.Join(route.Providers, " → ")
			if provider == "" {
				provider = "Unknown"
			}
			names := [6]string{e.DeviceID, e.Process, e.Host, e.Outbound, e.RuleGroup, provider}
			for i, field := range exploreFields {
				name := names[i]
				row := byField[field][name]
				if row == nil {
					row = &comparisonRow{Label: name}
					byField[field][name] = row
				}
				if previous {
					row.Previous += e.Upload + e.Download
				} else {
					row.Upload += e.Upload
					row.Download += e.Download
				}
			}
			if previous {
				prior += e.Upload + e.Download
				return nil
			}
			u.Upload += e.Upload
			u.Download += e.Download
			if unplaced {
				u.Unplaced += e.Upload + e.Download
			} else {
				p := &u.Points[grid.slot(e.BucketStart)]
				p.Upload += e.Upload
				p.Download += e.Download
			}
			key := pathKey{e.DeviceID, e.Process, e.Host, e.Outbound, e.RuleGroup, provider}
			entry := paths[key]
			entry.Upload += e.Upload
			entry.Download += e.Download
			paths[key] = entry
			return nil
		}
	}
	plan, err := q.walkGrid(ctx, grid, device, spec.filter, visit(false))
	if err != nil {
		return u, err
	}
	u.Inexact = len(plan.missing) > 0
	grid.plan = plan
	grid.markArchives(u.Points)
	if before > 0 && !u.Interrupted && u.MissingSource == 0 && !u.Pending && u.Coverage == "observed" && !u.Inexact {
		until := before + duration
		c, err := q.observedRange(ctx, before, until-1, device)
		if err != nil {
			return u, err
		}
		prevGaps, err := q.interruptions(ctx, before, until, device)
		if err != nil {
			return u, err
		}
		u.PreviousInterrupted = len(prevGaps) > 0
		if !u.PreviousInterrupted && c.status(before, until, q.limits.Day) == "observed" && sameDevices(c, cov) {
			prev, err := q.selectRange(ctx, before, until-1, 0, 0)
			if err != nil {
				return u, err
			}
			if len(prev.missing) == 0 {
				if _, err = q.walkPaths(ctx, before, until-1, 0, 0, device, spec.filter, visit(true)); err != nil {
					return u, err
				}
				if u.PreviousMissing == 0 {
					u.Previous = &prior
				}
			}
		}
	}
	for field, items := range byField {
		out := make([]comparisonRow, 0, min(100, len(items)))
		for _, row := range items {
			if u.Previous == nil {
				row.Previous = 0
			}
			if row.Upload+row.Download == 0 && row.Previous == 0 {
				continue
			}
			out = keepTop(out, *row, func(a, b comparisonRow) bool {
				if a.Upload+a.Download == b.Upload+b.Download {
					return a.Label < b.Label
				}
				return a.Upload+a.Download > b.Upload+b.Download
			})
		}
		u.Ranks[field] = out
	}
	u.Paths = make([]pathUsage, 0, min(len(paths), 20))
	for key, amount := range paths {
		path := pathUsage{key, amount.Upload, amount.Download}
		u.Paths = keepTop(u.Paths, path, func(a, b pathUsage) bool {
			if a.total() == b.total() {
				return lessPath(a.pathKey, b.pathKey)
			}
			return a.total() > b.total()
		})
	}
	return u, nil
}

// 上限很小，按名次插入固定容量的结果。避免复制、排序和长期持有整张路径表。
func keepTop[T any](out []T, x T, less func(T, T) bool) []T {
	i := sort.Search(len(out), func(i int) bool { return less(x, out[i]) })
	if i >= cap(out) {
		return out
	}
	if len(out) == cap(out) {
		out = out[:len(out)-1]
	}
	return slices.Insert(out, i, x)
}

func sameDevices(a, b coverage) bool {
	if len(a) != len(b) {
		return false
	}
	for id := range a {
		if _, ok := b[id]; !ok {
			return false
		}
	}
	return true
}
func lessPath(a, b pathKey) bool {
	x := [6]string{a.Device, a.Process, a.Host, a.Outbound, a.Rule, a.Provider}
	y := [6]string{b.Device, b.Process, b.Host, b.Outbound, b.Rule, b.Provider}
	for i, v := range x {
		if v != y[i] {
			return v < y[i]
		}
	}
	return false
}
