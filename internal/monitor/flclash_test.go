package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
)

func TestReadOnlyProfileNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test provider #1.sqlite")
	ctx := context.Background()
	if _, err := flClashUsage(ctx, path, 1); !errors.Is(err, errProfileUnavailable) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing cache created")
	}
	db, err := sql.Open("sqlite3", path)
	mustOK(t, err)
	defer db.Close()
	// 不提供任何地址或名称列，限制可用输入。
	_, err = db.Exec("CREATE TABLE profiles(id INTEGER PRIMARY KEY,subscription_info TEXT,last_update_date INTEGER)")
	mustOK(t, err)
	for i, info := range []string{
		`{"upload":1,"download":2,"total":400,"expire":1800000000,"notes":"private.example"}`,
		`{"upload":0,"download":0,"total":10}`,
		`{"upload":1,"total":10}`,
		`{"upload":-1,"download":20,"total":10}`,
		`{"upload":9007199254740991,"download":20,"total":10}`,
		`{"upload":1,"download":2,"total":"10"}`,
		`{"upload":1,"download":2,"total":10,"expire":1800000000000}`,
		`{"upload":1,`,
	} {
		_, err = db.Exec("INSERT INTO profiles VALUES(?,?,?)", i+1, info, 1700000000)
		mustOK(t, err)
	}
	report, err := flClashUsage(ctx, path, 1)
	mustOK(t, err)
	if *report.Used != 3 || report.Total != 400 || report.Expire != 1800000000000 || report.Updated != 1700000000000 {
		t.Fatal(report)
	}
	raw, err := json.Marshal(report)
	mustOK(t, err)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "notes") {
		t.Fatal("extra metadata copied")
	}
	zero, err := flClashUsage(ctx, path, 2)
	mustOK(t, err)
	if zero.Used == nil || *zero.Used != 0 || zero.Expire != 0 {
		t.Fatal(zero)
	}
	for i := int64(3); i <= 9; i++ {
		if _, err = flClashUsage(ctx, path, i); !errors.Is(err, errProfileUnavailable) {
			t.Fatalf("invalid profile %d accepted: %v", i, err)
		}
	}
	if _, err = readFlClash(ctx, 1, "https://example.org"); !errors.Is(err, errProfileUnavailable) {
		t.Fatal("external controller read local profile")
	}
	t.Setenv("TRAFFIC_MONITOR_FLCLASH_PROFILE", "invalid")
	if _, err := loadConfig(); err == nil {
		t.Fatal("invalid profile accepted")
	}
}

func TestProfileForecastIsSeparateAndCurrentOnly(t *testing.T) {
	now := time.Date(2026, 3, 3, 1, 0, 0, 0, time.UTC)
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	ctx := context.Background()
	a := newSyncTestService(t, "mac", false, now)
	h := newSyncTestService(t, "hub", true, now)
	handler := h.routes()
	connectSyncTestAgent(t, a, handler)
	used := int64(100)
	report := replication.FlClashUsage{Used: &used, Total: 1000, Updated: start + 2*summaryBucketSize}
	a.setProvidersLocked("mac", &replication.ProviderSnapshot{Fetched: now.UnixMilli(), Items: []replication.ProviderUsage{}, FlClash: &report})
	mustOK(t, a.syncOnce(ctx))
	e := makePlan("A")
	e.Device = "mac"
	e.FlClash = true
	e.Quota = 1000
	if code, _ := h.saveSubscription(ctx, e); code != 400 {
		t.Fatal(code)
	}
	e.AllProxies = true
	e.Providers = nil
	e.Include = nil
	_, err := h.saveSubscription(ctx, e)
	mustOK(t, err)
	get := func(period string) subscriptionUsage {
		return readSyncResponse[[]subscriptionUsage](t, dashboardRequest(handler, "GET", "/api/traffic/subscriptions?period="+period, true, ""))[0]
	}
	u := get("current")
	if u.Raw != 0 || u.Used != 0 || u.Forecast != nil || u.Budget != nil || u.FlClash == nil || u.FlClash.Status != "current" || u.FlClash.Forecast == nil || *u.FlClash.Forecast != 1550 || u.FlClash.Exhaustion != start+20*summaryBucketSize || *u.FlClash.Budget != 31 {
		t.Fatalf("%+v %+v", u, u.FlClash)
	}
	if get("previous").FlClash != nil {
		t.Fatal("current report shown on previous cycle")
	}
	for _, tc := range []struct {
		status                 string
		updated, expire, total int64
	}{
		{"outside", start - 1, 0, 1000}, {"outside", now.UnixMilli() + 1, 0, 1000}, {"stale", start + summaryBucketSize, 0, 1000},
		{"mismatch", report.Updated, 0, 2000}, {"expires", report.Updated, report.Updated + hourMS, 1000},
	} {
		sample := report
		sample.Updated, sample.Expire, sample.Total = tc.updated, tc.expire, tc.total
		u.attachProfile(&sample)
		if u.FlClash.Status != tc.status || u.FlClash.Forecast != nil || u.FlClash.Budget != nil || (tc.status == "outside" && u.FlClash.Report != nil) {
			t.Fatalf("%+v %+v", tc, u.FlClash)
		}
	}
	// 同设备移除授权并在控制器不可用时重启，第一次心跳也必须撤下旧报告。
	restarted := newSyncTestService(t, "mac", false, now.Add(time.Second))
	connectSyncTestAgent(t, restarted, handler)
	mustOK(t, restarted.syncOnce(ctx))
	if got := get("current").FlClash; got == nil || got.Status != "unavailable" || got.Report != nil {
		t.Fatal("old profile not removed")
	}
	batch := syncTestBatch(t, h, "mac")
	batch.Providers = &replication.ProviderSnapshot{Fetched: now.UnixMilli(), FlClash: &replication.FlClashUsage{Total: 100, Updated: start}}
	if r := syncTestRequest(t, handler, "POST", "/api/ingest/buckets", batch); r.Code != 400 {
		t.Fatal(r.Code)
	}
}

func TestDeviceUsageWithNoKnownQuota(t *testing.T) {
	now := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	h := newSyncTestService(t, "local", true, now)
	handler := h.routes()
	edit := map[string]any{"device": "local", "name": "B", "resetDay": 30, "timeZone": "Asia/Shanghai", "active": true, "allProxies": true}
	if r := syncTestRequest(t, handler, "PUT", "/api/subscriptions", edit); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	mustOK(t, h.addToAggregateBuffer([]trafficLog{{Outbound: "node", Chains: []string{"node"}, Upload: 88}}, now.UnixMilli()))
	r := dashboardRequest(handler, "GET", "/api/traffic/subscriptions", true, "")
	got := readSyncResponse[[]subscriptionUsage](t, r)[0]
	if got.Start != time.Date(2026, 2, 27, 16, 0, 0, 0, time.UTC).UnixMilli() || got.End != time.Date(2026, 3, 29, 16, 0, 0, 0, time.UTC).UnixMilli() || got.Used != 88 || got.Forecast != nil || got.Budget != nil || strings.Contains(r.Body.String(), "quotaBytes") {
		t.Fatal(r.Body.String())
	}
	e := estimateUsage(0, 30*summaryBucketSize, 2*summaryBucketSize, 100, 0)
	if e.Forecast == nil || *e.Forecast != 1500 || e.Exhaustion != 0 || e.Budget != nil {
		t.Fatal(e)
	}
}
