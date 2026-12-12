package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func TestTieredHistoryAndReceiptsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := now.UnixMilli()
	open := func() *service {
		db, err := storage.Open(path, "hub")
		mustOK(t, err)
		s := newTestServiceOnDB(db)
		s.deviceID, s.hubMode, s.now = "hub", true, func() time.Time { return now }
		return s
	}
	h := open()
	post := func(payload replication.Batch) int {
		ack := readSyncResponse[replication.Ack](t, syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", payload))
		if !ack.Confirms(payload) {
			t.Fatal("invalid ACK")
		}
		return ack.Expired
	}
	var buckets []replication.Bucket
	for _, age := range []int64{1, 7, 8, 31, 32, 63, 64} {
		b := syncTestBucket(end-age*summaryBucketSize, age)
		b.Process = fmt.Sprintf("app%d", age)
		b.RuleGroup = "match"
		buckets = append(buckets, b)
	}
	batch := syncTestBatch(t, h, "mac", buckets...)
	if post(batch) != 1 {
		t.Fatal("expected explicit expiry acknowledgement")
	}
	mustOK(t, h.expireTraffic(end))
	check := func(table string, want int) {
		var got int
		mustOK(t, h.db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&got))
		if got != want {
			t.Fatalf("%s got %d want %d", table, got, want)
		}
	}
	check("minutes", 2)
	check("rollups WHERE grain=3600000", 4)
	check("rollups WHERE grain=86400000", 6)
	check("agent_minutes", 6)
	check("receipts", 6)
	mustOK(t, h.db.Close())
	h = open()
	defer h.db.Close()
	// 调整设备时钟后，跨日重传和旧值晚到均仍落在原位置。
	for _, b := range buckets {
		original := b
		b.BucketStart = end - minuteMS
		b.BucketEnd = end
		b.Upload += 5
		b.Download = 0
		b.Count = 7
		p := syncTestBatch(t, h, "mac", b, original, b)
		if b.AgentBucketStart < end-63*summaryBucketSize {
			if post(p) != 3 {
				t.Fatal("expired data resurrected")
			}
			continue
		}
		if post(p) != 0 {
			t.Fatal("retained data rejected")
		}
		rows, err := h.queryAggregate(context.Background(), "process", original.BucketStart, original.BucketStart+summaryBucketSize-1, true, "mac")
		mustOK(t, err)
		if len(rows) != 1 || rows[0].Label != b.Process || rows[0].Upload != b.Upload || rows[0].Download != original.Download || rows[0].Count != 7 {
			t.Fatalf("retry: %+v", rows)
		}
	}
	// 已归档日期首次收到另一行，同一分钟不同维度、不同设备、清空后新代次均需独立累计。
	b := buckets[4]
	b.DestinationIP = "192.0.2.14"
	other := syncTestBatch(t, h, "mac", b)
	post(other)
	post(other)
	other.Epoch = "ffffffffffffffffffffffffffffffff"
	post(other)
	post(syncTestBatch(t, h, "win", b))
	check("minutes", 2)
	for _, dim := range []string{"device", "host", "outbound", "process", "rule", "sourceIP"} {
		rows, err := h.queryAggregate(context.Background(), dim, end-63*summaryBucketSize, end-1, true)
		mustOK(t, err)
		var total int64
		for _, row := range rows {
			total += row.Upload
		}
		if total != 1+7+8+31+32+63+6*5+3*32 {
			t.Fatalf("%s upload=%d", dim, total)
		}
	}
	mustOK(t, h.expireTraffic(end+65*summaryBucketSize))
	check("minutes", 0)
	check("rollups", 0)
	check("receipts", 0)
	check("agent_minutes", 0)
	check("paths", 0)
	check("labels", 0)
	now = now.Add(65 * 24 * time.Hour)
	b.BucketStart = now.UnixMilli()
	b.BucketEnd = b.BucketStart + minuteMS
	if post(syncTestBatch(t, h, "mac", b)) != 1 {
		t.Fatal("expired placement remapped")
	}
}

func TestCoverageAndIdleReplication(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "agent", false, now)
	connectSyncTestAgent(t, a, h.routes())
	ctx := context.Background()
	mustOK(t, a.processConnections(ctx, &connectionsResponse{}))
	mustOK(t, a.syncOnce(ctx))
	start := now.UnixMilli()
	for _, s := range []*service{a, h} {
		points, err := s.queryTrend(context.Background(), start-minuteMS, start+minuteMS-1, minuteMS, trendFilter{}, "agent")
		mustOK(t, err)
		if len(points) != 2 || points[0].Coverage != "unobserved" || points[1].Coverage != "observed" || points[1].Upload != 0 {
			t.Fatalf("idle: %+v", points)
		}
		points, err = s.queryTrend(context.Background(), start-minuteMS, start, summaryBucketSize, trendFilter{offset: -(start - minuteMS) % summaryBucketSize}, "agent")
		mustOK(t, err)
		if points[0].Coverage != "partial" {
			t.Fatalf("%+v", points)
		}
		rows, err := s.queryAggregate(context.Background(), "host", start, start, true)
		mustOK(t, err)
		if len(rows) != 0 {
			t.Fatal("idle marker created a ranking")
		}
	}
	var last int64
	mustOK(t, h.db.QueryRow("SELECT last_upload_at FROM devices WHERE device_id='agent'").Scan(&last))
	if last != 0 {
		t.Fatal("idle sample advanced traffic timestamp")
	}
}

