package monitor

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func coverHours(t *testing.T, s *service, id string, start int64, hours int) {
	t.Helper()
	for i := 0; i < hours; i++ {
		_, err := s.db.Exec("INSERT OR REPLACE INTO observations VALUES(?,?,?)", start+int64(i)*hourMS, id, int64(1)<<60-1)
		mustOK(t, err)
	}
}
func TestExploreAcrossMemoryAndRollup(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 29, 0, time.UTC)
	s := newSyncTestService(t, "mac", false, now)
	lo := now.Truncate(time.Hour).UnixMilli() - hourMS
	spec, _, err := parseExplore(`{"conditions":[{"field":"process","values":["app","service"]},{"field":"host","values":["a_%.test"]},{"field":"provider","values":["airport"]},{"field":"node","values":["group"]},{"field":"rule","exclude":true,"values":["deny"]},{"field":"route","values":["proxy"]}],"groups":[{"field":"host","name":"All","values":["test"]},{"field":"host","name":"Endpoint","values":["a_%.test"]},{"field":"process","name":"Client","values":["service","app"]}]}`)
	mustOK(t, err)
	e := trafficLog{Host: "a.a_%.test", Process: "app", Outbound: "sg", Chains: []string{"sg", "group"}, Providers: []string{"airport"}, Upload: 10, Download: 22, RuleGroup: "match"}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{e}, lo-hourMS))
	a, b, c, d, f := e, e, e, e, e
	a.Host = "a.ab.test"
	b.RuleGroup = "deny"
	c.Providers = []string{"other"}
	d.Chains = []string{"DIRECT", "group"}
	f.Process = "service"
	mustOK(t, s.addToAggregateBuffer([]trafficLog{e, a, b, c, d, f}, lo))
	mustOK(t, s.addToAggregateBuffer([]trafficLog{e}, lo+hourMS))
	coverHours(t, s, "mac", lo-hourMS, 2)
	query := func() exploreResult {
		u, err := s.explore(context.Background(), "mac", lo, lo+hourMS, lo-hourMS, spec)
		mustOK(t, err)
		if u.Upload != 20 || u.Download != 44 || u.Previous == nil || *u.Previous != 32 || u.Coverage != "observed" || u.Inexact || len(u.Paths) != 1 || u.Paths[0].Host != "Endpoint" || u.Paths[0].Process != "Client" || u.Paths[0].Provider != "airport" || u.Ranks["host"][0].Previous != 32 || u.Points[0].Download != 44 {
			t.Fatalf("explore = %+v", u)
		}
		return u
	}
	first := query()
	mustOK(t, s.flushAggregateBuffer())
	if !reflect.DeepEqual(first, query()) {
		t.Fatal("flush changed results")
	}
	tx, err := s.db.Begin()
	mustOK(t, err)
	mustOK(t, storage.Expire(tx, storage.Limits{Minute: lo + hourMS}, false))
	mustOK(t, tx.Commit())
	if query().Bucket != hourMS {
		t.Fatal("expected hourly rollup")
	}
	u, err := s.explore(context.Background(), "mac", lo+minuteMS, lo+hourMS, lo-hourMS, spec)
	mustOK(t, err)
	if !u.Inexact || u.Previous != nil || !u.Points[0].Inexact || u.Upload != 0 {
		t.Fatal(u)
	}
}
func TestExploreHTTPValidationAndCoverage(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 29, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	end := now.Truncate(time.Hour).UnixMilli()
	h := s.routes()
	link := fmt.Sprintf("/api/traffic/explore?start=%d&end=%d", end-hourMS, now.UnixMilli())
	for _, bad := range []string{`{"field":"host"}`, `{"conditions":[{"field":"evil","values":["1"]}]}`, `{"compare":"yesterday"}`, `{}{}`, `{"groups":[{"field":"host","name":"A","values":["a","a"]}]}`, `{"conditions":[{"field":"route","values":["any"]}]}`, `null`} {
		if r := syncTestRequest(t, h, "GET", link+"&spec="+url.QueryEscape(bad), nil); r.Code != 400 {
			t.Fatal(bad, r.Code)
		}
	}
	for _, bad := range []string{link + "&device=bad!", fmt.Sprintf("/api/traffic/explore?start=%d&end=%d", end-2, end), fmt.Sprintf("/api/traffic/explore?start=%d&end=%d&spec=%s", end-8*summaryBucketSize, end, url.QueryEscape(`{"compare":"week"}`))} {
		if r := syncTestRequest(t, h, "GET", bad, nil); r.Code != 400 {
			t.Fatal(bad, r.Code)
		}
	}
	b := syncTestBucket(end-minuteMS, 10)
	batch := syncTestBatch(t, s, "mac", b)
	batch.More = true
	mustOK(t, s.ingestBuckets(context.Background(), batch, now.UnixMilli()))
	coverHours(t, s, "mac", end-2*hourMS, 2)
	read := func(device string) exploreResult {
		return readSyncResponse[exploreResult](t, dashboardRequest(h, "GET", link+"&device="+device, true, ""))
	}
	if u := read("mac"); u.Previous != nil || !u.Pending || u.End != end || u.Upload != 10 {
		t.Fatal(u)
	}
	batch.More = false
	mustOK(t, s.ingestBuckets(context.Background(), batch, now.UnixMilli()))
	if u := read("mac"); u.Previous == nil || *u.Previous != 0 || u.Pending || u.Upload != 10 {
		t.Fatal(u)
	}
	coverHours(t, s, "windows", end-hourMS, 1)
	if u := read("all"); u.Previous != nil {
		t.Fatal("different devices compared")
	}
}
func TestInsightsCompareOnlyCompleteDeviceHours(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	end := now.UnixMilli()
	previous := syncTestBucket(end-2*hourMS, 1)
	previous.Outbound = "old"
	b := syncTestBucket(end-minuteMS, 64*mib)
	b.Download = 0
	fresh := b
	fresh.Process = "browser"
	fresh.Host = "new.test"
	batch := syncTestBatch(t, s, "mac", previous, b, fresh)
	for i := 1; i < 6; i++ {
		old := b
		old.AgentBucketStart -= int64(i) * fiveMinutes
		old.BucketStart = old.AgentBucketStart
		old.BucketEnd = old.BucketStart + minuteMS
		old.Upload = 10 * mib
		batch.Buckets = append(batch.Buckets, old)
	}
	mustOK(t, s.ingestBuckets(context.Background(), batch, end))
	coverHours(t, s, "mac", end-2*hourMS, 2)
	for week := int64(1); week <= 2; week++ {
		coverHours(t, s, "mac", end-hourMS-7*week*summaryBucketSize, 1)
	}
	coverHours(t, s, "asleep", end-2*hourMS, 1)
	h := s.routes()
	read := func() insights {
		return readSyncResponse[insights](t, dashboardRequest(h, "GET", "/api/traffic/insights", true, ""))
	}
	v := read()
	if v.Observed != 1 || v.Comparable != 1 || v.Weekly != 1 || v.Devices != 2 || len(v.Items) != 6 {
		t.Fatal(v)
	}
	expected := map[string]int64{"burst": 128, "sustained": 114, "newRoute": 114, "newProcess": 64, "newHost": 64, "weekly": 178}
	for _, row := range v.Items {
		if row.Device != "mac" || row.Bytes != expected[row.Kind]*mib || row.End != end {
			t.Fatal(row)
		}
		delete(expected, row.Kind)
	}
	if len(expected) > 0 {
		t.Fatal(expected)
	}
	_, err := s.db.Exec("UPDATE observations SET mask=mask-1 WHERE hour=? AND device_id='mac'", end-2*hourMS)
	mustOK(t, err)
	if v = read(); v.Observed != 1 || v.Comparable != 0 || len(v.Items) != 3 {
		t.Fatal(v)
	}
	batch.More = true
	mustOK(t, s.ingestBuckets(context.Background(), batch, end))
	if v = read(); v.Pending != 1 || v.Observed != 0 || len(v.Items) > 0 {
		t.Fatal(v)
	}
	batch.More = false
	mustOK(t, s.ingestBuckets(context.Background(), batch, end))
	_, err = s.db.Exec("UPDATE observations SET mask=mask-1 WHERE hour=? AND device_id='mac'", end-hourMS)
	mustOK(t, err)
	if v = read(); v.Observed != 0 || len(v.Items) > 0 {
		t.Fatal(v)
	}
}

