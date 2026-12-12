package monitor

import (
	"context"
	"errors"
	"math"
	"net/http"
	"sort"
	"time"
)

type usageSlice struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}
type dailyUsage struct {
	Start int64 `json:"start"`
	Bytes int64 `json:"bytes"`
}

func (q *trafficSnapshot) awaitingUpload(ctx context.Context, device string) (bool, error) {
	var pending bool
	err := q.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM app_settings WHERE key GLOB 'partial_batch:*' AND (?='' OR key=?))", device, "partial_batch:"+device).Scan(&pending)
	return pending, err
}

type subscriptionUsage struct {
	Interrupted   bool                    `json:"interrupted"`
	Pending       bool                    `json:"pending"`
	Reports       []reportedProvider      `json:"reports,omitempty"`
	ID            int64                   `json:"id"`
	Name          string                  `json:"name"`
	Active        bool                    `json:"active"`
	Start         int64                   `json:"start"`
	End           int64                   `json:"end"`
	Zone          string                  `json:"zone"`
	Until         int64                   `json:"until"`
	Quota         int64                   `json:"quotaBytes"`
	Raw           int64                   `json:"rawBytes"`
	Used          int64                   `json:"usedBytes"`
	MissingSource int64                   `json:"missingSourceBytes"`
	HistoryGap    bool                    `json:"historyGap"`
	Inexact       bool                    `json:"inexact"`
	Coverage      string                  `json:"coverage"`
	Budget        *int64                  `json:"dailyBudget,omitempty"`
	Forecast      *int64                  `json:"forecast,omitempty"`
	Exhaustion    int64                   `json:"exhaustion,omitempty"`
	Days          []dailyUsage            `json:"days"`
	Top           map[string][]usageSlice `json:"top"`
}

// 使用千分之一字节保留跨设备、路径和分段的余数。只在生成响应时四舍五入。
type charge struct{ bytes, fraction int64 }

func (v *charge) add(n, rate int64) error {
	if n < 0 || n > 1<<53-1 || rate < 1 || rate > 100000 {
		return errors.New("计费用量或倍率无效")
	}
	v.fraction += n % 1000 * rate
	v.bytes += n/1000*rate + v.fraction/1000
	v.fraction %= 1000
	if v.rounded() > 1<<53-1 {
		return errors.New("计费用量超出可精确表示范围")
	}
	return nil
}
func (v charge) rounded() int64 { return v.bytes + (v.fraction+500)/1000 }

func (r subscriptionRule) price(e aggregatedEntry, route trafficRoute) (rate int64, missing bool) {
	if e.Outbound == "Unknown" && len(route.Providers) == 0 {
		return 0, true
	}
	any := func(names, values []string) bool {
		for _, v := range values {
			if containsString(names, v) {
				return true
			}
		}
		return false
	}
	if len(r.Include) > 0 && !containsString(r.Include, e.Outbound) && !any(r.Include, route.Nodes) {
		return 0, false
	}
	if len(r.Providers) > 0 && !any(r.Providers, route.Providers) {
		return 0, len(route.Providers) == 0 && e.Outbound != directOutboundName
	}
	if v, ok := r.Rates[e.Outbound]; ok {
		return v, false
	}
	for _, node := range route.Nodes {
		if v, ok := r.Rates[node]; ok {
			return v, false
		}
	}
	return 1000, false
}

