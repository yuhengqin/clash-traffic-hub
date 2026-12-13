package monitor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
)

// 同名节点来自不同订阅，两个设备先报部分累计，等到明细过期再跨校时边界补报。
// 独立参考值直接按生成时刻与费率累加，不从存储、套餐或查询代码读取。
func TestChargesAndMeterAfterArchivedReplay(t *testing.T) {
	ctx := context.Background()
	first := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)
	now := first
	hub := newSyncTestService(t, "hub", true, now)
	hub.now = func() time.Time { return now }
	edit := makePlan("A")
	edit.TimeZone = "Asia/Kathmandu"
	edit.Include = []string{"shared"}
	edit.Providers = []string{"one"}
	edit.Rates = map[string]int64{"shared": 1500}
	_, err := hub.saveSubscription(ctx, edit)
	mustOK(t, err)
	edit.Name, edit.TimeZone, edit.Revision = "B", "UTC", 1
	edit.ResetDay, edit.Since = 0, first.UnixMilli()
	edit.Providers = []string{"two"}
	edit.Rates = map[string]int64{"shared": 250}
	_, err = hub.saveSubscription(ctx, edit)
	mustOK(t, err)

	// UTC+05:45 的当地 3 月 1 日落在闰日的 18:15，前后各一分钟均有流量。
	reset := time.Date(2024, 2, 29, 18, 15, 0, 0, time.UTC).UnixMilli()
	switchAt := time.Date(2024, 2, 6, 18, 16, 0, 0, time.UTC).UnixMilli()
	now = time.UnixMilli(switchAt - 1).UTC()
	edit.ID, edit.Revision, edit.Name, edit.TimeZone, edit.Since, edit.ResetDay = 1, 2, "A", "Asia/Kathmandu", 0, 1
	edit.Rates = map[string]int64{"shared": 333}
	edit.Providers = []string{"one"}
	_, err = hub.saveSubscription(ctx, edit)
	mustOK(t, err)

	var expected [3]int64
	var total, filtered, linked int64
	var late []replication.Batch
	var sources = []string{"one", "two"}
	for day := 0; day < 58; day++ {
		now = first.AddDate(0, 0, day+1)
		for j, device := range []string{"mac", "windows"} {
			var partial, full []replication.Bucket
			for n := 0; n < 8; n++ {
				at := first.AddDate(0, 0, day).Add(time.Duration(18*60+12+n) * time.Minute).UnixMilli()
				provider := sources[(j+n)%2]
				bytes := int64(11 + 7*n + 3*j + day)
				b := syncTestBucket(at, bytes)
				b.Download = 2*bytes + 1
				b.Host = fmt.Sprintf("host-%d.example.org", n)
				b.Process = []string{"tool", "browser"}[n%2]
				b.Outbound = "shared"
				b.Chains = fmt.Sprintf(`{"nodes":["shared","group"],"providers":["%s"]}`, provider)
				cost := b.Upload + b.Download
				total += cost
				linked += cost + 11
				if provider == "one" {
					rate := int64(1500)
					if at >= switchAt {
						rate = 333
					}
					slot := 0
					if at >= reset {
						slot = 1
					}
					expected[slot] += cost * rate
					if b.Process == "tool" {
						filtered += cost
					}
				} else {
					expected[2] += cost * 250
				}
				m := syncTestBucket(at, 0)
				m.ObservedOnly, m.Count = true, 0
				m.Meter = &replication.Meter{Samples: 1, LinkedUp: 1, ControllerUp: 1}
				early := b
				early.Download = 1
				early.Upload = 1
				partial = append(partial, early, m)
				// 后到的同一分钟携带新的校时偏移，不得从原账期挪走。
				b.BucketStart += 8 * minuteMS
				b.BucketEnd += 8 * minuteMS
				m.BucketStart = b.BucketStart
				m.BucketEnd = b.BucketEnd
				m.Meter = &replication.Meter{Samples: 2, LinkedUp: cost + 11, ControllerUp: cost + 19}
				full = append(full, m, b)
			}
			mustOK(t, hub.ingestBuckets(ctx, syncTestBatch(t, hub, device, partial...), now.UnixMilli()))
			late = append(late, syncTestBatch(t, hub, device, full...))
		}
	}
	now = first.AddDate(0, 0, 59)
	mustOK(t, hub.expireTraffic(now.UnixMilli()))
	for i := len(late) - 1; i >= 0; i-- {
		for retry := 0; retry < 2; retry++ {
			mustOK(t, hub.ingestBuckets(ctx, late[i], now.UnixMilli()))
		}
	}
	h := hub.routes()
	period := func(kind string) []subscriptionUsage {
		return readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, h, "GET", "/api/traffic/subscriptions?period="+kind, nil))
	}
	prev, current := period("previous"), period("current")
	if len(prev) != 1 || len(current) != 2 || prev[0].End != reset || current[0].Start != reset {
		t.Fatal("wrong billing schedule")
	}
	for i, u := range []subscriptionUsage{prev[0], current[0], current[1]} {
		var sum int64
		for _, day := range u.Days {
			sum += day.Bytes
		}
		if u.Inexact || u.Pending || sum != u.Used || u.Used != (expected[i]+500)/1000 || u.MissingSource != 0 || u.Forecast != nil {
			t.Fatalf("plan %s used=%d want=%d daily=%d inexact=%t missing=%d", u.Name, u.Used, (expected[i]+500)/1000, sum, u.Inexact, u.MissingSource)
		}
	}
	spec, _, err := parseExplore(`{"conditions":[{"field":"provider","values":["one"]},{"field":"host","values":["example.org"]},{"field":"process","values":["browser"],"exclude":true}],"groups":[{"field":"host","name":"Mirror","values":["example.org"]}]}`)
	mustOK(t, err)
	selection, err := hub.explore(ctx, "", first.UnixMilli(), now.UnixMilli(), 0, spec)
	mustOK(t, err)
	if selection.Inexact || selection.Download+selection.Upload != filtered || len(selection.Ranks["host"]) != 1 || selection.Ranks["host"][0].Label != "Mirror" {
		t.Fatal("filter changed after retirement", selection.Upload+selection.Download, filtered)
	}
	control, err := hub.explore(ctx, "", first.UnixMilli(), now.UnixMilli(), 0, pathSelector{})
	mustOK(t, err)
	if control.Upload+control.Download != total {
		t.Fatal("total changed", control.Upload+control.Download, total)
	}
	m, err := hub.meterRange(ctx, "", first.UnixMilli(), now.UnixMilli()-1)
	mustOK(t, err)
	var observed, extra int64
	for _, device := range m.Devices {
		observed += device.LinkedUp
		extra += device.ResidualUp
	}
	if observed != linked || extra != 58*2*8*8 {
		t.Fatal(observed, linked, extra)
	}
	t.Logf("928 samples with two deliveries after retirement, raw=%d linked=%d filtered=%d", total, observed, filtered)
}
