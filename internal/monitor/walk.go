package monitor

import "context"

// 同一 SQLite 读快照中遍历选区的统计路径。先按设备、路径与图表刻度聚合，
// 再还原字典，同时把未刷盘的增量交给相同的规则函数。
func (q *trafficSnapshot) walkPaths(ctx context.Context, start, end, first, bucket int64, device string, filter pathFilter, visit func(aggregatedEntry, bool) error) (selection, error) {
	return q.walkGrid(ctx, trendGrid{start: start, end: end, first: first, bucket: bucket}, device, filter, visit)
}

func (q *trafficSnapshot) walkGrid(ctx context.Context, grid trendGrid, device string, filter pathFilter, visit func(aggregatedEntry, bool) error) (selection, error) {
	start, end, bucket := grid.start, grid.end, grid.bucket
	plan, err := q.selectGrid(ctx, grid)
	if err != nil {
		return plan, err
	}
	where, bindings := filter.sql(nil)
	if where != "" {
		where = " WHERE " + where
	}
	for _, part := range plan.spans {
		src, args := part.source()
		if device != "" && device != "all" {
			src += " AND device_id=?"
			args = append(args, device)
		}
		group := "device_id,path_id"
		if bucket > 0 && !part.unplaced && (grid.cuts == nil || grid.slot(part.lo) != grid.slot(part.hi-1)) {
			group += ",(bucket_start-?)/?"
			args = append(args, grid.origin(part.lo), bucket)
		}
		args = append(args, bindings...)
		rows, err := q.tx.QueryContext(ctx, `SELECT at,device_id,source_ip,host,process,outbound,chains,rule_group,up,down,n
  FROM (SELECT MIN(bucket_start) at,device_id,path_id,SUM(upload) up,SUM(download) down,SUM(count) n
        FROM `+src+" GROUP BY "+group+") JOIN attributes USING(path_id)"+where, args...)
		if err != nil {
			return plan, err
		}
		for rows.Next() {
			var e aggregatedEntry
			if err = rows.Scan(&e.BucketStart, &e.DeviceID, &e.SourceIP, &e.Host, &e.Process, &e.Outbound, &e.Chains, &e.RuleGroup, &e.Upload, &e.Download, &e.Count); err != nil {
				rows.Close()
				return plan, err
			}
			if err = visit(e, part.unplaced); err != nil {
				rows.Close()
				return plan, err
			}
		}
		if err = rows.Err(); err != nil {
			return plan, err
		}
	}
	lo := max(start/minuteMS*minuteMS, q.limits.Day)
	for _, e := range q.entries {
		if e.BucketStart < lo || e.BucketStart > end || device != "" && device != "all" && e.DeviceID != device {
			continue
		}
		if !filter.match(e) {
			continue
		}
		if err = visit(e, false); err != nil {
			return plan, err
		}
	}
	return plan, ctx.Err()
}

// 同一代理链常被大量主机共用。只在一次查询中复用已解析的只读结果，限制条数和单项长度。
func (q *trafficSnapshot) route(raw string) trafficRoute {
	if r, ok := q.routes[raw]; ok {
		return r
	}
	r := decodeRoute(raw)
	if len(q.routes) < 256 && len(raw) <= 2048 {
		if q.routes == nil {
			q.routes = map[string]trafficRoute{}
		}
		q.routes[raw] = r
	}
	return r
}
