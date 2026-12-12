package monitor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
)

const sourcesPath = "/api/traffic/subscription-sources"

func TestObservedSubscriptionSourcesWithoutPlans(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 14, 33, 30, 0, time.UTC)
	h := newSyncTestService(t, "lenovo", true, now)
	handler := h.routes()
	local := []trafficLog{
		{Outbound: "same", Chains: []string{"same", "auto"}, Upload: 200},
		{Outbound: "skip", Chains: []string{"skip", "direct"}, Upload: 77},
		{Outbound: "Unknown", Chains: []string{"Unknown"}, Upload: 17},
		{Outbound: "REJECT", Chains: []string{"REJECT"}, Upload: 13},
	}
	mustOK(t, h.addToAggregateBuffer(local, now.UnixMilli()))
	start := now.Truncate(time.Minute).UnixMilli()
	b := syncTestBucket(start-minuteMS, 100)
	b.Outbound = "same"
	b.Chains = `["same","select"]`
	known := syncTestBucket(start-2*minuteMS, 40)
	known.Outbound = "same"
	known.Chains = `{"nodes":["same","auto"],"providers":["P","Q"]}`
	old := syncTestBucket(start-31*summaryBucketSize, 900)
	batch := syncTestBatch(t, h, "mac", b, known, old)
	total := int64(1000)
	batch.Providers = &replication.ProviderSnapshot{Fetched: start, Items: []replication.ProviderUsage{
		{Name: "P", Total: &total}, {Name: "inactive", Total: &total},
	}}
	for i := 0; i < 2; i++ {
		mustOK(t, h.ingestBuckets(ctx, batch, now.UnixMilli()))
	}
	plans := readSyncResponse[[]subscriptionUsage](t, dashboardRequest(handler, "GET", "/api/traffic/subscriptions", true, ""))
	if len(plans) != 0 {
		t.Fatal("invented a plan")
	}
	rec := dashboardRequest(handler, "GET", sourcesPath+"?device=mac", true, "")
	v := readSyncResponse[subscriptionSources](t, rec)
	if v.Start != now.Truncate(24*time.Hour).AddDate(0, 0, -29).UnixMilli() || v.Until != now.UnixMilli()+1 || len(v.Devices) != 2 || strings.Contains(rec.Body.String(), "inactive") || strings.Contains(rec.Body.String(), "quotaBytes") || strings.Contains(rec.Body.String(), "reports") {
		t.Fatal(rec.Body.String())
	}
	a, bdev := v.Devices[1], v.Devices[0]
	if a.Device != "lenovo" || a.Bytes != 200 || a.UnknownBytes != 17 || len(a.Nodes) != 1 || a.Coverage != "partial" {
		t.Fatal(a)
	}
	if bdev.Device != "mac" || bdev.Bytes != 420 || len(bdev.Nodes) != 2 || bdev.Nodes[0].Bytes != 300 || len(bdev.Nodes[1].Providers) != 2 {
		t.Fatal(bdev)
	}
	for _, path := range []string{"/api/subscriptions", "/api/subscriptions/providers"} {
		if rec := dashboardRequest(handler, "GET", path, true, ""); rec.Code != 403 {
			t.Fatal("LAN settings", path, rec.Code)
		}
	}
	if r := dashboardRequest(handler, "POST", sourcesPath, true, ""); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := syncTestRequest(t, handler, "POST", sourcesPath, nil); r.Code != 405 {
		t.Fatal(r.Code)
	}
	mustOK(t, h.db.Close())
	if r := syncTestRequest(t, handler, "GET", sourcesPath, nil); r.Code != 500 {
		t.Fatal(r.Code)
	}
}