func (q *trafficSnapshot) subscriptionUsage(ctx context.Context, p subscription, now time.Time, previous bool) (subscriptionUsage, error) {
	u := subscriptionUsage{ID: p.ID, Start: p.Since, Zone: p.TimeZone, Until: now.UnixMilli() + 1, Days: []dailyUsage{}, Top: map[string][]usageSlice{}}
	calendar, err := p.schedule()
	if err != nil {
		return u, err
	}
	if p.ResetDay != 0 {
		c := calendar.cycles(now)
		u.Start, u.End = c.Current, c.Next
		if previous {
			u.Start, u.End = c.Previous, c.Current
			u.Until = u.End
		}
	}
	u.Pending, err = q.awaitingUpload(ctx, "")
	if err != nil {
		return u, err
	}
	u.HistoryGap = u.Start < q.limits.Day
	lo := max(u.Start, q.limits.Day)
	if lo >= u.Until {
		u.Coverage = "expired"
	} else {
		cov, err := q.observedRange(ctx, lo, u.Until-1, "")
		if err != nil {
			return u, err
		}
		u.Coverage = cov.status(lo, u.Until, q.limits.Day)
		gaps, err := q.interruptions(ctx, lo, u.Until, "")
		if err != nil {
			return u, err
		}
		u.Interrupted = len(gaps) > 0
	}
	var used charge
	daily := map[int64]charge{}
	top := map[string]map[string]charge{"device": {}, "process": {}, "host": {}, "outbound": {}}
	u.Name, u.Quota = p.Changes[0].Name, p.Changes[0].Quota
	for i, v := range p.Changes {
		if v.From >= u.Until {
			break
		}
		u.Name, u.Quota, u.Active = v.Name, v.Quota, v.Active
		start, end := max(lo, v.From), u.Until
		if i+1 < len(p.Changes) {
			end = min(end, p.Changes[i+1].From)
		}
		if !v.Active || start >= end {
			continue
		}
		plan, err := q.walkPaths(ctx, start, end-1, 0, summaryBucketSize, "", nil, func(e aggregatedEntry, _ bool) error {
			rate, missing := v.price(e, q.route(e.Chains))
			n := e.Upload + e.Download
			if missing {
				u.MissingSource += n
			}
			if rate == 0 {
				return nil
			}
			if err := used.add(n, rate); err != nil {
				return err
			}
			u.Raw += n
			at := e.BucketStart / summaryBucketSize * summaryBucketSize
			day := daily[at]
			if err := day.add(n, rate); err != nil {
				return err
			}
			daily[at] = day
			for dim, name := range map[string]string{"device": e.DeviceID, "process": e.Process, "host": e.Host, "outbound": e.Outbound} {
				a := top[dim][name]
				if err := a.add(n, rate); err != nil {
					return err
				}
				top[dim][name] = a
			}
			return nil
		})
		if err != nil {
			return u, err
		}
		u.Inexact = u.Inexact || len(plan.missing) > 0
	}
	u.Used = used.rounded()
	for at, v := range daily {
		u.Days = append(u.Days, dailyUsage{at, v.rounded()})
	}
	sort.Slice(u.Days, func(i, j int) bool { return u.Days[i].Start < u.Days[j].Start })
	for dim, values := range top {
		out := make([]usageSlice, 0, len(values))
		for name, v := range values {
			out = append(out, usageSlice{name, v.rounded()})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Bytes == out[j].Bytes {
				return out[i].Name < out[j].Name
			}
			return out[i].Bytes > out[j].Bytes
		})
		u.Top[dim] = out[:min(len(out), 10)]
	}
	// 按累计值的相邻差额分配余数，避免逐日舍入后总量漂移。
	var cumulative charge
	for i, day := range u.Days {
		before := cumulative.rounded()
		v := daily[day.Start]
		cumulative.bytes += v.bytes
		cumulative.fraction += v.fraction
		cumulative.bytes += cumulative.fraction / 1000
		cumulative.fraction %= 1000
		u.Days[i].Bytes = cumulative.rounded() - before
	}
	if !previous && !u.Interrupted && !u.Pending && u.Active && u.End > u.Until && u.Coverage == "observed" && !u.HistoryGap && !u.Inexact && u.MissingSource == 0 {
		budget := int64(float64(max(u.Quota-u.Used, 0)) / math.Ceil(float64(u.End-u.Until)/float64(summaryBucketSize)))
		u.Budget = &budget
		elapsed := u.Until - u.Start
		if elapsed >= summaryBucketSize {
			projection := math.Round(float64(u.Used) * float64(u.End-u.Start) / float64(elapsed))
			if projection < 1<<53 {
				forecast := int64(projection)
				u.Forecast = &forecast
				if forecast >= u.Quota && u.Used > 0 {
					u.Exhaustion = u.Start + int64(float64(elapsed)*float64(u.Quota)/float64(u.Used))
				}
			}
		}
	}
	return u, nil
}

func (s *service) handleSubscriptionUsage(r *http.Request) trafficResult {
	period := r.URL.Query().Get("period")
	if period != "" && period != "current" && period != "previous" {
		return trafficResult{400, errors.New("请选择本周期或上周期")}
	}
	now := s.currentTime()
	ctx := r.Context()
	failure := trafficResult{500, errors.New("无法读取套餐用量，请检查套餐设置后重试")}
	q, err := s.readTraffic(ctx, 0, now.UnixMilli(), nil)
	if err != nil {
		return failure
	}
	defer q.tx.Rollback()
	book, err := loadSubscriptions(ctx, q.tx)
	if err != nil {
		return failure
	}
	out := []subscriptionUsage{}
	reports := s.providerReports()
	for _, p := range book.Plans {
		if period == "previous" && p.ResetDay == 0 {
			continue
		}
		usage, err := q.subscriptionUsage(ctx, p, now, period == "previous")
		if err != nil {
			return failure
		}
		if period != "previous" {
			var current subscriptionRule
			for _, change := range p.Changes {
				if change.From <= now.UnixMilli() {
					current = change.subscriptionRule
				}
			}
			for _, report := range reports {
				if containsString(current.Providers, report.Name) {
					usage.Reports = append(usage.Reports, report)
				}
			}
		}
		out = append(out, usage)
	}
	return trafficResult{200, out}
}
