package monitor

import (
	"context"
	"errors"
	"math"
	"math/bits"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"traffic-monitor/internal/replication"
)

type usageSlice struct {
	Name      string   `json:"name"`
	Device    string   `json:"device,omitempty"`
	Providers []string `json:"providers,omitempty"`
	Bytes     int64    `json:"bytes"`
}

// 设备及真实订阅链只参与出口分组，应用和主机继续跨设备汇总。
type usageKey struct{ name, device, providers string }

func outletKey(e aggregatedEntry, route trafficRoute) usageKey {
	names := providerNames(route.Providers)
	names = slices.DeleteFunc(names, func(s string) bool { return strings.ContainsRune(s, 0) })
	return usageKey{e.Outbound, e.DeviceID, strings.Join(names, "\x00")}
}

func (k usageKey) row(bytes int64) usageSlice {
	r := usageSlice{Name: k.name, Device: k.device, Bytes: bytes}
	if k.providers != "" {
		r.Providers = strings.Split(k.providers, "\x00")
	}
	return r
}

func topUsage(rows []usageSlice) []usageSlice {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Bytes != b.Bytes {
			return a.Bytes > b.Bytes
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Device != b.Device {
			return a.Device < b.Device
		}
		return slices.Compare(a.Providers, b.Providers) < 0
	})
	return rows[:min(len(rows), 10)]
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
	LastSampleMinute int64              `json:"lastSampleMinute,omitempty"`
	Device           string             `json:"device,omitempty"`
	Interrupted      bool               `json:"interrupted"`
	Pending          bool               `json:"pending"`
	Reports          []reportedProvider `json:"reports,omitempty"`
	ID               int64              `json:"id"`
	Name             string             `json:"name"`
	Active           bool               `json:"active"`
	Start            int64              `json:"start"`
	End              int64              `json:"end"`
	Zone             string             `json:"zone"`
	Until            int64              `json:"until"`
	Quota            int64              `json:"quotaBytes,omitempty"`
	Raw              int64              `json:"rawBytes"`
	Used             int64              `json:"usedBytes"`
	MissingSource    int64              `json:"missingSourceBytes"`
	HistoryGap       bool               `json:"historyGap"`
	Inexact          bool               `json:"inexact"`
	Coverage         string             `json:"coverage"`
	usageEstimate
	Manual  *manualUsage            `json:"manual,omitempty"`
	FlClash *profileCharge          `json:"flClash,omitempty"`
	Days    []dailyUsage            `json:"days"`
	Top     map[string][]usageSlice `json:"top"`
}

type usageEstimate struct {
	Budget     *int64 `json:"dailyBudget,omitempty"`
	Forecast   *int64 `json:"forecast,omitempty"`
	Exhaustion int64  `json:"exhaustion,omitempty"`
}

func estimateUsage(start, end, until, used, quota int64) usageEstimate {
	var e usageEstimate
	if until <= start || until >= end {
		return e
	}
	if quota > 0 {
		budget := int64(float64(max(quota-used, 0)) / math.Ceil(float64(end-until)/float64(summaryBucketSize)))
		e.Budget = &budget
	}
	elapsed := until - start
	if elapsed >= summaryBucketSize {
		projection := math.Round(float64(used) * float64(end-start) / float64(elapsed))
		if projection < 1<<53 {
			forecast := int64(projection)
			e.Forecast = &forecast
			if quota > 0 && forecast >= quota && used > 0 {
				e.Exhaustion = start + int64(float64(elapsed)*float64(quota)/float64(used))
			}
		}
	}
	return e
}

type profileCharge struct {
	Status string                    `json:"status"`
	Report *replication.FlClashUsage `json:"report,omitempty"`
	usageEstimate
}

