package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

type trendResponse struct {
	Points []trendPoint `json:"points"`
	Series []struct {
		Label  string       `json:"label"`
		Other  bool         `json:"other"`
		Points []trendPoint `json:"points"`
	} `json:"series"`
}

func trendURL(start, end, bucket int64) string {
	return fmt.Sprintf("/api/traffic/trend?start=%d&end=%d&bucket=%d", start, end, bucket)
}

func getGroupedTrend(t *testing.T, h http.Handler, base, group string, labels ...string) trendResponse {
	t.Helper()
	path := base + "&groupBy=" + group
	if labels != nil {
		raw, err := json.Marshal(labels)
		mustOK(t, err)
		path += "&labels=" + url.QueryEscape(string(raw))
	}
	got := readSyncResponse[trendResponse](t, syncTestRequest(t, h, "GET", path, nil))
	total := readSyncResponse[[]trendPoint](t, syncTestRequest(t, h, "GET", base, nil))
	if !slices.Equal(got.Points, total) || len(total) == 0 || got.Series == nil {
		t.Fatalf("grouped %s: %+v, original: %+v", path, got, total)
	}
	if labels != nil && len(got.Series) != len(labels) {
		t.Fatalf("explicit selection: %+v", got.Series)
	}
	for i, series := range got.Series {
		if labels != nil && (series.Label != labels[i] || series.Other) {
			t.Fatalf("wrong order: %+v", series)
		}
		if len(series.Points) != len(total) {
			t.Fatalf("unaligned %q: %d of %d", series.Label, len(series.Points), len(total))
		}
		for j, p := range series.Points {
			want := total[j]
			want.Upload, want.Download = p.Upload, p.Download
			want.ArchivedUpload, want.ArchivedDownload = p.ArchivedUpload, p.ArchivedDownload
			if group == "device" {
				want.Coverage = p.Coverage
			}
			if p != want {
				t.Fatalf("unaligned %q[%d]: %+v want %+v", series.Label, j, p, want)
			}
		}
	}
	return got
}

func TestTrendMondayInFixedOffset(t *testing.T) {
	const week = 7 * summaryBucketSize
	for _, offset := range []int{480, -330, 345, 0} {
		t.Run(fmt.Sprint(offset), func(t *testing.T) {
			monday := time.Date(2026, 1, 5, 0, 0, 0, 0, time.FixedZone("offset", offset*60)).UnixMilli()
			start, end := monday-minuteMS+1000, monday+week+minuteMS-1
			s := newSyncTestService(t, "local", false, time.UnixMilli(end))
			for i, at := range []int64{monday - minuteMS, monday, monday + week - minuteMS, monday + week} {
				mustOK(t, s.addToAggregateBuffer([]trafficLog{{Process: "app", Upload: 1 << i}}, at))
				if i == 1 {
					mustOK(t, s.flushAggregateBuffer())
				}
			}
			h := s.routes()
			base := trendURL(start, end, week) + fmt.Sprintf("&utcOffset=%d", offset)
			fixed := readSyncResponse[[]trendPoint](t, syncTestRequest(t, h, "GET", base, nil))
			if len(fixed) != 2 || fixed[0].Timestamp != start || fixed[1].Timestamp != monday+3*summaryBucketSize {
				t.Fatalf("legacy week buckets changed: %+v", fixed)
			}
			got := getGroupedTrend(t, h, base+"&weekStart=1", "process")
			if len(got.Points) != 3 || len(got.Series) != 1 || !slices.Equal(got.Points, got.Series[0].Points) {
				t.Fatalf("Monday boundary: %+v", got)
			}
			for i, ts := range []int64{start, monday, monday + week} {
				if p := got.Points[i]; p.Timestamp != ts || p.Upload != []int64{1, 6, 8}[i] || p.Coverage != []string{"observed", "partial", "observed"}[i] {
					t.Fatalf("week %d: %+v", i, p)
				}
			}
		})
	}
}

