package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"traffic-monitor/internal/storage"

	"traffic-monitor/internal/replication"
)

func makePlan(name string) subscriptionEdit {
	return subscriptionEdit{subscriptionCalendar: subscriptionCalendar{TimeZone: "UTC", ResetDay: 1},
		subscriptionRule: subscriptionRule{Name: name, Active: true, Quota: 10000, Providers: []string{"P"}, Include: []string{"group", "node"}, Rates: map[string]int64{"node": 1500, "group": 2000}}}
}
func TestTariffsPreserveEffectiveMinutesAfterLateReplay(t *testing.T) {
	now := time.Date(2026, 2, 5, 1, 14, 45, 0, time.UTC)
	at := now.Truncate(time.Minute).UnixMilli()
	h := newSyncTestService(t, "hub", true, now)
	h.now = func() time.Time { return now }
	handler := h.routes()
	edit := makePlan("A")
	put := func(code int) {
		t.Helper()
		r := syncTestRequest(t, handler, "PUT", "/api/subscriptions", edit)
		if r.Code != code {
			t.Fatalf("got %d want %d: %s", r.Code, code, r.Body.String())
		}
	}
	put(200)
	put(409)
	edit.Revision = 1
	edit.ID = 1
	edit.Rates["node"] = 500
	put(200)
	edit = makePlan("B")
	edit.Revision = 2
	edit.Providers = []string{"Q"}
	edit.ResetDay = 0
	edit.Since = at - minuteMS
	put(200)
	ingest := func(start, n int64, id, provider string) {
		b := syncTestBucket(start, n)
		b.Download = 0
		b.Outbound = "node"
		b.Chains = fmt.Sprintf(`{"nodes":["node","group"],"providers":[%q]}`, provider)
		p := syncTestBatch(t, h, id, b, b)
		mustOK(t, h.ingestBuckets(context.Background(), p, now.UnixMilli()))
	}
	now = now.Add(2 * time.Minute)
	ingest(at, 101, "mac", "P")
	ingest(at+minuteMS, 103, "mac", "P")
	ingest(at, 100, "win", "P")
	ingest(at, 31, "win", "Q")
	check := func(period string, want, raw int64) {
		t.Helper()
		got := readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, handler, "GET", "/api/traffic/subscriptions?period="+period, nil))
		if got[0].Raw != raw || got[0].Used != want || got[0].Inexact || got[0].Forecast != nil || got[0].Coverage != "partial" {
			t.Fatalf("%+v", got)
		}
		if period == "current" && (len(got) != 2 || got[1].Used != 47) {
			t.Fatal(got)
		}
		if period == "previous" && len(got) != 1 {
			t.Fatal(got)
		}
	}
	check("current", 353, 304)
	now = now.AddDate(0, 0, 40)
	mustOK(t, h.expireTraffic(now.UnixMilli()))
	ingest(at, 107, "mac", "P")
	check("previous", 362, 310)
	b := readSyncResponse[subscriptionBook](t, syncTestRequest(t, handler, "GET", "/api/subscriptions", nil))
	if len(b.Plans) != 2 || len(b.Plans[0].Changes) != 2 || b.Plans[0].Changes[1].From != at+minuteMS {
		t.Fatal(b)
	}
	for _, method := range []string{"GET", "PUT", "POST"} {
		for _, path := range []string{"/api/subscriptions", "/api/subscriptions/providers"} {
			if rec := dashboardRequest(handler, method, path, true, ""); rec.Code != 403 {
				t.Fatal(method, path, rec.Code)
			}
		}
	}
	if rec := dashboardRequest(handler, "GET", "/api/traffic/subscriptions", true, ""); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	edit.Revision = 3
	edit.ID = 2
	edit.Since = at
	put(400)
	edit.Since = at - minuteMS
	edit.Rates["group"] = -1
	put(400)
	edit.Rates = nil
	edit.Providers = nil
	edit.Include = nil
	put(400)
}
func TestForecastRequiresCoverageAndKnownSource(t *testing.T) {
	now := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	start := now.AddDate(0, 0, -2).UnixMilli()
	plan := makePlan("test")
	plan.Rates = nil
	plan.Quota = 3000
	_, err := s.saveSubscription(context.Background(), plan)
	mustOK(t, err)
	b := syncTestBucket(start, 100)
	b.Download = 900
	b.Chains = `{"nodes":["node","group"],"providers":["P"]}`
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "mac", b), now.UnixMilli()))
	usage := func() subscriptionUsage {
		return readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/subscriptions", nil))[0]
	}
	if u := usage(); u.Budget != nil || u.Forecast != nil {
		t.Fatal(u)
	}
	for i := int64(0); i <= 48; i++ {
		_, err = s.db.Exec("INSERT OR REPLACE INTO observations VALUES(?,?,?)", start+i*hourMS, "mac", int64(1)<<60-1)
		mustOK(t, err)
	}
	u := usage()
	if u.Budget == nil || *u.Budget != 68 || u.Forecast == nil || *u.Forecast != 15500 || u.Exhaustion == 0 || u.Used != 1000 {
		t.Fatal(u)
	}
	pending := syncTestBatch(t, s, "mac", b)
	pending.More = true
	mustOK(t, s.ingestBuckets(context.Background(), pending, now.UnixMilli()))
	if u = usage(); !u.Pending || u.Forecast != nil || u.Budget != nil {
		t.Fatal(u)
	}
	pending.More = false
	mustOK(t, s.ingestBuckets(context.Background(), pending, now.UnixMilli()))
	if u = usage(); u.Pending || u.Forecast == nil {
		t.Fatal(u)
	}
	b.Chains = `["node","group"]`
	b.Upload = 22
	b.Download = 0
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "mac", b), now.UnixMilli()))
	if u = usage(); u.MissingSource != 22 || u.Forecast != nil || u.Budget != nil {
		t.Fatal(u)
	}
}
func TestProviderReportAllowlistAndSync(t *testing.T) {
	now := time.Now().UTC()
	a := newSyncTestService(t, "mac", false, now)
	h := newSyncTestService(t, "hub", true, now)
	connectSyncTestAgent(t, a, h.routes())
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/providers/proxies" {
			t.Error("wrong path")
		}
		fmt.Fprint(w, `{"providers":{"P":{"updatedAt":"2026-01-01T00:00:00Z","proxies":[{"server":"private.example"}],"subscriptionInfo":{"Upload":25,"Download":75,"Total":500,"Expire":1800000000}},"Q":{"subscriptionInfo":{"Total":300}},"default":{},"https://private.example/":{}}}`)
	}))
	defer provider.Close()
	a.setMihomoSettings(mihomoSettings{URL: provider.URL})
	mustOK(t, a.refreshProviders(context.Background()))
	mustOK(t, a.syncOnce(context.Background()))
	got := h.providerReports()
	if len(got) != 2 || got[0].Device != "mac" || got[0].Name != "P" || *got[0].Used != 100 || *got[0].Total != 500 || got[0].Expire != 1800000000000 || got[1].Used != nil {
		t.Fatal(got)
	}
	raw, err := json.Marshal(got)
	mustOK(t, err)
	if strings.Contains(string(raw), "private.example") {
		t.Fatal("private provider data sent")
	}
	a.setMihomoSettings(mihomoSettings{})
	mustOK(t, a.syncOnce(context.Background()))
	if len(h.providerReports()) != 0 {
		t.Fatal("old provider retained")
	}
	batch := syncTestBatch(t, h, "mac")
	batch.Providers = &replication.ProviderSnapshot{Fetched: now.UnixMilli(), Items: []replication.ProviderUsage{{Name: "https://private.example"}}}
	if r := syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", batch); r.Code != 400 {
		t.Fatal(r.Code)
	}
}

