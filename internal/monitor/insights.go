package monitor

import (
	"context"
	"errors"
	"net/http"
	"sort"
)

const fiveMinutes = 5 * minuteMS
const mib = 1 << 20

type finding struct {
	Kind      string `json:"kind"`
	Start     int64  `json:"start"`
	End       int64  `json:"end"`
	Device    string `json:"device"`
	Process   string `json:"process,omitempty"`
	Host      string `json:"host,omitempty"`
	Outbound  string `json:"outbound,omitempty"`
	Bytes     int64  `json:"bytes"`
	Reference int64  `json:"reference"`
	Weeks     int    `json:"weeks,omitempty"`
}
type insights struct {
	Start       int64     `json:"start,omitempty"`
	Windows     int       `json:"windows,omitempty"`
	End         int64     `json:"end"`
	Devices     int       `json:"devices"`
	Observed    int       `json:"observed"`
	Comparable  int       `json:"comparable"`
	Weekly      int       `json:"weekly"`
	Interrupted int       `json:"interrupted"`
	Pending     int       `json:"pending"`
	Items       []finding `json:"items"`
}
type appRoute struct{ app, host, out string }
type hourStats struct {
	slots  [12]int64
	apps   map[string]*[12]int64
	hosts  map[string]int64
	routes map[appRoute]int64
}

func (h *hourStats) add(e aggregatedEntry, start int64) {
	if h.apps == nil {
		h.apps = make(map[string]*[12]int64)
		h.hosts = map[string]int64{}
		h.routes = map[appRoute]int64{}
	}
	i := (e.BucketStart - start) / fiveMinutes
	n := e.Upload + e.Download
	h.slots[i] += n
	if h.apps[e.Process] == nil {
		h.apps[e.Process] = new([12]int64)
	}
	h.apps[e.Process][i] += n
	h.hosts[e.Host] += n
	h.routes[appRoute{e.Process, e.Host, e.Outbound}] += n
}
func medianBytes(samples []int64) int64 {
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	mid := len(samples) / 2
	if len(samples)%2 == 1 {
		return samples[mid]
	}
	return samples[mid-1] + (samples[mid]-samples[mid-1])/2
}
func (h *hourStats) find(id string, end int64, prev *hourStats) []finding {
	best := map[string]finding{}
	add := func(f finding) {
		f.Device, f.End = id, end
		other := best[f.Kind]
		if f.Bytes > other.Bytes || f.Bytes == other.Bytes && lessPath(pathKey{Process: f.Process, Host: f.Host, Outbound: f.Outbound}, pathKey{Process: other.Process, Host: other.Host, Outbound: other.Outbound}) {
			best[f.Kind] = f
		}
	}
	base := medianBytes(append([]int64(nil), h.slots[:11]...))
	if n := h.slots[11]; n >= 64*mib && n/3 >= base {
		add(finding{Kind: "burst", Start: end - fiveMinutes, Bytes: n, Reference: base})
	}
	for name, bins := range h.apps {
		if name == "" || name == "Unknown" {
			continue
		}
		var total, recent int64
		steady := true
		for i, n := range bins {
			total += n
			if i >= 6 {
				recent += n
				steady = steady && n >= 10*mib
			}
		}
		if steady {
			add(finding{Kind: "sustained", Start: end - 6*fiveMinutes, Process: name, Bytes: recent})
		}
		if prev != nil && prev.apps[name] == nil && total >= 64*mib {
			add(finding{Kind: "newProcess", Start: end - hourMS, Process: name, Bytes: total})
		}
	}
	if prev != nil {
		for host, n := range h.hosts {
			if host != "" && host != "Unknown" && n >= 64*mib && prev.hosts[host] == 0 {
				add(finding{Kind: "newHost", Start: end - hourMS, Host: host, Bytes: n})
			}
		}
		totals := map[[2]string]int64{}
		for r, n := range prev.routes {
			if r.out != "Unknown" && r.out != "" {
				totals[[2]string{r.app, r.host}] += n
			}
		}
		for r, n := range h.routes {
			old := totals[[2]string{r.app, r.host}]
			if old > 0 && prev.routes[r] == 0 && n >= 64*mib && r.app != "" && r.app != "Unknown" && r.host != "" && r.host != "Unknown" && r.out != "" && r.out != "Unknown" {
				add(finding{Kind: "newRoute", Start: end - hourMS, Process: r.app, Host: r.host, Outbound: r.out, Bytes: n, Reference: old})
			}
		}
	}
	items := make([]finding, 0, len(best))
	for _, v := range best {
		items = append(items, v)
	}
	return items
}

func (s *service) handleInsights(r *http.Request) trafficResult {
	id := r.URL.Query().Get("device")
	if id == "all" {
		id = ""
	}
	if id != normalizeDeviceQuery(id) {
		return trafficResult{400, errors.New("请选择有效设备")}
	}
	end := s.currentTime().UnixMilli() / minuteMS * minuteMS
	var result insights
	var err error
	if period := r.URL.Query().Get("period"); period != "" {
		loc, zoneErr := queryZone(r.URL.Query().Get("zone"))
		if zoneErr != nil || loc == nil || period != "today" && period != "7d" {
			return trafficResult{400, errors.New("请选择今天或近七天及有效时区")}
		}
		result, err = s.pastInsights(r.Context(), end, id, loc, period == "7d")
	} else {
		result, err = s.recentInsights(r.Context(), end, id)
	}
	if err != nil {
		return trafficResult{500, errors.New("无法比较近期流量，请稍后重试")}
	}
	return trafficResult{200, result}
}