func TestExploreMissingProviderBeforeAndAfterArchive(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "mac", false, now)
	end := now.UnixMilli()
	coverHours(t, s, "mac", end-2*hourMS, 2)
	e := trafficLog{Process: "app", Host: "abc.example", Outbound: "proxy", Chains: []string{"proxy"}, Upload: 10}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{e}, end-2*hourMS))
	e.Providers = []string{"A"}
	d := trafficLog{Process: "app", Host: "abc.example", Outbound: "group", Chains: []string{"DIRECT", "group"}, Upload: 13}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{d, e}, end-hourMS))
	run := func() {
		for _, exclude := range []bool{false, true} {
			spec := pathSelector{extra: []queryCondition{{Field: "provider", Values: []string{"A"}, Exclude: exclude}}}
			u, err := s.explore(context.Background(), "mac", end-hourMS, end, end-2*hourMS, spec)
			mustOK(t, err)
			if u.Previous != nil || u.PreviousMissing != 10 || u.MissingSource != 0 || exclude && u.Upload != 13 || !exclude && u.Upload != 10 {
				t.Fatal(u)
			}
			v, err := s.explore(context.Background(), "mac", end-2*hourMS, end-hourMS, 0, spec)
			mustOK(t, err)
			if v.Upload != 0 || v.MissingSource != 10 || v.Points[0].MissingSourceBytes != 10 {
				t.Fatal(v)
			}
		}
	}
	run()
	mustOK(t, s.flushAggregateBuffer())
	tx, err := s.db.Begin()
	mustOK(t, err)
	mustOK(t, storage.Expire(tx, storage.Limits{Minute: end}, false))
	mustOK(t, tx.Commit())
	run()
}