func TestGroupedTrendFiveDimensionsAndBuffer(t *testing.T) {
	now := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)
	at := now.UnixMilli() - 2*minuteMS
	s := newSyncTestService(t, "mac", false, now)
	mustOK(t, s.addToAggregateBuffer([]trafficLog{
		{Host: "www.foo.co.uk:443", Process: "app+one", Outbound: "alpha", RuleGroup: "match", Upload: 3, Download: 2},
		{Host: "other.net", Process: "app_two", Outbound: "beta", Upload: 7},
	}, at))
	mustOK(t, s.flushAggregateBuffer())
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "x.foo.co.uk", Process: "app+one", Outbound: "alpha", RuleGroup: "match", Upload: 1, Download: 9}}, at+minuteMS))
	s.observed = map[int64]bool{at + 2*minuteMS: true}
	h := s.routes()
	base := trendURL(at, now.UnixMilli()+2*minuteMS-1, minuteMS) + "&device=mac&summary=1"
	for _, phase := range []string{"buffer", "persisted"} {
		if phase == "persisted" {
			mustOK(t, s.flushAggregateBuffer())
		}
		for _, dim := range []string{"device", "process", "host", "outbound", "rule"} {
			got := getGroupedTrend(t, h, base, dim)
			ranking, err := s.queryAggregate(context.Background(), dim, at, now.UnixMilli()+2*minuteMS-1, false, "mac")
			mustOK(t, err)
			if len(got.Series) != len(ranking) || len(got.Series) == 0 {
				t.Fatalf("%s %s: %+v, ranking %+v", phase, dim, got, ranking)
			}
			for i, series := range got.Series {
				var up, down int64
				for _, p := range series.Points {
					up += p.Upload
					down += p.Download
				}
				r := ranking[i]
				if series.Label != r.Label || series.Other || up != r.Upload || down != r.Download || series.Points[2].Coverage != "observed" || series.Points[3].Coverage != "future" {
					t.Fatalf("%s %s: %+v, want %+v", phase, dim, series, r)
				}
			}
		}
		got := getGroupedTrend(t, h, base, "host", "missing.test", "foo.co.uk")
		if p := got.Series[0].Points[0]; p.Upload+p.Download != 0 || p.Coverage != "observed" {
			t.Fatalf("missing host: %+v", p)
		}
		if p := got.Series[1].Points; p[0].Upload != 3 || p[1].Download != 9 {
			t.Fatalf("grouped host: %+v", p)
		}
		got = getGroupedTrend(t, h, base, "process", "app_two", "app+one")
		if got.Series[0].Points[0].Upload != 7 || got.Series[1].Points[1].Download != 9 {
			t.Fatalf("raw labels: %+v", got)
		}
	}
	mustOK(t, s.updateDomainGroupingEnabled(false))
	got := getGroupedTrend(t, h, base, "host", "foo.co.uk", "www.foo.co.uk:443", "x.foo.co.uk")
	if got.Series[0].Points[0].Upload != 0 || got.Series[1].Points[0].Upload != 3 || got.Series[2].Points[1].Download != 9 {
		t.Fatalf("raw host: %+v", got)
	}
}

func TestGroupedTrendTopFiveAndUnknownRules(t *testing.T) {
	now := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)
	at := now.UnixMilli() - 2*minuteMS
	s := newSyncTestService(t, "mac", false, now)
	h := s.routes()
	base := trendURL(at, at+2*minuteMS-1, minuteMS)
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Upload: 1000}}, at))
	if got := getGroupedTrend(t, h, base, "rule"); len(got.Series) != 0 || got.Points[0].Upload != 1000 {
		t.Fatalf("unknown rules: %+v", got)
	}
	for _, label := range []string{"e", "d", "c", "b", "a"} {
		mustOK(t, s.addToAggregateBuffer([]trafficLog{{RuleGroup: label, Upload: 5}}, at))
	}
	mustOK(t, s.flushAggregateBuffer())
	if got := getGroupedTrend(t, h, base, "rule"); len(got.Series) != 5 || got.Series[4].Other {
		t.Fatalf("unexpected other: %+v", got)
	}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{RuleGroup: "z", Download: 3}, {RuleGroup: "f", Download: 2}}, at))
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{RuleGroup: "z", Download: 3}, {RuleGroup: "g", Upload: 1}}, at+minuteMS))
	got := getGroupedTrend(t, h, base, "rule")
	if len(got.Series) != 6 {
		t.Fatal(got)
	}
	for i, label := range []string{"z", "a", "b", "c", "d", ""} {
		if got.Series[i].Label != label || got.Series[i].Other != (i == 5) {
			t.Fatalf("unstable order: %+v", got.Series)
		}
	}
	other := got.Series[5].Points
	if other[0].Upload != 5 || other[0].Download != 2 || other[1].Upload != 1 || other[1].Download != 0 || got.Points[0].Upload != 1025 {
		t.Fatalf("unknown rule included in other: %+v", got)
	}
	got = getGroupedTrend(t, h, base, "rule", "g", "not-seen", "f", "a", "z")
	if got.Series[0].Points[1].Upload != 1 || got.Series[1].Points[0].Upload != 0 || got.Series[2].Points[0].Download != 2 {
		t.Fatalf("explicit rules: %+v", got)
	}
}

