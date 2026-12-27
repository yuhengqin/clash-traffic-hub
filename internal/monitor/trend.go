package monitor

import (
	"context"
	"errors"
	"math/bits"
	"sort"
	"time"
)

type trendFilter struct {
	calendar bool
	offset   int64
	zone     *time.Location
	deviceID string
	filter   pathFilter
}

func (s *service) trendScope(dimension, label string, _ bool) (trendFilter, error) {
	var q trendFilter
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
	q.filter = pathFilter{equal(column, label)}
	if dimension == "device" {
		q.deviceID = label
	}
	if column == "host" {
		q.filter = pathFilter{s.hostTerm(label)}
	}
	return q, nil
}

var errRange = errors.New("查询范围无效，请选择四年以内的区间")

// 分组和总量共用选区、刻度与归档边界。首尾两格按实际查询时段截断。
type trendGrid struct {
	start, end, first, bucket, now int64
	plan                           selection
	cuts                           []int64
}

func newTrendGrid(start, end, bucket, offset, now int64) trendGrid {
	first := start - ((start%bucket + offset%bucket + bucket) % bucket)
	return trendGrid{start: start, end: end, first: first, bucket: bucket, now: now}
}

func queryZone(name string) (*time.Location, error) {
	if name == "" {
		return nil, nil
	}
	if len(name) > 100 || name == "Local" {
		return nil, errRange
	}
	return time.LoadLocation(name)
}

// 固定长度的日、周沿用常规聚合。跨夏令时才按当地日历逐格划分。
func (g trendGrid) calendar(loc *time.Location) trendGrid {
	if loc == nil || (g.bucket != summaryBucketSize && g.bucket != 7*summaryBucketSize) || g.end-g.start > 1462*summaryBucketSize || g.start < 0 || g.end > 253402300799999 {
		return g
	}
	t := time.UnixMilli(g.start).In(loc)
	y, m, d := t.Date()
	step := int(g.bucket / summaryBucketSize)
	if step == 7 {
		d -= (int(t.Weekday()) + 6) % 7
	}
	var cuts []int64
	fixed := true
	for ; ; d += step {
		at := dayStart(y, m, d, loc).UnixMilli()
		if at > g.end {
			break
		}
		if len(cuts) > 0 {
			if at <= cuts[len(cuts)-1] {
				continue
			}
			if at-cuts[len(cuts)-1] != g.bucket {
				fixed = false
			}
		}
		cuts = append(cuts, at)
	}
	if len(cuts) > 0 {
		g.first = cuts[0]
		if !fixed || g.end-g.first >= int64(len(cuts))*g.bucket {
			g.cuts = cuts
		}
	}
	return g
}

// 偏移不变的连续刻度共用一次 SQL。变长的单个刻度独立聚合，避免多出第 25 小时。
func (g trendGrid) origin(at int64) int64 {
	if g.cuts == nil {
		return g.first
	}
	slot := g.slot(at)
	return g.cuts[slot] - slot*g.bucket
}

func (g trendGrid) slotSQL(part segment) (string, []any) {
	if g.cuts != nil && g.slot(part.lo) == g.slot(part.hi-1) {
		return "?", []any{g.slot(part.lo)}
	}
	return "(MAX(bucket_start,?)-?)/?", []any{g.start, g.origin(part.lo), g.bucket}
}

func (g trendGrid) slot(at int64) int64 {
	if g.cuts != nil {
		return int64(max(0, sort.Search(len(g.cuts), func(i int) bool { return g.cuts[i] > at })-1))
	}
	return (max(g.start, at) - g.first) / g.bucket
}

func (g *trendGrid) prepare(ctx context.Context, q *trafficSnapshot, selected string) (coverage, error) {
	plan, err := q.selectGrid(ctx, *g)
	if err != nil {
		return nil, err
	}
	g.plan = plan
	return q.observedRange(ctx, g.start, g.end, selected)
}

func (g trendGrid) points(ctx context.Context, cov coverage) ([]trendPoint, error) {
	points := make([]trendPoint, g.slot(g.end)+1)
	for i := range points {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p := &points[i]
		p.Timestamp = max(g.start, g.first+int64(i)*g.bucket)
		hi := min(g.end+1, g.first+int64(i+1)*g.bucket, g.now+1)
		if g.cuts != nil {
			p.Timestamp = max(g.start, g.cuts[i])
			hi = min(g.end+1, g.now+1)
			if i+1 < len(g.cuts) {
				hi = min(hi, g.cuts[i+1])
			}
		}
		if hi <= p.Timestamp {
			p.Coverage = "future"
			continue
		}
		p.Coverage = cov.status(p.Timestamp, hi, g.plan.limits.Day)
		p.NoDetails = p.Timestamp < g.plan.limits.Minute
		switch {
		case p.Timestamp < g.plan.limits.Hour:
			p.Precision = "day"
		case p.NoDetails:
			p.Precision = "hour"
		default:
			p.Precision = "minute"
		}
	}
	g.markArchives(points)
	return points, nil
}

