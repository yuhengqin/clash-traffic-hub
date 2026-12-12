package monitor

import (
	"context"
	"testing"
	"time"
	"traffic-monitor/internal/replication"
)

func TestManualReadingCountsOnlyLaterCompletedProxyMinutes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 12, 10, 10, 20, 0, time.UTC)
	h := newSyncTestService(t, "center", true, now)
	h.now = func() time.Time { return now }
	handler := h.routes()
	base := now.Truncate(time.Minute).UnixMilli() - 3*minuteMS
	bucket := func(at, used int64) replication.Bucket {
		b := syncTestBucket(at, used)
		b.Download = 0
		b.Chains = `["proxy"]`
		return b
	}
	direct := bucket(base+minuteMS, 55)
	direct.Outbound = "DIRECT"
	direct.Chains = `["DIRECT"]`
	batch := syncTestBatch(t, h, "east", bucket(base-minuteMS, 100), bucket(base, 900), bucket(base+minuteMS, 50), bucket(base+2*minuteMS, 20), bucket(base+3*minuteMS, 10), direct)
	mustOK(t, h.ingestBuckets(ctx, batch, now.UnixMilli()))
	mustOK(t, h.ingestBuckets(ctx, syncTestBatch(t, h, "west", bucket(base+minuteMS, 5000)), now.UnixMilli()))
	body := map[string]any{"name": "A", "device": "east", "active": true, "resetDay": 1, "timeZone": "UTC", "allProxies": true, "quotaBytes": 10000,
		"reading": map[string]any{"at": base, "usedBytes": 4000}, "rates": map[string]int{"proxy": 1500}}
	put := func(code int) {
		t.Helper()
		rec := syncTestRequest(t, handler, "PUT", "/api/subscriptions", body)
		if rec.Code != code {
			t.Fatalf("got %d want %d: %s", rec.Code, code, rec.Body.String())
		}
	}
	put(200)
	put(409)
	read := func(period string) subscriptionUsage {
		t.Helper()
		return readSyncResponse[[]subscriptionUsage](t, dashboardRequest(handler, "GET", "/api/traffic/subscriptions?period="+period, true, ""))[0]
	}
	v := read("current")
	if v.Used != 1620 || v.Manual == nil || v.Manual.Used != 4105 || v.Manual.Added != 105 || v.Manual.Base != 4000 || v.Manual.Partial || v.Manual.Forecast == nil || v.Manual.Budget == nil || v.Forecast != nil {
		t.Fatalf("local %+v manual %+v", v, v.Manual)
	}
	if read("previous").Manual != nil {
		t.Fatal("reading leaked to previous cycle")
	}
	// 读数前的补传不改变校准值。其后的补传仅增加差额，重复投递不再计入。
	late := syncTestBatch(t, h, "east", bucket(base, 950), bucket(base+minuteMS, 60))
	for i := 0; i < 2; i++ {
		mustOK(t, h.ingestBuckets(ctx, late, now.UnixMilli()))
	}
	v = read("current")
	if v.Used != 1710 || v.Manual.Used != 4120 || v.Manual.Added != 120 {
		t.Fatal(v, v.Manual)
	}
	late.More = true
	mustOK(t, h.ingestBuckets(ctx, late, now.UnixMilli()))
	if m := read("current").Manual; !m.Partial || m.Forecast != nil || m.Budget != nil {
		t.Fatal(m)
	}
	late.More = false
	mustOK(t, h.ingestBuckets(ctx, late, now.UnixMilli()))
	body["revision"], body["id"] = 1, 1
	body["reading"] = map[string]any{"at": base + minuteMS, "usedBytes": 7000}
	put(200)
	if m := read("current").Manual; m.Used != 4120 {
		t.Fatal(m)
	}
	now = now.Add(time.Minute)
	if m := read("current").Manual; m.Used != 7045 || m.Added != 45 || m.Partial {
		t.Fatal(m)
	}
	now = now.AddDate(0, 0, 12)
	mustOK(t, h.expireTraffic(now.UnixMilli()))
	var n int
	mustOK(t, h.db.QueryRow("SELECT COUNT(*) FROM minutes WHERE device_id='east'").Scan(&n))
	if n > 0 {
		t.Fatal("not archived")
	}
	if m := read("current").Manual; m.Used != 7045 || !m.Partial || m.Forecast != nil || m.Budget != nil {
		t.Fatal(m)
	}
	now = time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	if v := read("current"); v.Manual != nil || v.Used != 0 || v.Quota != 10000 {
		t.Fatal(v)
	}
}

func TestManualReadingGuardrails(t *testing.T) {
	now := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)
	h := newSyncTestService(t, "hub", true, now)
	handler := h.routes()
	at := now.UnixMilli()
	body := map[string]any{"name": "A", "device": "hub", "active": true, "resetDay": 1, "timeZone": "UTC", "allProxies": true, "quotaBytes": 1024}
	put := func(code int) {
		t.Helper()
		r := syncTestRequest(t, handler, "PUT", "/api/subscriptions", body)
		if r.Code != code {
			t.Fatalf("got %d instead of %d: %s", r.Code, code, r.Body.String())
		}
	}
	for _, reading := range []map[string]any{
		{"at": at}, {"usedBytes": 0}, {"at": at + minuteMS, "usedBytes": 11}, {"at": at - 1, "usedBytes": 11},
		{"at": at - 6*summaryBucketSize, "usedBytes": 11}, {"at": at, "usedBytes": -1}, {"at": at, "usedBytes": 1 << 53},
	} {
		body["reading"] = reading
		put(400)
	}
	body["reading"] = map[string]any{"at": at, "usedBytes": 0}
	body["flClash"] = true
	put(400)
	body["flClash"] = false
	body["resetDay"], body["since"] = 0, at
	put(400)
	body["resetDay"], body["since"] = 1, 0
	body["allProxies"], body["include"] = false, []string{"proxy"}
	put(400)
	body["allProxies"], body["include"] = true, nil
	body["quotaBytes"] = 0
	put(400)
	body["quotaBytes"] = 1024
	put(200)
	got := readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, handler, "GET", "/api/traffic/subscriptions", nil))[0]
	if got.Manual == nil || got.Manual.Used != 0 || got.Manual.Budget == nil || got.Manual.Forecast == nil || *got.Manual.Forecast != 0 {
		t.Fatal(got.Manual)
	}
}