func TestAnalysisIgnoresInterruptionsInComparison(t *testing.T) {
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
	end := now.UnixMilli()
	ctx := context.Background()
	for _, remote := range []bool{false, true} {
		s := newSyncTestService(t, "mac", remote, now)
		id := "mac"
		if remote {
			id = "agent"
		}
		plan := makePlan("test")
		plan.Providers = nil
		plan.Include = []string{"proxy"}
		_, err := s.saveSubscription(ctx, plan)
		mustOK(t, err)
		coverHours(t, s, id, end-48*hourMS, 49)
		m := replication.Meter{Samples: 2, Resets: 1}
		at := end - minuteMS
		if remote {
			b := syncTestBucket(at, 128*mib)
			mis := syncTestBucket(at, 0)
			mis.Meter = &m
			mis.ObservedOnly = true
			mis.Count = 0
			mustOK(t, s.ingestBuckets(ctx, syncTestBatch(t, s, id, b, mis), end))
		} else {
			mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "abc.test", Process: "app", Outbound: "proxy", Upload: 128 * mib}}, at))
			s.meters = map[int64]replication.Meter{at: m}
		}
		for i := 0; i < 2; i++ {
			u, err := s.explore(ctx, id, end-hourMS, end, end-2*hourMS, pathSelector{})
			mustOK(t, err)
			if !u.Interrupted || u.Upload != 128*mib || u.Previous != nil {
				t.Fatal(remote, u)
			}
			v, err := s.recentInsights(ctx, end, id)
			mustOK(t, err)
			if v.Interrupted != 1 || v.Observed != 0 || len(v.Items) != 0 {
				t.Fatal(v)
			}
			charge := readSyncResponse[[]subscriptionUsage](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/subscriptions", nil))[0]
			if charge.Coverage != "observed" || !charge.Interrupted || charge.Forecast != nil || charge.Used == 0 {
				t.Fatal(charge)
			}
			mustOK(t, s.flushAggregateBuffer())
		}
		coverHours(t, s, id, end, 1)
		u, err := s.explore(ctx, id, end, end+hourMS, end-hourMS, pathSelector{})
		mustOK(t, err)
		if !u.PreviousInterrupted || u.Interrupted || u.Previous != nil {
			t.Fatal(u)
		}
	}
}
func TestExploreExactHost(t *testing.T) {
	s, _, err := parseExplore(`{"conditions":[{"field":"hostExact","values":["example.com"]}]}`)
	mustOK(t, err)
	if !s.filter.match(aggregatedEntry{Host: "example.com"}) || s.filter.match(aggregatedEntry{Host: "sub.example.com"}) {
		t.Fatal(s)
	}
}

func TestFixedCapacityRanking(t *testing.T) {
	out := make([]int, 0, 20)
	for i := 0; i < 10000; i++ {
		out = keepTop(out, (i*17)%10000, func(a, b int) bool { return a > b })
	}
	if cap(out) != 20 || len(out) != 20 {
		t.Fatal(out)
	}
	for i, v := range out {
		if v != 9999-i {
			t.Fatal(out)
		}
	}
}