func TestGroupedTrendHubCoverageAndScope(t *testing.T) {
	now := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	at := now.UnixMilli() - 3*minuteMS
	idle := syncTestBucket(at+minuteMS, 0)
	idle.ObservedOnly, idle.Count = true, 0
	a := syncTestBatch(t, s, "agent-a", syncTestBucket(at, 10), idle)
	a.DisplayName = "A"
	for _, batch := range []struct {
		id string
		up int64
	}{{"agent-b", 2}, {"agent-c", 3}, {"agent-d", 4}, {"agent-e", 5}, {"agent-f", 6}, {"agent-g", 7}} {
		mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, batch.id, syncTestBucket(at+minuteMS, batch.up)), now.UnixMilli()))
	}
	mustOK(t, s.ingestBuckets(context.Background(), a, now.UnixMilli()))
	h := s.routes()
	base := trendURL(at, at+3*minuteMS-1, minuteMS)
	got := getGroupedTrend(t, h, base+"&device=all", "device")
	if len(got.Series) != 6 || got.Series[0].Label != "agent-a" || !got.Series[5].Other || got.Series[5].Points[1].Upload != 5 {
		t.Fatalf("device rank: %+v", got)
	}
	if got.Points[0].Coverage != "partial" || got.Points[1].Coverage != "observed" || got.Points[2].Coverage != "unobserved" ||
		got.Series[0].Points[0].Coverage != "observed" || got.Series[0].Points[1].Coverage != "observed" || got.Series[0].Points[1].Upload != 0 ||
		got.Series[1].Points[0].Coverage != "unobserved" || got.Series[5].Points[0].Coverage != "unobserved" || got.Series[5].Points[1].Coverage != "observed" {
		t.Fatalf("coverage: %+v", got)
	}
	got = getGroupedTrend(t, h, base+"&device=agent-a", "device", "agent-b", "agent-a", "absent")
	if got.Series[0].Points[1].Upload != 0 || got.Series[0].Points[1].Coverage != "unobserved" || got.Series[2].Points[0].Coverage != "unobserved" || !slices.Equal(got.Points, got.Series[1].Points) {
		t.Fatalf("device scope: %+v", got)
	}
	got = getGroupedTrend(t, h, base+"&device=agent-b", "process")
	if len(got.Series) != 1 || got.Series[0].Points[1].Upload != 2 || got.Series[0].Points[0].Coverage != "unobserved" {
		t.Fatalf("process scope: %+v", got)
	}
}