func TestProtectedOfflineUploadBeyondAllTiers(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	a := newSyncTestService(t, "mac", false, now)
	h := newSyncTestService(t, "hub", true, now)
	connectSyncTestAgent(t, a, h.routes())
	for _, age := range []int64{8, 35, 68} {
		mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "example.com", Upload: age}}, now.UnixMilli()-age*summaryBucketSize))
	}
	mustOK(t, a.flushAggregateBuffer())
	target := a.uploadURL
	a.uploadURL = ""
	mustOK(t, a.expireTraffic(now.UnixMilli()))
	a.uploadURL = target
	ctx := context.Background()
	b, _, err := a.readUploadBatch(ctx, 0, 0)
	mustOK(t, err)
	if len(b.Buckets) != 3 {
		t.Fatal("lost pending records")
	}
	mustOK(t, h.expireTraffic(now.UnixMilli()))
	mustOK(t, a.syncOnce(ctx))
	mustOK(t, a.expireTraffic(now.UnixMilli()))
	var n int
	mustOK(t, a.db.QueryRow("SELECT COUNT(*) FROM minutes").Scan(&n))
	if n != 0 {
		t.Fatal("acknowledged records left behind")
	}
	for _, s := range []*service{a, h} {
		rows, err := s.queryAggregate(context.Background(), "host", now.UnixMilli()-69*summaryBucketSize, now.UnixMilli(), true)
		mustOK(t, err)
		if len(rows) != 1 || rows[0].Upload != 43 {
			t.Fatalf("offline: %+v", rows)
		}
	}
}

func TestPlanBoundaries(t *testing.T) {
	for _, tc := range []struct {
		now, zone               string
		day                     int
		previous, current, next string
	}{
		{"2026-03-01", "Asia/Shanghai", 31, "2026-01-31", "2026-02-28", "2026-03-31"},
		{"2024-02-29", "Asia/Kathmandu", 29, "2024-01-29", "2024-02-29", "2024-03-29"},
		{"2026-01-02", "UTC", 30, "2025-11-30", "2025-12-30", "2026-01-30"},
		{"2026-03-09", "America/New_York", 8, "2026-02-08", "2026-03-08", "2026-04-08"},
	} {
		loc, err := time.LoadLocation(tc.zone)
		mustOK(t, err)
		parse := func(str string) time.Time {
			v, e := time.ParseInLocation("2006-01-02", str, loc)
			mustOK(t, e)
			return v
		}
		p := billingPlan{ResetDay: tc.day, loc: loc}
		c := p.cycles(parse(tc.now))
		if c.Previous != parse(tc.previous).UnixMilli() || c.Current != parse(tc.current).UnixMilli() || c.Next != parse(tc.next).UnixMilli() {
			t.Fatalf("%v: %+v", tc, c)
		}
	}
}