func TestPendingRestartUnknownRouteAndFractionalDays(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 4, 3, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "hub.db")
	open := func() *service {
		db, err := storage.Open(path, "hub")
		mustOK(t, err)
		s := newTestServiceOnDB(db)
		s.deviceID = "hub"
		s.hubMode = true
		s.now = func() time.Time { return now }
		return s
	}
	s := open()
	p := makePlan("A")
	p.Providers = nil
	p.Include = []string{"proxy"}
	p.Rates = map[string]int64{"proxy": 500}
	_, err := s.saveSubscription(ctx, p)
	mustOK(t, err)
	a := syncTestBucket(now.Add(-24*time.Hour).UnixMilli(), 1)
	a.Download = 0
	batch := syncTestBatch(t, s, "mac", a)
	batch.More = true
	mustOK(t, s.ingestBuckets(ctx, batch, now.UnixMilli()))
	mustOK(t, s.db.Close())
	s = open()
	defer s.db.Close()
	read := func() subscriptionUsage {
		return readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/subscriptions", nil))[0]
	}
	mustOK(t, s.ingestBuckets(ctx, syncTestBatch(t, s, "mac"), now.UnixMilli()))
	if !read().Pending {
		t.Fatal("empty heartbeat cleared incomplete batch")
	}
	b := syncTestBucket(now.UnixMilli(), 1)
	b.Download = 0
	mustOK(t, s.ingestBuckets(ctx, syncTestBatch(t, s, "mac", b), now.UnixMilli()))
	s.filterDirectTraffic = true
	mustOK(t, s.processConnections(ctx, &connectionsResponse{UploadTotal: 50, Connections: []connection{testConnection("unknown", nil, 50, 0)}}))
	v := read()
	if v.Pending || v.MissingSource != 50 || v.Used != 1 || len(v.Days) != 2 || v.Days[0].Bytes+v.Days[1].Bytes != 1 {
		t.Fatal(v)
	}
}

func TestSlowerProviderRefreshCannotOverwriteNewerResult(t *testing.T) {
	ctx := context.Background()
	s := newSyncTestService(t, "mac", false, time.Now())
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var n atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := n.Add(1)
		if call == 1 {
			close(entered)
			<-release
		}
		fmt.Fprintf(w, "{\"providers\":{\"node%d\":{}}}", call)
	}))
	defer mock.Close()
	s.setMihomoSettings(mihomoSettings{URL: mock.URL})
	go func() { done <- s.refreshProviders(ctx) }()
	<-entered
	err := s.refreshProviders(ctx)
	close(release)
	mustOK(t, err)
	if <-done == nil || s.providerUnavailable || s.providerReports()[0].Name != "node2" {
		t.Fatal("late provider result won")
	}
	h := newSyncTestService(t, "hub", true, time.Now())
	b := syncTestBatch(t, h, "mac")
	for _, ts := range []int64{20, 10} {
		b.Providers = &replication.ProviderSnapshot{Fetched: ts, Items: []replication.ProviderUsage{{Name: "report"}}}
		mustOK(t, h.ingestBuckets(ctx, b, time.Now().UnixMilli()))
	}
	if h.providerReports()[0].Fetched != 20 {
		t.Fatal("hub report moved backwards")
	}
}