func TestGroupedTrendRejectsInvalidQueries(t *testing.T) {
	s := newTestService(t)
	h := s.routes()
	base := trendURL(minuteMS, 2*minuteMS-1, minuteMS)
	for _, suffix := range []string{
		"&groupBy=", "&groupBy=sourceIP", "&groupBy=bad", "&groupBy=host&groupBy=host",
		"&labels=%5B%22x%22%5D", "&groupBy=host&dimension=host&label=x", "&groupBy=device&device=!!!",
		"&groupBy=rule&labels=%5B%22unknown%22%5D", "&groupBy=rule&labels=&labels=", "&weekStart=1",
	} {
		if r := syncTestRequest(t, h, "GET", base+suffix, nil); r.Code != http.StatusBadRequest {
			t.Errorf("%q got %d", suffix, r.Code)
		}
	}
	for _, raw := range []string{"", "null", "{}", "[]", `""`, `[1]`, `[""]`, `[" "]`, `["a",null]`, `["a","a"]`, `["a\u0000"]`, `["a","b","c","d","e","f"]`, `["ok"][]`, `["` + strings.Repeat("a", 20000) + `"]`} {
		if r := syncTestRequest(t, h, "GET", base+"&groupBy=host&labels="+url.QueryEscape(raw), nil); r.Code != http.StatusBadRequest {
			t.Errorf("labels %.40q got %d", raw, r.Code)
		}
	}
	for _, path := range []string{
		trendURL(minuteMS, 2*minuteMS, 7*summaryBucketSize) + "&weekStart=0",
		trendURL(minuteMS, 2*minuteMS, 7*summaryBucketSize) + "&weekStart=1&weekStart=1",
		trendURL(1, 200000, 1) + "&groupBy=host",
	} {
		if r := syncTestRequest(t, h, "GET", path, nil); r.Code != http.StatusBadRequest {
			t.Errorf("%q got %d", path, r.Code)
		}
	}
}

func TestGroupedTrendArchivedBuckets(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli() // 周日的日归档横跨 UTC+5:45 的周一。
	hour := now.UnixMilli() - 9*summaryBucketSize
	for i, device := range []string{"a", "b"} {
		amount := int64(i + 1)
		batch := syncTestBatch(t, s, device, syncTestBucket(day+int64(i)*23*hourMS, amount),
			syncTestBucket(hour+int64(i)*58*minuteMS, amount), syncTestBucket(now.UnixMilli()-minuteMS, amount))
		mustOK(t, s.ingestBuckets(context.Background(), batch, now.UnixMilli()))
	}
	mustOK(t, s.expireTraffic(now.UnixMilli()))
	h := s.routes()
	checkSource := trackRollupReads(t, s)
	for _, tc := range []struct {
		at, grain, bucket int64
		precision, params string
	}{
		{day, summaryBucketSize, 7 * summaryBucketSize, "day", "&weekStart=1&utcOffset=345"},
		{hour, hourMS, hourMS, "hour", "&utcOffset=-210"},
	} {
		base := trendURL(tc.at, tc.at+tc.grain-1, tc.bucket) + "&summary=1" + tc.params
		got := getGroupedTrend(t, h, base, "device")
		checkSource("device_rollups")
		if len(got.Points) != 2 || len(got.Series) != 2 || got.Series[0].Label != "b" || got.Points[0].ArchivedUpload != 3 {
			t.Fatalf("archived %s: %+v", tc.precision, got)
		}
		for i, series := range got.Series {
			p, next := series.Points[0], series.Points[1]
			if !p.NoDetails || p.Precision != tc.precision || p.Inexact || !p.Archived || !next.Archived || p.Upload != int64(2-i) ||
				p.ArchivedUpload != p.Upload || p.ArchivedDownload != 2*p.Upload || next.Upload != 0 || next.ArchivedUpload != 0 {
				t.Fatalf("misplaced %s: %+v", tc.precision, series)
			}
		}
		// 裁掉原始归档的一部分后，两个刻度都不能推断，亦不能再加整桶。
		base = trendURL(tc.at+minuteMS, tc.at+tc.grain-1, tc.bucket) + tc.params
		got = getGroupedTrend(t, h, base, "host", "example.com")
		for _, p := range got.Series[0].Points {
			if !p.Inexact || !p.Archived || p.Upload+p.Download+p.ArchivedUpload+p.ArchivedDownload != 0 {
				t.Fatalf("inexact %s: %+v", tc.precision, p)
			}
		}
	}
	base := trendURL(day, now.UnixMilli()-1, summaryBucketSize) + "&utcOffset=480"
	got := getGroupedTrend(t, h, base, "process")
	if len(got.Series) != 1 || got.Series[0].Label != "curl" || !slices.Equal(got.Points, got.Series[0].Points) {
		t.Fatalf("mixed tiers: %+v", got)
	}
	var up, down int64
	for _, p := range got.Points {
		up += p.Upload
		down += p.Download
	}
	if up != 9 || down != 18 {
		t.Fatalf("mixed tiers: upload=%d download=%d", up, down)
	}
	expired := day - 35*summaryBucketSize
	got = getGroupedTrend(t, h, trendURL(expired, expired+minuteMS-1, minuteMS), "device", "a")
	if p := got.Series[0].Points[0]; p.Coverage != "expired" || p.Upload != 0 {
		t.Fatalf("expired: %+v", p)
	}
}

