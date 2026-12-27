package monitor

import (
	"context"
	"errors"
	"net/http"
	"time"
)

type dailyComparison struct {
	Until     int64  `json:"until"`
	Today     int64  `json:"today"`
	Yesterday int64  `json:"yesterday"`
	Reason    string `json:"reason"`
}

func (s *service) handleYesterday(r *http.Request) trafficResult {
	id := specificDevice([]string{r.URL.Query().Get("device")})
	loc, err := queryZone(r.URL.Query().Get("zone"))
	if err != nil || loc == nil || id != normalizeDeviceQuery(id) {
		return trafficResult{400, errors.New("请选择有效的设备和时区")}
	}
	v, err := s.compareYesterday(r.Context(), id, s.currentTime().In(loc).Truncate(time.Minute))
	if err != nil {
		return trafficResult{500, errors.New("无法读取昨日同期用量")}
	}
	return trafficResult{200, v}
}

func (s *service) compareYesterday(ctx context.Context, id string, now time.Time) (dailyComparison, error) {
	y, m, d := now.Date()
	today := dayStart(y, m, d, now.Location())
	yesterday := dayStart(y, m, d-1, now.Location())
	prior := now.AddDate(0, 0, -1)
	v := dailyComparison{Until: now.UnixMilli()}
	if !now.After(today) || prior.Hour() != now.Hour() || prior.Minute() != now.Minute() || now.Sub(today) != prior.Sub(yesterday) {
		v.Reason = "暂无等长时段"
		return v, nil
	}
	q, err := s.readTraffic(ctx, yesterday.UnixMilli(), v.Until-1, []string{id})
	if err != nil {
		return v, err
	}
	defer q.tx.Rollback()
	if pending, err := q.awaitingUpload(ctx, id); err != nil || pending {
		v.Reason = "等待补传"
		return v, err
	}
	var other coverage
	totals := [2]int64{}
	for i, start := range []int64{yesterday.UnixMilli(), today.UnixMilli()} {
		end := start + now.Sub(today).Milliseconds()
		cov, err := q.observedRange(ctx, start, end-1, id)
		if err != nil {
			return v, err
		}
		if cov.status(start, end, q.limits.Day) != "observed" || i > 0 && !sameDevices(cov, other) {
			v.Reason = "两期采样不足或设备不同"
			return v, nil
		}
		other = cov
		if gaps, err := q.interruptions(ctx, start, end, id); err != nil || len(gaps) > 0 {
			v.Reason = "采样中断或计数器重置"
			return v, err
		}
		plan, err := q.selectRange(ctx, start, end-1, 0, 0)
		if err != nil || len(plan.missing) > 0 {
			v.Reason = "归档无法拆分"
			return v, err
		}
		filter, args := pathFilter(nil).sql([]string{id})
		for _, part := range plan.spans {
			rows, err := part.group(ctx, "device_id", filter, args, q.tx)
			if err != nil {
				return v, err
			}
			for _, row := range rows {
				totals[i] += row.Total
			}
		}
		for _, e := range q.entries {
			if e.BucketStart >= start && e.BucketStart < end {
				totals[i] += e.Upload + e.Download
			}
		}
	}
	v.Yesterday, v.Today = totals[0], totals[1]
	return v, nil
}
