package monitor

import (
	"context"
	"sort"
	"time"
)

// 每次只保留相邻两小时的路径。按五分钟滑动检查突增和持续传输，整小时比较新对象。
func (s *service) pastInsights(ctx context.Context, end int64, id string, loc *time.Location, week bool) (insights, error) {
	y, m, d := time.UnixMilli(end).In(loc).Date()
	if week {
		d -= 6
	}
	start := dayStart(y, m, d, loc).UnixMilli()
	end -= (end - start) % fiveMinutes
	out := insights{Start: start, End: end, Items: []finding{}}
	if start >= end {
		return out, nil
	}
	q, err := s.readTraffic(ctx, start-hourMS, end-1, []string{id})
	if err != nil {
		return out, err
	}
	defer q.tx.Rollback()
	cov, err := q.observedRange(ctx, start-hourMS, end-1, id)
	if err != nil {
		return out, err
	}
	out.Devices = len(cov)
	for dev := range cov {
		waiting, err := q.awaitingUpload(ctx, dev)
		if err != nil {
			return out, err
		}
		if waiting {
			delete(cov, dev)
			out.Pending++
		}
	}
	type key struct {
		device, kind string
		day          int
	}
	best := map[key]finding{}
	record := func(f finding) {
		if f.Start < start {
			return
		}
		k := key{f.Device, f.Kind, time.UnixMilli(f.End - 1).In(loc).YearDay()}
		if best[k].Bytes < f.Bytes {
			best[k] = f
		}
	}
	prev := map[string]*hourStats{}
	// 中断只影响跨过该分钟的窗口，不使同一小时内更早的发现失效。
	out.Interrupted, err = q.excludeInterrupted(ctx, cov, start-hourMS, end, id)
	if err != nil {
		return out, err
	}
	valid := func(dev string, until int64) bool {
		lo := until - hourMS
		return lo >= q.limits.Minute && (coverage{dev: cov[dev]}).status(lo, until, q.limits.Day) == "observed"
	}
	for at := start - hourMS; at < end; at += hourMS {
		until := min(at+hourMS, end)
		h := map[string]*hourStats{}
		lo := max(at, q.limits.Minute)
		if lo < until {
			for dev, hours := range cov {
				status := (coverage{dev: hours}).status(lo, until, q.limits.Day)
				if status == "observed" || status == "partial" {
					h[dev] = &hourStats{}
				}
			}
		}
		if len(h) > 0 {
			_, err = q.walkPaths(ctx, lo, until-1, at, fiveMinutes, id, nil, func(e aggregatedEntry, _ bool) error {
				if v := h[e.DeviceID]; v != nil {
					v.add(e, at)
				}
				return nil
			})
			if err != nil {
				return out, err
			}
		}
		if at >= start {
			n := int((until - at) / fiveMinutes)
			out.Windows += n * out.Devices
			for dev, current := range h {
				prior := prev[dev]
				if prior != nil {
					for i := 1; i <= min(n, 11); i++ {
						if !valid(dev, at+int64(i)*fiveMinutes) {
							continue
						}
						window := rollingHour(prior, current, i)
						for _, f := range window.find(dev, at+int64(i)*fiveMinutes, nil) {
							record(f)
						}
						out.Observed++
					}
				}
				if n == 12 && valid(dev, until) {
					if !valid(dev, at) {
						prior = nil
					}
					out.Observed++
					if prior != nil {
						out.Comparable++
					}
					for _, f := range current.find(dev, until, prior) {
						record(f)
					}
				}
			}
		}
		prev = h
	}

	for _, f := range best {
		out.Items = append(out.Items, f)
	}
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if a.End != b.End {
			return a.End > b.End
		}
		if a.Device != b.Device {
			return a.Device < b.Device
		}
		return a.Kind < b.Kind
	})
	return out, nil
}

func rollingHour(previous, current *hourStats, n int) *hourStats {
	h := &hourStats{apps: map[string]*[12]int64{}}
	copy(h.slots[:], previous.slots[n:])
	copy(h.slots[12-n:], current.slots[:n])
	// 持续传输必须覆盖最后一格，忽略没有达到阈值的应用。
	for app, bins := range current.apps {
		if bins[n-1] < 10*mib {
			continue
		}
		v := new([12]int64)
		if old := previous.apps[app]; old != nil {
			copy(v[:], old[n:])
		}
		copy(v[12-n:], bins[:n])
		h.apps[app] = v
	}
	return h
}

func (q *trafficSnapshot) excludeInterrupted(ctx context.Context, cov coverage, start, end int64, id string) (int, error) {
	affected := map[string]bool{}
	clear := func(dev string, at int64) {
		if hours := cov[dev]; hours != nil {
			hours[at/hourMS*hourMS] &^= 1 << (at / minuteMS % 60)
			affected[dev] = true
		}
	}
	for _, at := range q.interrupted {
		clear(q.local, at)
	}
	rows, err := q.tx.QueryContext(ctx, `SELECT device_id,bucket_start FROM meter_minutes
 WHERE bucket_start>=? AND bucket_start<? AND (gaps>0 OR resets>0) AND (?='' OR device_id=?)`, start, end, id, id)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var dev string
		var at int64
		if err := rows.Scan(&dev, &at); err != nil {
			return 0, err
		}
		clear(dev, at)
	}
	return len(affected), rows.Err()
}
