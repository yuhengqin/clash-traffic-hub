package monitor

import (
	"context"
	"errors"
)

// 校准是这个账期的一次累计读数，不写入采样、设备排行或同步收据。
type subscriptionReading struct {
	At   int64  `json:"at"`
	Used *int64 `json:"usedBytes"`
}

type manualUsage struct {
	At      int64 `json:"at"`
	Base    int64 `json:"baseBytes"`
	Added   int64 `json:"addedBytes"`
	Used    int64 `json:"usedBytes"`
	Until   int64 `json:"until"`
	Partial bool  `json:"partial"`
	usageEstimate
}

// 读数所在分钟无法拆开。仅计算下一分钟起已结束的分钟，用同一读快照中的
// 有效规则重算增量，避免重复提交、迟到上报或重启改变校准基数。
func (q *trafficSnapshot) manualUsage(ctx context.Context, p subscription, u subscriptionUsage, r subscriptionReading) (*manualUsage, error) {
	if r.Used == nil || *r.Used < 0 || *r.Used > 1<<53-1 || p.Device == "" || p.ResetDay == 0 {
		return nil, errors.New("套餐校准记录不完整")
	}
	start, until := r.At+minuteMS, (u.Until-1)/minuteMS*minuteMS
	m := &manualUsage{At: r.At, Base: *r.Used, Until: until, Partial: u.Pending || !u.Active}
	var added charge
	if start < until {
		cov, err := q.observedRange(ctx, start, until-1, p.Device)
		if err != nil {
			return nil, err
		}
		gaps, err := q.interruptions(ctx, start, until, p.Device)
		if err != nil {
			return nil, err
		}
		m.Partial = m.Partial || start < q.limits.Day || cov.status(start, until, q.limits.Day) != "observed" || len(gaps) > 0
		for i, v := range p.Changes {
			lo, hi := max(start, v.From), until
			if i+1 < len(p.Changes) {
				hi = min(hi, p.Changes[i+1].From)
			}
			if lo >= hi {
				continue
			}
			if !v.Active || !v.AllProxies {
				m.Partial = true
				continue
			}
			sel, err := q.walkPaths(ctx, lo, hi-1, 0, 0, p.Device, nil, func(e aggregatedEntry, _ bool) error {
				rate, missing := v.price(e, q.route(e.Chains))
				m.Partial = m.Partial || missing
				if rate == 0 {
					return nil
				}
				return added.add(e.Upload+e.Download, rate)
			})
			if err != nil {
				return nil, err
			}
			m.Partial = m.Partial || len(sel.missing) > 0
		}
	}
	m.Added = added.rounded()
	m.Used = m.Base + m.Added
	if m.Used > 1<<53-1 {
		return nil, errors.New("校准后的用量超出可精确表示范围")
	}
	if !m.Partial {
		m.usageEstimate = estimateUsage(u.Start, u.End, until, m.Used, u.Quota)
	}
	return m, nil
}