func (g trendGrid) markArchives(points []trendPoint) {
	mark := func(part segment, inexact bool) {
		for i := g.slot(part.lo); i <= g.slot(min(g.end, part.hi-1)); i++ {
			points[i].Archived = true
			points[i].Inexact = inexact || points[i].Inexact
		}
	}
	for _, gap := range g.plan.missing {
		mark(gap, true)
	}
	for _, part := range g.plan.spans {
		if part.unplaced {
			mark(part, false)
		}
	}
}

func (p *trendPoint) add(up, down int64, unplaced bool) {
	p.Upload += up
	p.Download += down
	if unplaced {
		p.ArchivedUpload += up
		p.ArchivedDownload += down
	}
}

func (s *service) queryTrend(ctx context.Context, start, end, bucket int64, scope trendFilter, device ...string) ([]trendPoint, error) {
	q, err := s.readTraffic(ctx, start, end, device)
	if err != nil {
		return nil, err
	}
	defer q.tx.Rollback()
	selected := specificDevice(device)
	if scope.deviceID != "" && selected == "" {
		selected = scope.deviceID
	}
	grid := newTrendGrid(start, end, bucket, scope.offset, s.currentTime().UnixMilli()).calendar(scope.zone)
	cov, err := grid.prepare(ctx, q, selected)
	if err != nil {
		return nil, err
	}
	points, err := grid.points(ctx, cov)
	if err != nil {
		return nil, err
	}
	if scope.calendar {
		err = q.walkInterruptions(ctx, start, end+1, selected, func(_ string, at int64) { points[grid.slot(at)].Interrupted = true })
		if err != nil {
			return nil, err
		}
	}
	filter, args := scope.filter.sql(device)
	for _, part := range grid.plan.spans {
		if err := q.addTrend(ctx, part, filter, args, points, grid); err != nil {
			return nil, err
		}
	}
	for _, e := range q.entries {
		if scope.filter.match(e) {
			points[grid.slot(e.BucketStart)].add(e.Upload, e.Download, false)
		}
	}
	return points, nil
}

func (q *trafficSnapshot) addTrend(ctx context.Context, part segment, filter string, args []any, points []trendPoint, grid trendGrid) error {
	deviceTotals := deviceOnlyFilter(filter)
	src, bind := part.sourceFor(deviceTotals)
	if !deviceTotals {
		src = "(SELECT * FROM " + src + ") JOIN attributes USING(path_id) WHERE " + filter
	} else if filter != "" {
		src += " AND " + filter
	}
	bind = append(bind, args...)
	slot, params := grid.slotSQL(part)
	rows, err := q.tx.QueryContext(ctx, "SELECT "+slot+",SUM(upload),SUM(download) FROM "+src+" GROUP BY 1", append(params, bind...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var slot, up, down int64
		if err = rows.Scan(&slot, &up, &down); err != nil {
			return err
		}
		points[slot].add(up, down, part.unplaced)
	}
	return rows.Err()
}

// 每台参与采集的设备都需要采样证据。纯接收 Hub 不占用采样分母。
type coverage map[string]map[int64]uint64

func (q *trafficSnapshot) observedRange(ctx context.Context, start, end int64, device string) (coverage, error) {
	c := coverage{}
	if device != "" {
		c[device] = map[int64]uint64{}
	}
	rows, err := q.tx.QueryContext(ctx, `SELECT device_id,hour,mask FROM observations WHERE hour BETWEEN ? AND ? AND (?='' OR device_id=?)`, start/hourMS*hourMS, end, device, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var hour int64
		var mask uint64
		if err = rows.Scan(&id, &hour, &mask); err != nil {
			return nil, err
		}
		if c[id] == nil {
			c[id] = map[int64]uint64{}
		}
		c[id][hour] = mask
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	local := q.local
	if device == "" {
		ids, err := q.tx.QueryContext(ctx, "SELECT device_id FROM devices WHERE device_id<>? OR ?", local, q.collecting)
		if err != nil {
			return nil, err
		}
		defer ids.Close()
		for ids.Next() {
			var id string
			if err = ids.Scan(&id); err != nil {
				return nil, err
			}
			if c[id] == nil {
				c[id] = map[int64]uint64{}
			}
		}
		if err = ids.Err(); err != nil {
			return nil, err
		}
	}
	if device == "" || device == local {
		observe := func(at int64) {
			if at/hourMS < start/hourMS || at/hourMS > end/hourMS {
				return
			}
			if c[local] == nil {
				c[local] = map[int64]uint64{}
			}
			c[local][at/hourMS*hourMS] |= 1 << (at / minuteMS % 60)
		}
		for _, at := range q.observed {
			observe(at)
		}
		for _, e := range q.entries {
			observe(e.BucketStart)
		}
	}
	return c, nil
}

func (c coverage) status(start, until, oldest int64) string {
	if until <= oldest {
		return "expired"
	}
	clipped := start < oldest
	start = max(start, oldest)
	var have, want int
	for at := start / hourMS * hourMS; at < until; at += hourMS {
		lo, hi := (max(start, at)-at)/minuteMS, (min(until, at+hourMS)-at+minuteMS-1)/minuteMS
		mask := uint64(1)<<hi - uint64(1)<<lo
		for _, hours := range c {
			want += int(hi - lo)
			have += bits.OnesCount64(hours[at] & mask)
		}
	}
	if have == 0 {
		return "unobserved"
	}
	if clipped || have < want {
		return "partial"
	}
	return "observed"
}
