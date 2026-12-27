package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"

	"traffic-monitor/internal/storage"
)

type billingPlan struct {
	QuotaBytes int64    `json:"quotaBytes"`
	ResetDay   int      `json:"resetDay"`
	TimeZone   string   `json:"timeZone"`
	Include    []string `json:"include"`
	loc        *time.Location
}
type cycles struct {
	Previous int64  `json:"previous"`
	Current  int64  `json:"current"`
	Next     int64  `json:"next"`
	Zone     string `json:"zone"`
}

func parsePlan(raw []byte) (*billingPlan, error) {
	var p *billingPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, errors.New("请检查套餐额度、重置日、时区和代理名称的格式")
	}
	if p == nil {
		return nil, nil
	}
	if p.QuotaBytes <= 0 || p.QuotaBytes > 1<<53-1 || p.ResetDay < 1 || p.ResetDay > 31 || len(p.Include) == 0 || len(p.Include) > 256 {
		return nil, errors.New("请填写有效额度、1 至 31 的重置日和至少一个节点或策略组（最多 256 个）")
	}
	if p.TimeZone == "" || p.TimeZone == "Local" {
		return nil, errors.New("请填写时区名称，例如 Asia/Shanghai")
	}
	loc, err := time.LoadLocation(p.TimeZone)
	if err != nil {
		return nil, errors.New("无法识别时区，请填写例如 Asia/Shanghai 的时区名称")
	}
	p.loc = loc
	seen := map[string]bool{}
	names := p.Include[:0]
	for _, name := range p.Include {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, errors.New("节点或策略组名称不能为空")
		}
		if !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	p.Include = names
	return p, nil
}

func (p *billingPlan) reset(y int, m time.Month) time.Time {
	last := time.Date(y, m+1, 0, 12, 0, 0, 0, p.loc).Day()
	return dayStart(y, m, min(last, p.ResetDay), p.loc)
}

// 有些地区的夏令时跳过零点，取当地该日期的第一个有效时刻。
func dayStart(y int, m time.Month, day int, loc *time.Location) time.Time {
	noon := time.Date(y, m, day, 12, 0, 0, 0, loc)
	first := noon.Add(-16 * time.Hour)
	for lo, hi := 0, 16*60; lo <= hi; {
		mid := (lo + hi) / 2
		t := first.Add(time.Duration(mid) * time.Minute)
		if t.Day() == noon.Day() {
			noon = t
			hi = mid - 1
		} else {
			lo = mid + 1
		}
	}
	return noon
}

func (p *billingPlan) cycles(now time.Time) *cycles {
	if p == nil {
		return nil
	}
	y, m, _ := now.In(p.loc).Date()
	if now.Before(p.reset(y, m)) {
		m--
	}
	return &cycles{p.reset(y, m-1).UnixMilli(), p.reset(y, m).UnixMilli(), p.reset(y, m+1).UnixMilli(), p.TimeZone}
}

// 仅在细层仍完整时拆分重置日。修改时区后，过期边界无法还原，查询会明确报告。
func (s *service) prepareCuts(tx *sql.Tx, p *billingPlan, l storage.Limits, now int64) error {
	if p == nil {
		return nil
	}
	c := p.cycles(time.UnixMilli(now))
	for _, cut := range []int64{c.Previous, c.Current, c.Next} {
		if err := storage.SplitAt(tx, l, cut); err != nil {
			return err
		}
	}
	return nil
}

type planUsage struct {
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Quota    int64  `json:"quotaBytes"`
	Used     int64  `json:"usedBytes"`
	Coverage string `json:"coverage"`
	Inexact  bool   `json:"inexact"`
	Zone     string `json:"zone"`
}

// 同一个套餐由所有设备共享，不随列表聚焦或设备筛选缩小。
func (s *service) handlePlan(r *http.Request) trafficResult {
	period := r.URL.Query().Get("period")
	if period != "" && period != "current" && period != "previous" {
		return trafficResult{400, errors.New("请选择本周期或上周期")}
	}
	// 同一把锁保护账期选择和快照，避免另一个周期的缓冲记录影响覆盖率。
	s.trafficMu.RLock()
	if s.plan == nil {
		s.trafficMu.RUnlock()
		return trafficResult{200, nil}
	}
	now := s.currentTime()
	c := s.plan.cycles(now)
	start, end := c.Current, c.Next
	if period == "previous" {
		start, end = c.Previous, c.Current
	}
	until := min(end, now.UnixMilli()+1)
	q, err := s.readTrafficLocked(r.Context(), start, until-1, nil)
	s.trafficMu.RUnlock()
	if err != nil {
		return trafficResult{500, errors.New("无法读取套餐用量")}
	}
	defer q.tx.Rollback()
	usage, err := q.usage(r.Context(), start, end, until)
	if err != nil {
		return trafficResult{500, errors.New("无法读取套餐用量")}
	}
	return trafficResult{200, usage}
}

func (q *trafficSnapshot) usage(ctx context.Context, start, end, until int64) (planUsage, error) {
	p := q.plan
	u := planUsage{Start: start, End: end, Quota: p.QuotaBytes, Zone: p.TimeZone}
	plan, err := q.selectRange(ctx, start, until-1, 0, 0)
	if err != nil {
		return u, err
	}
	cov, err := q.observedRange(ctx, start, until-1, "")
	if err != nil {
		return u, err
	}
	u.Coverage = cov.status(start, until, plan.limits.Day)
	u.Inexact = len(plan.missing) > 0
	include := make(map[string]bool)
	for _, v := range p.Include {
		include[v] = true
	}
	matches := func(outbound, raw string) bool {
		if include[outbound] {
			return true
		}
		for _, node := range decodeRoute(raw).Nodes {
			if include[node] {
				return true
			}
		}
		return false
	}
	for _, part := range plan.spans {
		source, args := part.source()
		rows, err := q.tx.QueryContext(ctx, `SELECT o.value,c.value,SUM(bytes) FROM
   (SELECT path_id,SUM(upload+download) bytes FROM `+source+` GROUP BY path_id) t
   JOIN paths p ON p.id=t.path_id JOIN labels o ON o.id=p.outbound
   JOIN labels c ON c.id=p.chains GROUP BY p.outbound,p.chains`, args...)
		if err != nil {
			return u, err
		}
		for rows.Next() {
			var out, chain string
			var n int64
			if err = rows.Scan(&out, &chain, &n); err != nil {
				rows.Close()
				return u, err
			}
			if matches(out, chain) {
				u.Used += n
			}
		}
		if err = rows.Err(); err != nil {
			return u, err
		}
	}
	for _, e := range q.entries {
		if e.BucketStart >= max(start, plan.limits.Day) && e.BucketStart < until && matches(e.Outbound, e.Chains) {
			u.Used += e.Upload + e.Download
		}
	}
	return u, nil
}
