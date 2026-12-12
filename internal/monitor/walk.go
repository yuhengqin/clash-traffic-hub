package monitor

import "context"

// 同一 SQLite 读快照中遍历选区的统计路径。先按设备、路径与图表刻度聚合，
// 再还原字典，同时把未刷盘的增量交给相同的规则函数。
func (q *trafficSnapshot) walkPaths(ctx context.Context, start, end, first, bucket int64, device string, visit func(aggregatedEntry, bool) error) (selection, error) {
	plan, err := q.selectRange(ctx, start, end, first, bucket)
	if err != nil {
		return plan, err
	}
	for _, part := range plan.spans {
		src, args := part.source()
		if device != "" && device != "all" {
			src += " AND device_id=?"
			args = append(args, device)
		}
		group := "device_id,path_id"
		if bucket > 0 && !part.unplaced {
			group += ",(bucket_start-?)/?"
			args = append(args, first, bucket)
		}
		rows, err := q.tx.QueryContext(ctx, `SELECT at,device_id,source_ip,host,process,outbound,chains,rule_group,up,down,n
  FROM (SELECT MIN(bucket_start) at,device_id,path_id,SUM(upload) up,SUM(download) down,SUM(count) n
        FROM `+src+" GROUP BY "+group+") JOIN attributes USING(path_id)", args...)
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
		if err = visit(e, false); err != nil {
			return plan, err
		}
	}
	return plan, ctx.Err()
}
