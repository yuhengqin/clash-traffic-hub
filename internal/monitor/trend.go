package monitor

import (
	"context"
	"errors"
	"math/bits"
)

type trendFilter struct {
	offset   int64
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
}

func newTrendGrid(start, end, bucket, offset, now int64) trendGrid {
	first := start - ((start%bucket + offset%bucket + bucket) % bucket)
	return trendGrid{start: start, end: end, first: first, bucket: bucket, now: now}
}

func (g trendGrid) slot(at int64) int64 {
	return (max(g.start, at) - g.first) / g.bucket
}

func (g *trendGrid) prepare(ctx context.Context, q *trafficSnapshot, selected string) (coverage, error) {
	plan, err := q.selectRange(ctx, g.start, g.end, g.first, g.bucket)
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
	return points, nil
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
	grid := newTrendGrid(start, end, bucket, scope.offset, s.currentTime().UnixMilli())
	cov, err := grid.prepare(ctx, q, selected)
	if err != nil {
		return nil, err
	}
	points, err := grid.points(ctx, cov)
	if err != nil {
		return nil, err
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
	rows, err := q.tx.QueryContext(ctx, `SELECT (MAX(bucket_start,?)-?)/?,SUM(upload),SUM(download) FROM `+src+" GROUP BY 1",
		append([]any{grid.start, grid.first, grid.bucket}, bind...)...)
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