func TestGroupedTrendHighCardinality(t *testing.T) {
	s := newTestService(t)
	const at = 60 * minuteMS
	_, err := s.db.Exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
 INSERT INTO labels SELECT i,printf('h%06d.test',i) FROM ids;
 INSERT INTO paths SELECT id,1,id,1,1,1,1 FROM labels;
 INSERT INTO minutes SELECT ?,'local',id,1,0,1,0,1,0,0 FROM paths;
 INSERT INTO observations VALUES(?,'local',1)`, maxTrendGroups+1, at, at)
	mustOK(t, err)
	h := s.routes()
	base := trendURL(at, at+minuteMS-1, minuteMS)
	if r := syncTestRequest(t, h, "GET", base+"&groupBy=host", nil); r.Code != http.StatusBadRequest {
		t.Fatalf("unbounded automatic grouping: %d", r.Code)
	}
	got := getGroupedTrend(t, h, base, "host", "h000001.test")
	if got.Points[0].Upload != maxTrendGroups+1 || got.Series[0].Points[0].Upload != 1 {
		t.Fatalf("explicit selection lost data: %+v", got)
	}
}

func TestGroupedTrendOneSnapshotDuringFlushAndIngest(t *testing.T) {
	now := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	at := now.UnixMilli()
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Process: "app", Upload: 3}}, at))
	mustOK(t, s.flushAggregateBuffer())
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Process: "app", Upload: 5}}, at))
	late := syncTestBatch(t, s, "remote", syncTestBucket(at, 11))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := s.db.Conn(ctx)
	mustOK(t, err)
	// 在排行榜读第一条已落盘记录时暂停，写入会同时改变排行首项、总量和设备范围。
	paused, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	mustOK(t, conn.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("pause_trend", func(n int64) int64 {
			once.Do(func() {
				close(paused)
				select {
				case <-resume:
				case <-ctx.Done():
				}
			})
			return n
		}, false)
	}))
	_, err = conn.ExecContext(ctx, `CREATE TEMP VIEW minutes AS
 SELECT bucket_start,device_id,path_id,pause_trend(upload) AS upload,download,count FROM main.minutes`)
	mustOK(t, err)
	mustOK(t, conn.Close())
	h := s.routes()
	base := trendURL(at, at+minuteMS-1, minuteMS)
	req := localTestRequest("GET", base+"&groupBy=process", nil).WithContext(ctx)
	done := make(chan trafficResult, 1)
	go func() { done <- s.handleTrend(req) }()
	select {
	case <-paused:
	case result := <-done:
		t.Fatalf("read finished before pause: %+v", result)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mustOK(t, s.flushAggregateEntriesContext(ctx, func(*aggregatedEntry) bool { return true }))
	mustOK(t, s.ingestBuckets(ctx, late, at))
	close(resume)
	result := <-done
	got, ok := result.data.(groupedTrend)
	if !ok || len(got.Series) != 1 || got.Series[0].Label != "app" || got.Points[0].Upload != 8 || !slices.Equal(got.Points, got.Series[0].Points) {
		t.Fatalf("mixed snapshot: %+v", result)
	}
	latest := getGroupedTrend(t, h, base, "process")
	if len(latest.Series) != 2 || latest.Series[0].Label != "curl" || latest.Series[1].Points[0].Upload != 8 || latest.Points[0].Upload != 19 {
		t.Fatalf("latest: %+v", latest)
	}
}