func TestDeviceOnlyPlanKeepsScopeAndEvidence(t *testing.T) {
	now := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	h := newSyncTestService(t, "hub", true, now)
	ctx := context.Background()
	start := now.AddDate(0, 0, -2).UnixMilli()
	handler := h.routes()
	for i, id := range []string{"mac", "lenovo"} {
		b := syncTestBucket(start, int64(1+i)*100)
		b.Chains = `{"nodes":["proxy","select"],"providers":["P"]}`
		d := syncTestBucket(start+minuteMS, 222)
		d.Outbound = "DIRECT"
		d.Chains = `["DIRECT","select"]`
		batch := syncTestBatch(t, h, id, b, d)
		batch.More = id == "lenovo"
		batch.Providers = &replication.ProviderSnapshot{Fetched: start, Items: []replication.ProviderUsage{{Name: "P"}}}
		mustOK(t, h.ingestBuckets(ctx, batch, now.UnixMilli()))
	}
	for i := int64(0); i <= 48; i++ {
		_, err := h.db.Exec("INSERT OR REPLACE INTO observations VALUES(?,?,?)", start+i*hourMS, "mac", int64(1)<<60-1)
		mustOK(t, err)
	}
	save := func(body map[string]any, want int) {
		t.Helper()
		r := syncTestRequest(t, handler, "PUT", "/api/subscriptions", body)
		if r.Code != want {
			t.Fatalf("got %d want %d %s", r.Code, want, r.Body.String())
		}
	}
	edit := map[string]any{"device": "mac", "name": "A", "quotaBytes": 1000, "resetDay": 1, "timeZone": "UTC", "active": true, "allProxies": true}
	save(edit, 200)
	edit["revision"] = 1
	edit["id"] = 1
	edit["device"] = "lenovo"
	save(edit, 400)
	edit["id"] = 0
	edit["name"] = "B"
	for _, bad := range []string{"", "all", "unknown", "mac!"} {
		edit["device"] = bad
		save(edit, 400)
	}
	edit["device"] = "mac"
	edit["providers"] = []string{"P"}
	save(edit, 400)
	edit["allProxies"] = false
	save(edit, 200)
	edit["revision"] = 2
	edit["device"] = "lenovo"
	edit["name"] = "C"
	save(edit, 200)
	usages := readSyncResponse[[]subscriptionUsage](t, dashboardRequest(handler, "GET", "/api/traffic/subscriptions", true, ""))
	if len(usages) != 3 {
		t.Fatal(usages)
	}
	for _, v := range usages[:2] {
		if v.Raw != 300 || v.Pending || v.Coverage != "observed" || v.Forecast == nil || *v.Forecast != 4650 || v.MissingSource != 0 || len(v.Top["device"]) != 1 || v.Top["device"][0].Name != "mac" {
			t.Fatal(v)
		}
	}
	if len(usages[1].Reports) != 1 || usages[1].Reports[0].Device != "mac" {
		t.Fatal(usages[1])
	}
	if v := usages[2]; v.Used != 600 || !v.Pending || v.Forecast != nil || len(v.Reports) != 1 || v.Reports[0].Device != "lenovo" {
		t.Fatal(v)
	}
}

func TestCompatibleGroupsAreNotSubscriptionReports(t *testing.T) {
	s := newSyncTestService(t, "mac", false, time.Now())
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"providers":{"default":{"vehicleType":"Compatible"},"policy":{"vehicleType":"Compatible"},"selector":{"vehicleType":"compatible","subscriptionInfo":{}},"file":{"vehicleType":"File"},"billing":{"vehicleType":"HTTP","subscriptionInfo":{"Total":555}}}}`)
	}))
	defer controller.Close()
	s.setMihomoSettings(mihomoSettings{URL: controller.URL})
	mustOK(t, s.refreshProviders(context.Background()))
	if got := s.providerReports(); len(got) != 2 || got[0].Name != "billing" || got[1].Name != "file" {
		t.Fatal(got)
	}
}

func TestSameOutletKeepsDeviceAndProviderAfterRollup(t *testing.T) {
	now := time.Date(2026, 3, 2, 11, 0, 0, 0, time.UTC)
	h := newSyncTestService(t, "hub", true, now)
	h.now = func() time.Time { return now }
	ctx := context.Background()
	at := now.Add(-time.Hour).UnixMilli()
	for _, row := range []struct {
		device, provider string
		n                int64
	}{
		{"mac", "P", 10}, {"mac", "Q", 20}, {"lenovo", "P", 30},
	} {
		b := syncTestBucket(at, row.n)
		b.Chains = fmt.Sprintf(`{"nodes":["proxy","group"],"providers":[%q]}`, row.provider)
		mustOK(t, h.ingestBuckets(ctx, syncTestBatch(t, h, row.device, b), now.UnixMilli()))
	}
	e := makePlan("shared")
	e.Providers = nil
	e.Include = []string{"proxy"}
	e.Rates = nil
	_, err := h.saveSubscription(ctx, e)
	mustOK(t, err)
	verify := func() {
		t.Helper()
		handler := h.routes()
		v := readSyncResponse[[]subscriptionUsage](t, dashboardRequest(handler, "GET", "/api/traffic/subscriptions", true, ""))[0]
		rows := v.Top["outbound"]
		if v.Used != 180 || len(rows) != 3 || rows[0].Device != "lenovo" || rows[0].Providers[0] != "P" || rows[0].Bytes != 90 || rows[1].Device != "mac" || rows[1].Providers[0] != "Q" || rows[1].Bytes != 60 || rows[2].Device != "mac" || rows[2].Providers[0] != "P" || rows[2].Bytes != 30 {
			t.Fatal(rows)
		}
		d := readSyncResponse[subscriptionSources](t, dashboardRequest(handler, "GET", sourcesPath, true, ""))
		if len(d.Devices) != 2 || d.Devices[0].Bytes != 90 || d.Devices[1].Bytes != 90 || len(d.Devices[1].Nodes) != 2 {
			t.Fatal(d)
		}
	}
	verify()
	now = now.AddDate(0, 0, 15)
	mustOK(t, h.expireTraffic(now.UnixMilli()))
	var n int
	mustOK(t, h.db.QueryRow("SELECT COUNT(*) FROM minutes WHERE bucket_start=?", at).Scan(&n))
	if n != 0 {
		t.Fatal("minute was not archived")
	}
	verify()
}