// 订阅记录是服务商的独立累计值，不能拿本机采样填补它，也不将它加到设备用量里。
func (u *subscriptionUsage) attachProfile(report *replication.FlClashUsage) {
	p := &profileCharge{Status: "unavailable"}
	u.FlClash = p
	if report == nil || !report.Valid() {
		return
	}
	if report.Updated < u.Start || report.Updated >= u.Until {
		p.Status = "outside"
		return
	}
	p.Report = report
	switch {
	case !u.Active || u.End == 0:
		p.Status = "inactive"
	case report.Expire > 0 && report.Expire < u.End:
		p.Status = "expires"
	case u.Until-1-report.Updated > summaryBucketSize:
		p.Status = "stale"
	case u.Quota > 0 && report.Total != u.Quota:
		p.Status = "mismatch"
	default:
		p.Status = "current"
		p.usageEstimate = estimateUsage(u.Start, u.End, report.Updated, *report.Used, report.Total)
	}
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
	if r.AllProxies && !proxyTraffic(e.Outbound, route.Nodes) {
		return 0, unknownOutbound(e.Outbound)
	}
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

// 账期边界所在小时可能还包含前后账期的位图，只取选区内的最后一分钟。
func (c coverage) latest(start, until int64) int64 {
	var last int64
	for _, hours := range c {
		for at, mask := range hours {
			if at >= until || at+hourMS <= start || at+hourMS <= last {
				continue
			}
			n := (min(until, at+hourMS) - at + minuteMS - 1) / minuteMS
			mask &= (uint64(1) << n) - 1
			if mask == 0 {
				continue
			}
			minute := at + int64(bits.Len64(mask)-1)*minuteMS
			if minute >= start/minuteMS*minuteMS {
				last = max(last, minute)
			}
		}
	}
	return last
}

func (q *trafficSnapshot) subscriptionUsage(ctx context.Context, p subscription, now time.Time, previous bool) (subscriptionUsage, error) {
	u := subscriptionUsage{ID: p.ID, Device: p.Device, Start: p.Since, Zone: p.TimeZone, Until: now.UnixMilli() + 1, Days: []dailyUsage{}, Top: map[string][]usageSlice{}}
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
	u.Pending, err = q.awaitingUpload(ctx, p.Device)
	if err != nil {
		return u, err
	}
	u.HistoryGap = u.Start < q.limits.Day
	lo := max(u.Start, q.limits.Day)
	if lo >= u.Until {
		u.Coverage = "expired"
	} else {
		cov, err := q.observedRange(ctx, lo, u.Until-1, p.Device)
		if err != nil {
			return u, err
		}
		u.Coverage = cov.status(lo, u.Until, q.limits.Day)
		u.LastSampleMinute = cov.latest(lo, u.Until)
		gaps, err := q.interruptions(ctx, lo, u.Until, p.Device)
		if err != nil {
			return u, err
		}
		u.Interrupted = len(gaps) > 0
	}
	var reading *subscriptionReading
	var used charge
	daily := map[int64]charge{}
	top := map[string]map[usageKey]charge{"device": {}, "process": {}, "host": {}, "outbound": {}}
	u.Name, u.Quota = p.Changes[0].Name, p.Changes[0].Quota
	for i, v := range p.Changes {
		if v.From >= u.Until {
			break
		}
		u.Name, u.Quota, u.Active = v.Name, v.Quota, v.Active
		reading = v.Reading
		start, end := max(lo, v.From), u.Until
		if i+1 < len(p.Changes) {
			end = min(end, p.Changes[i+1].From)
		}
		if !v.Active || start >= end {
			continue
		}
		plan, err := q.walkPaths(ctx, start, end-1, 0, summaryBucketSize, p.Device, nil, func(e aggregatedEntry, _ bool) error {
			route := q.route(e.Chains)
			rate, missing := v.price(e, route)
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
			for dim, name := range map[string]usageKey{
				"device": {name: e.DeviceID}, "process": {name: e.Process}, "host": {name: e.Host}, "outbound": outletKey(e, route),
			} {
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
			out = append(out, name.row(v.rounded()))
		}
		u.Top[dim] = topUsage(out)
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
	if !previous && reading != nil && reading.At >= u.Start && reading.At < u.Until {
		u.Manual, err = q.manualUsage(ctx, p, u, *reading)
		return u, err
	}
	if !previous && !u.Interrupted && !u.Pending && u.Active && u.End > u.Until && u.Coverage == "observed" && !u.HistoryGap && !u.Inexact && u.MissingSource == 0 {
		u.usageEstimate = estimateUsage(u.Start, u.End, u.Until, u.Used, u.Quota)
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
	profiles := s.profileReports()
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
			if current.FlClash && current.AllProxies && p.Device != "" {
				usage.attachProfile(profiles[p.Device])
			}
			for _, report := range reports {
				if (p.Device == "" || report.Device == p.Device) && containsString(current.Providers, report.Name) {
					usage.Reports = append(usage.Reports, report)
				}
			}
		}
		out = append(out, usage)
	}
	return trafficResult{200, out}
}
