package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"traffic-monitor/internal/storage"
)

type segment struct {
	grain, lo, hi int64
	unplaced      bool
}
type selection struct {
	limits  storage.Limits
	spans   []segment
	missing []segment
}

func (s *selection) append(part segment) {
	if n := len(s.spans); n > 0 && !part.unplaced {
		last := &s.spans[n-1]
		if last.grain == part.grain && last.hi == part.lo && !last.unplaced {
			last.hi = part.hi
			return
		}
	}
	s.spans = append(s.spans, part)
}

// 排行与趋势采用相同的左闭右开分钟范围。先使用完整的大桶，只在边缘和
// 跨图表刻度时下探。落在两个刻度之间且已不能拆分的整桶只计入总量。
func (q *trafficSnapshot) selectRange(ctx context.Context, start, end, first, bucket int64) (selection, error) {
	return q.selectGrid(ctx, trendGrid{start: start, end: end, first: first, bucket: bucket})
}

func (q *trafficSnapshot) selectGrid(ctx context.Context, g trendGrid) (selection, error) {
	start, end := g.start, g.end
	var out selection
	if end < start || start < 0 || end-start > 1462*summaryBucketSize || end > 253402300799999 {
		return out, errRange
	}
	l := q.limits
	out.limits = l
	lo, hi := max(l.Day, start/minuteMS*minuteMS), end/minuteMS*minuteMS+minuteMS
	if lo >= hi {
		return out, nil
	}
	rows, err := q.tx.QueryContext(ctx, "SELECT day,cut FROM period_cuts WHERE day BETWEEN ? AND ? ORDER BY day,cut", lo/summaryBucketSize*summaryBucketSize, hi)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	cuts := map[int64][]int64{}
	for rows.Next() {
		var day, cut int64
		if err = rows.Scan(&day, &cut); err != nil {
			return out, err
		}
		cuts[day] = append(cuts[day], cut)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	for at := lo; at < hi; {
		day := at / summaryBucketSize * summaryBucketSize
		edges := cuts[day]
		for _, grain := range []int64{summaryBucketSize, hourMS, minuteMS} {
			left, right := storage.CutBounds(edges, at, grain)
			finer := grain == summaryBucketSize && at >= l.Hour || grain == hourMS && at >= l.Minute
			whole := at == left && right <= hi
			crosses := g.bucket > 0 && g.slot(at) != g.slot(min(right-1, end))
			if finer && (!whole || crosses) {
				continue
			}
			if !whole {
				out.missing = append(out.missing, segment{grain, at, min(right, hi), true})
			} else {
				part := segment{grain, at, right, crosses && grain != minuteMS}
				if n := len(out.spans); g.cuts != nil && n > 0 && !g.canMerge(out.spans[n-1].lo, at) {
					out.spans = append(out.spans, part)
				} else {
					out.append(part)
				}
			}
			at = right
			break
		}
	}
	return out, nil
}

func (g trendGrid) canMerge(lo, at int64) bool {
	if g.slot(lo) == g.slot(at) {
		return true
	}
	i := g.slot(at)
	hi := g.end + 1
	if i+1 < int64(len(g.cuts)) {
		hi = g.cuts[i+1]
	}
	return g.origin(lo) == g.origin(at) && hi-g.cuts[i] <= g.bucket
}

func (part segment) source() (string, []any) {
	return part.sourceFor(false)
}

func (part segment) sourceFor(deviceTotals bool) (string, []any) {
	args := []any{part.lo, part.hi}
	if part.grain == minuteMS {
		return "minutes WHERE bucket_start>=? AND bucket_start<?", args
	}
	table := "rollups"
	if deviceTotals {
		table = "device_rollups"
	}
	return table + " WHERE bucket_start>=? AND bucket_start<? AND grain=?", append(args, part.grain)
}

// 设备选择和设备聚焦可以同时生效，保留两个条件才能正确处理选择冲突。
func deviceOnlyFilter(filter string) bool {
	return filter == "" || filter == "device_id = ?" || filter == "device_id = ? AND device_id = ?"
}

func pathGroupField(group string) string {
	return map[string]string{"source_ip": "source", "host": "host", "process": "process", "outbound": "outbound", "rule_group": "rule"}[group]
}

// 设备排行可直接累计。需要路径时先按路径 ID 合计，再还原名称。
func (part segment) group(ctx context.Context, group, filter string, args []any, db *sql.Tx) ([]aggregatedData, error) {
	byDevice := deviceOnlyFilter(filter)
	deviceTotals := group == "device_id" && byDevice
	from, bind := part.sourceFor(deviceTotals)
	if filter != "" && byDevice {
		from += " AND " + filter
		bind = append(bind, args...)
		filter = ""
	}
	if !deviceTotals {
		from = "(SELECT device_id,path_id,SUM(upload) upload,SUM(download) download,SUM(count) count FROM " +
			from + " GROUP BY device_id,path_id) f"
	}
	if filter != "" {
		from += " JOIN attributes USING(path_id) WHERE " + filter
		bind = append(bind, args...)
	} else if group != "device_id" {
		field := pathGroupField(group)
		if field == "" {
			return nil, fmt.Errorf("unknown group %q", group)
		}
		from += " JOIN paths p ON p.id=f.path_id JOIN labels l ON l.id=p." + field
		group = "l.value"
	}
	rows, err := db.QueryContext(ctx, "SELECT "+group+",SUM(upload),SUM(download),SUM(count) FROM "+from+" GROUP BY 1", bind...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []aggregatedData
	for rows.Next() {
		var r aggregatedData
		if err = rows.Scan(&r.Label, &r.Upload, &r.Download, &r.Count); err != nil {
			return nil, err
		}
		r.Total = r.Upload + r.Download
		result = append(result, r)
	}
	return result, rows.Err()
}

func (s *service) querySummarySecondary(ctx context.Context, dimension, primary string, start, end int64, device ...string) ([]aggregatedData, error) {
	switch dimension {
	case "host", "hostDevice":
		group := "source_ip"
		if dimension == "hostDevice" {
			group = "device_id"
		}
		return s.queryByFilters(ctx, group, pathFilter{s.hostTerm(primary)}, start, end, device...)
	case "subdomain":
		dimension = "host"
	}
	return s.querySubstats(ctx, dimension, primary, start, end, device...)
}

func (s *service) querySummaryProxyStats(ctx context.Context, dimension, primary, host string, start, end int64, device ...string) ([]aggregatedData, error) {
	if dimension != "sourceIP" && dimension != "outbound" {
		return nil, errors.New("unsupported dimension")
	}
	return s.queryProxyStats(ctx, dimension, primary, host, start, end, device...)
}