// 休眠或补传中的设备独立排除，不能把缺失数据填成零。每次比较都在一个读快照内完成。
func (s *service) recentInsights(ctx context.Context, end int64, id string) (insights, error) {
	u := insights{End: end, Items: []finding{}}
	boundary := end / hourMS * hourMS
	q, err := s.readTraffic(ctx, boundary-28*summaryBucketSize-hourMS, end-1, []string{id})
	if err != nil {
		return u, err
	}
	defer q.tx.Rollback()
	cov, err := q.observedRange(ctx, end-2*hourMS, end-1, id)
	if err != nil {
		return u, err
	}
	u.Devices = len(cov)
	recentGaps, err := q.interruptions(ctx, end-hourMS, end, id)
	if err != nil {
		return u, err
	}
	prevGaps, err := q.interruptions(ctx, end-2*hourMS, end-hourMS, id)
	if err != nil {
		return u, err
	}
	current, previous := map[string]*hourStats{}, map[string]*hourStats{}
	for device, hours := range cov {
		waiting, err := q.awaitingUpload(ctx, device)
		if err != nil {
			return u, err
		}
		if waiting {
			u.Pending++
			continue
		}
		if recentGaps[device] {
			u.Interrupted++
			continue
		}
		single := coverage{device: hours}
		if single.status(end-hourMS, end, q.limits.Day) != "observed" || end-hourMS < q.limits.Minute {
			continue
		}
		current[device] = &hourStats{}
		if !prevGaps[device] && single.status(end-2*hourMS, end-hourMS, q.limits.Day) == "observed" && end-2*hourMS >= q.limits.Minute {
			previous[device] = &hourStats{}
		}
	}
	u.Observed = len(current)
	u.Comparable = len(previous)
	if len(current) == 0 {
		return u, nil
	}
	for i, m := range []map[string]*hourStats{current, previous} {
		if len(m) == 0 {
			continue
		}
		start := end - int64(i+1)*hourMS
		_, err = q.walkPaths(ctx, start, start+hourMS-1, start, fiveMinutes, id, nil, func(e aggregatedEntry, _ bool) error {
			if h := m[e.DeviceID]; h != nil {
				h.add(e, start)
			}
			return nil
		})
		if err != nil {
			return u, err
		}
	}
	for device, h := range current {
		u.Items = append(u.Items, h.find(device, end, previous[device])...)
	}
	// 同星期比较只读完整 UTC 小时，便于跨越分钟保留边界后仍精确比较。
	samples := map[string][]int64{}
	for week := 0; week <= 4; week++ {
		high := boundary - int64(week)*7*summaryBucketSize
		low := high - hourMS
		if low < q.limits.Hour {
			break
		}
		c, err := q.observedRange(ctx, low, high-1, id)
		if err != nil {
			return u, err
		}
		gaps, err := q.interruptions(ctx, low, high, id)
		if err != nil {
			return u, err
		}
		values := map[string]int64{}
		for dev := range current {
			if gaps[dev] || week > 0 && len(samples[dev]) == 0 {
				continue
			}
			if (coverage{dev: c[dev]}).status(low, high, q.limits.Day) == "observed" {
				values[dev] = 0
			}
		}
		if len(values) == 0 {
			continue
		}
		plan, err := q.selectRange(ctx, low, high-1, 0, 0)
		if err != nil {
			return u, err
		}
		if len(plan.missing) > 0 {
			continue
		}
		for _, part := range plan.spans {
			filter, args := pathFilter(nil).sql([]string{id})
			rows, err := part.group(ctx, "device_id", filter, args, q.tx)
			if err != nil {
				return u, err
			}
			for _, r := range rows {
				if _, ok := values[r.Label]; ok {
					values[r.Label] += r.Total
				}
			}
		}
		for _, e := range q.entries {
			if _, ok := values[e.DeviceID]; ok && e.BucketStart >= low && e.BucketStart < high {
				values[e.DeviceID] += e.Upload + e.Download
			}
		}
		for dev, n := range values {
			samples[dev] = append(samples[dev], n)
		}
	}
	for dev, history := range samples {
		if len(history) < 3 {
			continue
		}
		u.Weekly++
		ref := medianBytes(history[1:])
		if history[0] >= 128*mib && history[0]/2 >= ref {
			u.Items = append(u.Items, finding{Kind: "weekly", Device: dev, Start: boundary - hourMS, End: boundary, Bytes: history[0], Reference: ref, Weeks: len(history) - 1})
		}
	}
	sort.Slice(u.Items, func(i, j int) bool {
		a, b := u.Items[i], u.Items[j]
		if a.Bytes != b.Bytes {
			return a.Bytes > b.Bytes
		}
		if a.Device != b.Device {
			return a.Device < b.Device
		}
		return a.Kind < b.Kind
	})
	return u, nil
}