func TestPlanSettingsAndColdBillingEdge(t *testing.T) {
	now := time.Date(2026, 3, 23, 0, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	payload := map[string]any{"mihomo": mihomoSettings{}, "domainGroupingEnabled": true, "filterDirectTraffic": false, "retentionDays": 7, "hourlyDays": 31, "dailyDays": 63,
		"plan": billingPlan{QuotaBytes: 1000, ResetDay: 31, TimeZone: "Asia/Kathmandu", Include: []string{"proxy", "auto", "auto"}}}
	handler := s.routes()
	put := func(want int) {
		r := syncTestRequest(t, handler, "PUT", "/api/settings", payload)
		if r.Code != want {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
	}
	start := time.Date(2026, 1, 30, 18, 15, 0, 0, time.UTC).UnixMilli()
	for i, at := range []int64{start - minuteMS, start, start + minuteMS} {
		b := syncTestBucket(at, int64(i+1))
		b.Chains = `["proxy","auto"]`
		if i == 2 {
			b.Outbound = "other"
			b.Chains = `["other"]`
		}
		mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "mac", b), now.UnixMilli()))
	}
	put(200)
	mustOK(t, s.expireTraffic(now.UnixMilli()))
	if len(s.plan.Include) != 2 {
		t.Fatal("duplicate names")
	}
	mustOK(t, s.loadPolicy())
	get := func() planUsage {
		return readSyncResponse[planUsage](t, syncTestRequest(t, handler, "GET", "/api/traffic/plan?period=previous", nil))
	}
	if u := get(); u.Start != start || u.Used != 6 || u.Inexact || u.Coverage != "partial" {
		t.Fatalf("cold usage %+v", u)
	}
	b := syncTestBucket(start+2*minuteMS, 7)
	b.Outbound = "another"
	b.Chains = `["another","auto"]`
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "mac", b, b), now.UnixMilli()))
	if u := get(); u.Used != 27 || u.Inexact {
		t.Fatal(u)
	}
	rows, err := s.queryAggregate(context.Background(), "process", start, get().End-1, true)
	mustOK(t, err)
	if len(rows) != 1 || rows[0].Total != 36 {
		t.Fatalf("cycle ranking %+v", rows)
	}
	payload["retentionDays"] = 4
	put(409)
	payload["confirmShortening"] = true
	payload["hourlyDays"] = 3
	put(400)
	payload["hourlyDays"] = 31
	payload["plan"] = json.RawMessage(`{"quotaBytes":1,"timeZone":"Mars/Here","resetDay":30,"include":["P"]}`)
	put(400)
	if s.currentRetentionDays() != 7 || get().Used != 27 {
		t.Fatal("invalid request changed settings")
	}
	payload["plan"] = nil
	put(200)
	if s.plan != nil {
		t.Fatal("plan still enabled")
	}
	for _, method := range []string{"GET", "PUT"} {
		r := syncTestRequest(t, handler, method, "/api/settings/retention", map[string]any{"days": 2})
		if method == "PUT" && r.Code != http.StatusConflict {
			t.Fatal("bypassed shortening confirmation")
		}
	}
}

func TestMixedTiersUseEachMinuteOnce(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	hub := newSyncTestService(t, "hub", true, now)
	end := now.UnixMilli()
	var rows []replication.Bucket
	for i := int64(0); i < 41; i++ {
		for _, inDay := range []int64{0, minuteMS, 12 * hourMS, summaryBucketSize - minuteMS} {
			b := syncTestBucket(end-(i+1)*summaryBucketSize+inDay, i+1)
			b.RuleGroup = "match"
			rows = append(rows, b)
		}
	}
	b := syncTestBatch(t, hub, "agent", rows...)
	mustOK(t, hub.ingestBuckets(context.Background(), b, end))
	mustOK(t, hub.expireTraffic(end))
	mustOK(t, hub.ingestBuckets(context.Background(), b, end))
	for _, tc := range []struct{ from, to, grain, offset int64 }{
		{end - 41*summaryBucketSize, end - minuteMS, summaryBucketSize, 0},
		{end - 41*summaryBucketSize, end - 3*minuteMS, summaryBucketSize, 480 * minuteMS},
		{end - 23*summaryBucketSize + hourMS, end - 4*hourMS, hourMS, 0},
		{end - 6*summaryBucketSize + minuteMS, end - 75*minuteMS, 5 * minuteMS, 0},
	} {
		var want int64
		for _, r := range rows {
			if r.BucketStart >= tc.from && r.BucketStart < tc.to {
				want += r.Upload
			}
		}
		data, err := hub.queryAggregate(context.Background(), "host", tc.from, tc.to-1, true)
		mustOK(t, err)
		if len(data) != 1 || data[0].Upload != want {
			t.Fatalf("%+v ranking %+v want %d", tc, data, want)
		}
		scope, err := hub.trendScope("process", "curl", true)
		mustOK(t, err)
		scope.offset = tc.offset
		trend, err := hub.queryTrend(context.Background(), tc.from, tc.to-1, tc.grain, scope, "agent")
		mustOK(t, err)
		var sum int64
		for _, p := range trend {
			sum += p.Upload
			if p.Inexact {
				t.Fatal("complete range marked inexact")
			}
		}
		if sum != want {
			t.Fatalf("%+v got %d want %d", tc, sum, want)
		}
	}
	// 已淘汰的分钟不能再按分钟拆分，亦不能返回看似有效的空明细。
	at := end - 10*summaryBucketSize + minuteMS
	p, err := hub.queryTrend(context.Background(), at, at+minuteMS-1, minuteMS, trendFilter{})
	mustOK(t, err)
	if !p[0].Inexact || p[0].Precision != "hour" || p[0].Upload != 0 {
		t.Fatalf("%+v", p)
	}
	if _, err = hub.queryConnectionDetails(context.Background(), "process", "curl", "example.com", at, end); err == nil {
		t.Fatal("detail unavailable")
	}
}
