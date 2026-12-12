package monitor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"traffic-monitor/internal/storage"
)

func TestQueryAggregate(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
		{BucketStart: 60_000, BucketEnd: 120_000, SourceIP: "192.168.1.2", Host: "b.com", Process: "chrome", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 20, Count: 1},
		{BucketStart: 60_000, BucketEnd: 120_000, SourceIP: "192.168.1.3", Host: "a.com", Process: "curl", Outbound: "DIRECT", Chains: `["DIRECT"]`, Upload: 10, Download: 30, Count: 1},
	})

	got, err := svc.queryAggregate("sourceIP", 1, 120_000, false)
	if err != nil {
		t.Fatalf("queryAggregate: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(got))
	}
	if got[0].Label != "192.168.1.2" || got[0].Upload != 150 || got[0].Download != 220 || got[0].Total != 370 {
		t.Fatalf("unexpected first row: %+v", got[0])
	}
}

func TestQueryTrendFillsEmptyBuckets(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
		{BucketStart: 120_000, BucketEnd: 180_000, SourceIP: "192.168.1.2", Host: "b.com", Process: "chrome", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 20, Count: 1},
	})

	got, err := svc.queryTrend(0, 180_000, 60_000, trendFilter{})
	if err != nil {
		t.Fatalf("queryTrend: %v", err)
	}

	if len(got) != 4 {
		t.Fatalf("expected 4 buckets, got %d", len(got))
	}
	if got[1].Timestamp != 60_000 || got[1].Upload != 0 || got[1].Download != 0 {
		t.Fatalf("expected empty middle bucket, got %+v", got[1])
	}
	if got[2].Timestamp != 120_000 || got[2].Upload != 50 || got[2].Download != 20 {
		t.Fatalf("unexpected populated bucket: %+v", got[2])
	}
}

func TestQueryTrendDetailArchiveCoverage(t *testing.T) {
	const day, hour = summaryBucketSize, 60 * minuteMS
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	svc := newTestService(t)
	_, err := svc.db.Exec(`
		INSERT INTO traffic_summary
			(device_id, bucket_start, bucket_end, dimension, label, secondary_label, upload, download, count)
		VALUES ('mac', ?, ?, 'total', '', '', 10, 20, 1)`, start, start+day)
	mustOK(t, err)
	_, err = svc.db.Exec(`
		INSERT INTO traffic_aggregated
			(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download, count)
		VALUES ('mac', ?, ?, '', 'a.com', '', 'curl', 'DIRECT', '[]', 'match', 2, 3, 1),
		       ('mac', ?, ?, '', 'a.com', '', 'Chrome', 'DIRECT', '[]', 'match', 4, 5, 1)`,
		start+day, start+day+minuteMS, start+2*day, start+2*day+minuteMS)
	mustOK(t, err)
	mustOK(t, storage.BackfillSummary(svc.db, start+3*day))

	t.Run("retained zero traffic for a filtered process", func(t *testing.T) {
		scope, err := svc.trendScope("process", "Chrome", false)
		mustOK(t, err)
		points, err := svc.queryTrend(start, start+3*day-1, hour, scope, "mac")
		mustOK(t, err)
		if len(points) != 72 {
			t.Fatalf("got %d hourly buckets, want 72", len(points))
		}
		for i, p := range points {
			want := trendPoint{Timestamp: start + int64(i)*hour, Archived: i < 24}
			if i == 48 {
				want.Upload, want.Download = 4, 5
			}
			if p != want {
				t.Fatalf("hour %d: got %+v, want %+v", i, p, want)
			}
		}
	})

	t.Run("partial first and last hours on an archived day", func(t *testing.T) {
		points, err := svc.queryTrend(start+minuteMS, start+day-minuteMS, hour, trendFilter{})
		mustOK(t, err)
		if len(points) != 24 {
			t.Fatalf("got %d hourly buckets, want 24", len(points))
		}
		for i, p := range points {
			if !p.Archived {
				t.Fatalf("hour %d should be archived: %+v", i, p)
			}
		}
	})

	t.Run("unrelated device", func(t *testing.T) {
		windows, err := svc.trendScope("device", "windows", false)
		mustOK(t, err)
		for device, scope := range map[string]trendFilter{"windows": {}, "all": windows} {
			points, err := svc.queryTrend(start, start+day-1, hour, scope, device)
			mustOK(t, err)
			if len(points) != 24 {
				t.Fatalf("got %d hourly buckets, want 24", len(points))
			}
			for i, p := range points {
				if p.Archived {
					t.Fatalf("device=%s: mac archive affected windows at hour %d", device, i)
				}
			}
		}
	})

	t.Run("UTC+8 days crossing UTC midnight", func(t *testing.T) {
		// 当地零点比 UTC 零点早 8 小时，中间两个当地日分别覆盖归档日的前 16 小时和后 8 小时。
		from := start - day - 8*hour
		points, err := svc.queryTrend(from, from+4*day-1, day, trendFilter{offset: 480 * minuteMS})
		mustOK(t, err)
		want := []bool{false, true, true, false}
		if len(points) != len(want) {
			t.Fatalf("got %d daily buckets, want %d", len(points), len(want))
		}
		for i, p := range points {
			if p.Timestamp != from+int64(i)*day || p.Archived != want[i] {
				t.Errorf("local day %d: got %+v, want archived=%t", i, p, want[i])
			}
		}
	})
}

func TestQueryTrendPartialDayExpiry(t *testing.T) {
	const hour = 60 * minuteMS
	day := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	// 清理条件是 bucket_end < 14:50，14:49 开始的分钟仍在保留范围。
	boundary := day + 14*hour + 49*minuteMS
	now := boundary + minuteMS + 2*summaryBucketSize
	entry := func(at int64, process string) aggregatedEntry {
		return aggregatedEntry{BucketStart: at, BucketEnd: at + minuteMS, Process: process, Host: "example.com", Upload: 1, Count: 1}
	}
	setup := func(t *testing.T) *service {
		t.Helper()
		s := newSyncTestService(t, "local", false, time.UnixMilli(now))
		mustOK(t, s.updateRetentionDays(2))
		rows := []aggregatedEntry{entry(day+8*hour, "Chrome"), entry(day+9*hour, "Chrome")}
		for at := day + 20*hour; at < day+21*hour; at += minuteMS {
			rows = append(rows, entry(at, "Viewer"))
		}
		insertTestAggregates(t, s.db, rows)
		mustOK(t, storage.BackfillSummary(s.db, now))
		return s
	}
	checkChrome := func(t *testing.T, s *service, start, end int64) {
		t.Helper()
		scope, err := s.trendScope("process", "Chrome", false)
		mustOK(t, err)
		points, err := s.queryTrend(start, end-1, minuteMS, scope)
		mustOK(t, err)
		if want := (end - start) / minuteMS; int64(len(points)) != want {
			t.Fatalf("got %d minutes, want %d", len(points), want)
		}
		for i, point := range points {
			at := start + int64(i)*minuteMS
			want := trendPoint{Timestamp: at, Archived: at < boundary}
			if point != want {
				t.Fatalf("%s: got %+v, want %+v", time.UnixMilli(at).UTC(), point, want)
			}
		}
	}

	t.Run("cleanup", func(t *testing.T) {
		s := setup(t)
		mustOK(t, s.expireTraffic(now))
		checkChrome(t, s, day+20*hour, day+21*hour)
		checkChrome(t, s, day+14*hour, day+16*hour)
		// 下一轮没有删到记录，不能把空闲的分钟标成已过期。
		mustOK(t, s.expireTraffic(now+hour))
		checkChrome(t, s, day+14*hour, day+16*hour)
	})
	t.Run("longer retention cannot restore expired minutes", func(t *testing.T) {
		s := setup(t)
		mustOK(t, s.expireTraffic(now))
		mustOK(t, s.updateRetentionDays(30))
		// 再清理一条更早的记录，验证写入的边界不会倒退。
		insertTestAggregates(t, s.db, []aggregatedEntry{entry(day-31*summaryBucketSize, "Viewer")})
		mustOK(t, s.expireTraffic(now))
		checkChrome(t, s, day+14*hour, day+16*hour)
	})
	t.Run("legacy database", func(t *testing.T) {
		s := setup(t)
		_, err := s.db.Exec("DELETE FROM traffic_aggregated WHERE bucket_start < ?", boundary)
		mustOK(t, err)
		checkChrome(t, s, day+20*hour, day+21*hour)
		checkChrome(t, s, day+14*hour, day+16*hour)
	})
}

func TestExpireTrafficHubBoundaryIsAtomic(t *testing.T) {
	day := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	now := day + 8*summaryBucketSize + minuteMS
	s := newSyncTestService(t, "local", true, time.UnixMilli(now))
	mustOK(t, s.updateRetentionDays(2))
	insertTestAggregates(t, s.db, []aggregatedEntry{
		{BucketStart: day - minuteMS, BucketEnd: day, Upload: 1, Count: 1},
		{BucketStart: day, BucketEnd: day + minuteMS, Upload: 2, Count: 1},
	})
	_, err := s.db.Exec(`CREATE TRIGGER reject_boundary BEFORE INSERT ON app_settings
		WHEN NEW.key = 'aggregate_expired_before' BEGIN SELECT RAISE(ABORT, 'write failed'); END`)
	mustOK(t, err)
	if err := s.expireTraffic(now); err == nil {
		t.Fatal("expected expiry boundary write to fail")
	}
	_, err = s.db.Exec("DROP TRIGGER reject_boundary")
	mustOK(t, err)
	// 写入失败时必须保留待删记录，否则重试不会再写入边界。
	mustOK(t, s.expireTraffic(now))
	boundary, err := loadExpiredBefore(s.db)
	mustOK(t, err)
	if boundary != day {
		t.Fatalf("Hub expiry boundary = %d, want %d", boundary, day)
	}
	var upload int64
	mustOK(t, s.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&upload))
	if upload != 2 {
		t.Fatalf("retained upload = %d, want 2", upload)
	}
}

func TestLogsResetExpiryBoundary(t *testing.T) {
	s := newTestService(t)
	_, err := s.db.Exec(`INSERT INTO app_settings(key, value) VALUES ('aggregate_expired_before', '60000')`)
	mustOK(t, err)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, localTestRequest(http.MethodDelete, "/api/traffic/logs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("clear logs: %d %s", rec.Code, rec.Body.String())
	}
	var count int
	mustOK(t, s.db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key='aggregate_expired_before'`).Scan(&count))
	if count != 0 {
		t.Fatal("clearing logs left the expiry boundary in place")
	}
}

func TestBackfillSummaryBuildsDailySummaryRows(t *testing.T) {
	svc := newTestService(t)

	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart: dayStart - 2*day,
			BucketEnd:   dayStart - 2*day + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "old.example.com",
			Outbound:    "DIRECT",
			Chains:      `["DIRECT"]`,
			Upload:      10,
			Download:    20,
			Count:       1,
		},
		{
			BucketStart: dayStart - day,
			BucketEnd:   dayStart - day + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "new.example.com",
			Outbound:    "ProxyA",
			Chains:      `["ProxyA"]`,
			Upload:      30,
			Download:    40,
			Count:       2,
		},
	})

	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}

	var rowCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_summary`).Scan(&rowCount); err != nil {
		t.Fatalf("count traffic_summary: %v", err)
	}
	if rowCount != 8 {
		t.Fatalf("expected 2 days x source/outbound/rule/total summary rows, got %d", rowCount)
	}
}

func TestQuerySummaryAggregateSecondaryAndTrend(t *testing.T) {
	svc := newTestService(t)

	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart:   dayStart - day,
			BucketEnd:     dayStart - day + 60000,
			SourceIP:      "192.168.1.8",
			Host:          "api.example.com",
			DestinationIP: "1.1.1.1",
			Process:       "curl",
			Outbound:      "ProxyA",
			Chains:        `["ProxyA"]`,
			Upload:        15,
			Download:      25,
			Count:         1,
		},
	})
	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}

	start := dayStart - day
	end := dayStart - 1
	sources, err := svc.querySummaryAggregate("sourceIP", start, end, false)
	if err != nil {
		t.Fatalf("querySummaryAggregate(sourceIP): %v", err)
	}
	if len(sources) != 1 || sources[0].Label != "192.168.1.8" || sources[0].Upload != 15 || sources[0].Download != 25 {
		t.Fatalf("unexpected source summary: %+v", sources)
	}

	hosts, err := svc.querySummarySecondary("sourceIP", "192.168.1.8", start, end)
	if err != nil {
		t.Fatalf("querySummarySecondary(sourceIP): %v", err)
	}
	if len(hosts) != 1 || hosts[0].Label != "api.example.com" {
		t.Fatalf("unexpected host secondary summary: %+v", hosts)
	}

	devices, err := svc.querySummarySecondary("host", "api.example.com", start, end)
	if err != nil {
		t.Fatalf("querySummarySecondary(host): %v", err)
	}
	if len(devices) != 1 || devices[0].Label != "192.168.1.8" {
		t.Fatalf("unexpected device secondary summary: %+v", devices)
	}

	trend, err := svc.queryTrend(start, end, day, trendFilter{summary: true, dailyDimension: "total"})
	if err != nil {
		t.Fatalf("queryTrendSummary: %v", err)
	}
	if len(trend) != 1 || trend[0].Upload != 15 || trend[0].Download != 25 {
		t.Fatalf("unexpected trend summary: %+v", trend)
	}
}

func TestQuerySummaryIncludesCurrentDayDetailFallback(t *testing.T) {
	svc := newTestService(t)

	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart: dayStart - day,
			BucketEnd:   dayStart - day + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "old.example.com",
			Outbound:    "ProxyA",
			Chains:      `["ProxyA"]`,
			Upload:      10,
			Download:    20,
			Count:       1,
		},
		{
			BucketStart: dayStart,
			BucketEnd:   dayStart + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "today.example.com",
			Outbound:    "ProxyB",
			Chains:      `["ProxyB"]`,
			Upload:      30,
			Download:    40,
			Count:       1,
		},
	})
	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}

	rows, err := svc.querySummaryAggregate("sourceIP", dayStart-day, now, false)
	if err != nil {
		t.Fatalf("querySummaryAggregate: %v", err)
	}
	if len(rows) != 1 || rows[0].Label != "192.168.1.8" || rows[0].Upload != 40 || rows[0].Download != 60 {
		t.Fatalf("expected summary plus current day fallback, got %+v", rows)
	}

	hosts, err := svc.querySummarySecondary("sourceIP", "192.168.1.8", dayStart-day, now)
	if err != nil {
		t.Fatalf("querySummarySecondary: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected both summary and current day hosts, got %+v", hosts)
	}

	trend, err := svc.queryTrend(dayStart-day, now, day, trendFilter{summary: true, dailyDimension: "total"})
	if err != nil {
		t.Fatalf("queryTrendSummary: %v", err)
	}
	if len(trend) != 2 || trend[1].Upload != 30 || trend[1].Download != 40 {
		t.Fatalf("expected summary and current day trend, got %+v", trend)
	}
}

func TestQueryAggregateIncludesBufferedData(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart: 60_000,
			BucketEnd:   120_000,
			SourceIP:    "192.168.1.2",
			Host:        "a.com",
			Process:     "chrome",
			Outbound:    "NodeA",
			Chains:      `["DIRECT"]`,
			Upload:      30,
			Download:    40,
			Count:       1,
		},
	})

	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{
		BucketStart:   120_000,
		BucketEnd:     180_000,
		SourceIP:      "192.168.1.2",
		Host:          "a.com",
		DestinationIP: "1.1.1.1",
		Process:       "chrome",
		Outbound:      "NodeA",
		Chains:        `["DIRECT"]`,
		Upload:        50,
		Download:      60,
		Count:         1,
	}

	got, err := svc.queryAggregate("sourceIP", 60_000, 180_000, false)
	if err != nil {
		t.Fatalf("queryAggregate: %v", err)
	}

	if len(got) != 1 {
		t.Fatalf("expected 1 row, got %d", len(got))
	}
	if got[0].Upload != 80 || got[0].Download != 100 || got[0].Total != 180 || got[0].Count != 2 {
		t.Fatalf("unexpected aggregated result: %+v", got[0])
	}
}

func TestSummaryAPIEndpointsUseSummaryTable(t *testing.T) {
	svc := newTestService(t)

	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart: dayStart - day,
			BucketEnd:   dayStart - day + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "api.example.com",
			Outbound:    "ProxyA",
			Chains:      `["ProxyA"]`,
			Upload:      15,
			Download:    25,
			Count:       1,
		},
	})
	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}

	start := dayStart - day
	end := dayStart - 1
	req := localTestRequest(
		http.MethodGet,
		"/api/traffic/aggregate?dimension=sourceIP&start="+strconv.FormatInt(start, 10)+"&end="+strconv.FormatInt(end, 10)+"&summary=1",
		nil,
	)
	rec := httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("aggregate summary status: %d body=%s", rec.Code, rec.Body.String())
	}
	var rows []aggregatedData
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode aggregate summary: %v", err)
	}
	if len(rows) != 1 || rows[0].Label != "192.168.1.8" || rows[0].Upload != 15 {
		t.Fatalf("unexpected aggregate summary response: %+v", rows)
	}

	req = localTestRequest(
		http.MethodGet,
		"/api/traffic/trend?start="+strconv.FormatInt(start, 10)+"&end="+strconv.FormatInt(end, 10)+"&bucket="+strconv.FormatInt(day, 10)+"&summary=1",
		nil,
	)
	rec = httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("trend summary status: %d body=%s", rec.Code, rec.Body.String())
	}
	var points []trendPoint
	if err := json.Unmarshal(rec.Body.Bytes(), &points); err != nil {
		t.Fatalf("decode trend summary: %v", err)
	}
	if len(points) != 1 || points[0].Upload != 15 || points[0].Download != 25 {
		t.Fatalf("unexpected trend summary response: %+v", points)
	}

	req = localTestRequest(
		http.MethodGet,
		"/api/traffic/details?dimension=sourceIP&primary=192.168.1.8&secondary=api.example.com&start="+strconv.FormatInt(start, 10)+"&end="+strconv.FormatInt(end, 10)+"&summary=1",
		nil,
	)
	rec = httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("details summary status: %d body=%s", rec.Code, rec.Body.String())
	}
	var details []connectionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &details); err != nil {
		t.Fatalf("decode details summary: %v", err)
	}
	if len(details) != 0 {
		t.Fatalf("expected summary details to be empty, got %+v", details)
	}
}

func TestQueryTrendRebucketsAggregatedMinuteData(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 60_000, BucketEnd: 120_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 10, Download: 20, Count: 1},
		{BucketStart: 120_000, BucketEnd: 180_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 30, Download: 40, Count: 1},
		{BucketStart: 180_000, BucketEnd: 240_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 50, Download: 60, Count: 1},
		{BucketStart: 240_000, BucketEnd: 300_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 70, Download: 80, Count: 1},
	})

	got, err := svc.queryTrend(0, 600_000, 300_000, trendFilter{})
	if err != nil {
		t.Fatalf("queryTrend: %v", err)
	}

	if len(got) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(got))
	}
	if got[0].Timestamp != 0 || got[0].Upload != 160 || got[0].Download != 200 {
		t.Fatalf("unexpected first bucket: %+v", got[0])
	}
	if got[1].Timestamp != 300_000 || got[1].Upload != 0 || got[1].Download != 0 {
		t.Fatalf("unexpected second bucket: %+v", got[1])
	}
}

func TestQueryTrendIncludesBufferedData(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 10, Download: 20, Count: 1},
	})

	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{
		BucketStart:   60_000,
		BucketEnd:     120_000,
		SourceIP:      "192.168.1.2",
		Host:          "a.com",
		DestinationIP: "1.1.1.1",
		Process:       "chrome",
		Outbound:      "NodeA",
		Chains:        `["DIRECT"]`,
		Upload:        30,
		Download:      40,
		Count:         1,
	}

	got, err := svc.queryTrend(0, 120_000, 60_000, trendFilter{})
	if err != nil {
		t.Fatalf("queryTrend: %v", err)
	}

	if len(got) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(got))
	}
	if got[0].Timestamp != 0 || got[0].Upload != 10 || got[0].Download != 20 {
		t.Fatalf("unexpected first bucket: %+v", got[0])
	}
	if got[1].Timestamp != 60_000 || got[1].Upload != 30 || got[1].Download != 40 {
		t.Fatalf("unexpected second bucket: %+v", got[1])
	}
}

func TestHandleLogsClearsAggregatesAndBuffer(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "a.com", Process: "chrome", Outbound: "NodeA", Chains: `["DIRECT"]`, Upload: 100, Download: 200, Count: 1},
	})
	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{BucketStart: 60_000, BucketEnd: 120_000, SourceIP: "192.168.1.2"}
	if _, err := svc.db.Exec(`
		INSERT INTO traffic_summary
		(bucket_start, bucket_end, dimension, label, secondary_label, upload, download, count)
		VALUES (0, 60000, 'source_ip', '192.168.1.2', 'a.com', 100, 200, 1)
	`); err != nil {
		t.Fatalf("insert traffic_summary: %v", err)
	}

	req := localTestRequest(http.MethodDelete, "/api/traffic/logs", nil)
	rec := httptest.NewRecorder()

	svc.handleLogs(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var aggregateCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated`).Scan(&aggregateCount); err != nil {
		t.Fatalf("count traffic_aggregated: %v", err)
	}
	if aggregateCount != 0 {
		t.Fatalf("expected traffic_aggregated to be empty, got %d rows", aggregateCount)
	}

	var summaryCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM traffic_summary`).Scan(&summaryCount); err != nil {
		t.Fatalf("count traffic_summary: %v", err)
	}
	if summaryCount != 0 {
		t.Fatalf("expected traffic_summary to be empty, got %d rows", summaryCount)
	}

	if len(svc.aggregateBuffer) != 0 {
		t.Fatalf("expected aggregate buffer to be empty, got %d entries", len(svc.aggregateBuffer))
	}
}

func TestHandleConnectionDetailsReturnsGroupedDetails(t *testing.T) {
	svc := newTestService(t)

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart:   0,
			BucketEnd:     60_000,
			SourceIP:      "192.168.1.2",
			Host:          "a.com",
			DestinationIP: "1.1.1.1",
			Process:       "chrome",
			Outbound:      "NodeA",
			Chains:        `["NodeA","RelayA"]`,
			Upload:        100,
			Download:      200,
			Count:         1,
		},
		{
			BucketStart:   60_000,
			BucketEnd:     120_000,
			SourceIP:      "192.168.1.2",
			Host:          "a.com",
			DestinationIP: "1.1.1.1",
			Process:       "chrome",
			Outbound:      "NodeA",
			Chains:        `["NodeA","RelayA"]`,
			Upload:        10,
			Download:      20,
			Count:         1,
		},
		{
			BucketStart:   0,
			BucketEnd:     60_000,
			SourceIP:      "192.168.1.3",
			Host:          "a.com",
			DestinationIP: "8.8.8.8",
			Process:       "curl",
			Outbound:      "NodeB",
			Chains:        `["NodeB"]`,
			Upload:        30,
			Download:      40,
			Count:         1,
		},
	})

	req := localTestRequest(http.MethodGet, "/api/traffic/details?dimension=host&primary=a.com&secondary=192.168.1.2&start=1&end=120000", nil)
	rec := httptest.NewRecorder()

	svc.handleConnectionDetails(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []connectionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(got) != 1 {
		t.Fatalf("expected 1 grouped detail, got %d", len(got))
	}
	if got[0].DestinationIP != "1.1.1.1" {
		t.Fatalf("unexpected destination ip: %+v", got[0])
	}
	if got[0].SourceIP != "192.168.1.2" {
		t.Fatalf("unexpected source ip: %+v", got[0])
	}
	if got[0].Process != "chrome" || got[0].Outbound != "NodeA" {
		t.Fatalf("unexpected routing info: %+v", got[0])
	}
	if got[0].Upload != 110 || got[0].Download != 220 || got[0].Count != 2 {
		t.Fatalf("unexpected aggregates: %+v", got[0])
	}
	if len(got[0].Chains) != 2 || got[0].Chains[0] != "NodeA" {
		t.Fatalf("unexpected chains: %+v", got[0])
	}
}

func TestHandleConnectionDetailsIncludesBufferedData(t *testing.T) {
	svc := newTestService(t)

	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{
		BucketStart:   120_000,
		BucketEnd:     180_000,
		SourceIP:      "192.168.1.2",
		Host:          "a.com",
		DestinationIP: "1.1.1.1",
		Process:       "chrome",
		Outbound:      "NodeA",
		Chains:        `["NodeA","RelayA"]`,
		Upload:        15,
		Download:      25,
		Count:         1,
	}

	req := localTestRequest(http.MethodGet, "/api/traffic/details?dimension=host&primary=a.com&secondary=192.168.1.2&start=1&end=180000", nil)
	rec := httptest.NewRecorder()

	svc.handleConnectionDetails(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []connectionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(got) != 1 {
		t.Fatalf("expected 1 grouped detail, got %d", len(got))
	}
	if got[0].Upload != 15 || got[0].Download != 25 || got[0].Count != 1 {
		t.Fatalf("unexpected buffered detail aggregates: %+v", got[0])
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"r1---sn-abc.googlevideo.com", "googlevideo.com"},
		{"www.youtube.com", "youtube.com"},
		{"91.108.56.111", "91.108.56.111"},
		{"2001:db8::1", "2001:db8::1"},
		{"youtube.com", "youtube.com"},
		{"localhost", "localhost"},
		{"example.com:443", "example.com"},
		{"sub.sub.example.com", "example.com"},
		{"files.alpha.com.cn", "alpha.com.cn"},
		{"api.beta.com.cn", "beta.com.cn"},
		{"store.example.co.uk", "example.co.uk"},
	}
	for _, c := range cases {
		got := normalizeHost(c.input)
		if got != c.want {
			t.Errorf("normalizeHost(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestGroupHostRows(t *testing.T) {
	rows := []aggregatedData{
		{Label: "r1---sn-abc.googlevideo.com", Upload: 100, Download: 200, Total: 300, Count: 1},
		{Label: "r4---sn-xyz.googlevideo.com", Upload: 50, Download: 80, Total: 130, Count: 2},
		{Label: "www.youtube.com", Upload: 10, Download: 20, Total: 30, Count: 1},
		{Label: "91.108.56.111", Upload: 5, Download: 5, Total: 10, Count: 1},
	}
	got := groupHostRows(rows)

	byLabel := make(map[string]aggregatedData, len(got))
	for _, r := range got {
		byLabel[r.Label] = r
	}

	gv, ok := byLabel["googlevideo.com"]
	if !ok {
		t.Fatal("expected googlevideo.com in result")
	}
	if gv.Upload != 150 || gv.Download != 280 || gv.Total != 430 || gv.Count != 3 {
		t.Errorf("googlevideo.com unexpected: %+v", gv)
	}

	yt, ok := byLabel["youtube.com"]
	if !ok {
		t.Fatal("expected youtube.com in result")
	}
	if yt.Upload != 10 || yt.Download != 20 || yt.Total != 30 {
		t.Errorf("youtube.com unexpected: %+v", yt)
	}

	ip, ok := byLabel["91.108.56.111"]
	if !ok {
		t.Fatal("expected bare IP in result")
	}
	if ip.Total != 10 {
		t.Errorf("bare IP unexpected: %+v", ip)
	}

	if len(got) != 3 {
		t.Errorf("expected 3 rows after grouping, got %d", len(got))
	}
}

func TestQueryAggregateHostGrouping(t *testing.T) {
	t.Run("groups subdomains when enabled", func(t *testing.T) {
		svc := newTestService(t)
		insertTestAggregates(t, svc.db, []aggregatedEntry{
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 2},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "www.youtube.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 10, Download: 20, Count: 1},
		})

		rows, err := svc.queryAggregate("host", 0, 60_000, false)
		if err != nil {
			t.Fatalf("queryAggregate: %v", err)
		}

		byLabel := make(map[string]aggregatedData)
		for _, r := range rows {
			byLabel[r.Label] = r
		}

		gv, ok := byLabel["googlevideo.com"]
		if !ok {
			t.Fatal("expected googlevideo.com grouped row")
		}
		if gv.Upload != 150 || gv.Download != 280 || gv.Count != 3 {
			t.Errorf("googlevideo.com unexpected: %+v", gv)
		}
		if _, raw := byLabel["r1---sn-abc.googlevideo.com"]; raw {
			t.Error("raw subdomain r1---sn-abc.googlevideo.com should not appear when grouping enabled")
		}
		if len(rows) != 2 {
			t.Errorf("expected 2 rows (googlevideo.com + youtube.com), got %d: %v", len(rows), rows)
		}
	})

	t.Run("returns raw hosts when grouping disabled", func(t *testing.T) {
		svc := newTestService(t)
		if err := svc.updateDomainGroupingEnabled(false); err != nil {
			t.Fatalf("updateDomainGroupingEnabled: %v", err)
		}
		insertTestAggregates(t, svc.db, []aggregatedEntry{
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 2},
		})

		rows, err := svc.queryAggregate("host", 0, 60_000, false)
		if err != nil {
			t.Fatalf("queryAggregate: %v", err)
		}
		if len(rows) != 2 {
			t.Errorf("expected 2 raw rows when grouping disabled, got %d", len(rows))
		}
	})

	t.Run("non-host dimensions are not grouped", func(t *testing.T) {
		svc := newTestService(t)
		insertTestAggregates(t, svc.db, []aggregatedEntry{
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.3", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 1},
		})

		rows, err := svc.queryAggregate("sourceIP", 0, 60_000, false)
		if err != nil {
			t.Fatalf("queryAggregate: %v", err)
		}
		if len(rows) != 2 {
			t.Errorf("expected 2 rows for sourceIP dimension, got %d", len(rows))
		}
	})
}

func TestQueryAggregateRawPassthrough(t *testing.T) {
	svc := newTestService(t)
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 2},
	})

	t.Run("raw=false groups subdomains", func(t *testing.T) {
		rows, err := svc.queryAggregate("host", 0, 60_000, false)
		if err != nil {
			t.Fatalf("queryAggregate: %v", err)
		}
		if len(rows) != 1 {
			t.Errorf("expected 1 grouped row, got %d: %v", len(rows), rows)
		}
		if rows[0].Label != "googlevideo.com" {
			t.Errorf("expected label googlevideo.com, got %s", rows[0].Label)
		}
	})

	t.Run("raw=true bypasses grouping", func(t *testing.T) {
		rows, err := svc.queryAggregate("host", 0, 60_000, true)
		if err != nil {
			t.Fatalf("queryAggregate: %v", err)
		}
		if len(rows) != 2 {
			t.Errorf("expected 2 raw rows, got %d: %v", len(rows), rows)
		}
		labels := make(map[string]bool)
		for _, r := range rows {
			labels[r.Label] = true
		}
		if !labels["r1---sn-abc.googlevideo.com"] || !labels["r4---sn-xyz.googlevideo.com"] {
			t.Errorf("expected raw subdomain labels, got %v", labels)
		}
	})
}

func TestQuerySubstatsHostGrouping(t *testing.T) {
	t.Run("returns raw subdomains for normalized host when grouping enabled", func(t *testing.T) {
		svc := newTestService(t)
		insertTestAggregates(t, svc.db, []aggregatedEntry{
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 2},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "www.youtube.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 10, Download: 20, Count: 1},
		})

		rows, err := svc.querySubstats("host", "googlevideo.com", 0, 60_000)
		if err != nil {
			t.Fatalf("querySubstats: %v", err)
		}
		if len(rows) != 2 {
			t.Errorf("expected 2 subdomain rows, got %d: %v", len(rows), rows)
		}
		byLabel := make(map[string]aggregatedData)
		for _, r := range rows {
			byLabel[r.Label] = r
		}
		if _, ok := byLabel["r1---sn-abc.googlevideo.com"]; !ok {
			t.Error("expected r1---sn-abc.googlevideo.com in results")
		}
		if _, ok := byLabel["r4---sn-xyz.googlevideo.com"]; !ok {
			t.Error("expected r4---sn-xyz.googlevideo.com in results")
		}
		if _, ok := byLabel["www.youtube.com"]; ok {
			t.Error("www.youtube.com should not appear in googlevideo.com substats")
		}
	})

	t.Run("returns error when grouping disabled", func(t *testing.T) {
		svc := newTestService(t)
		if err := svc.updateDomainGroupingEnabled(false); err != nil {
			t.Fatalf("updateDomainGroupingEnabled: %v", err)
		}
		_, err := svc.querySubstats("host", "googlevideo.com", 0, 60_000)
		if err == nil {
			t.Fatal("expected error for host substats when grouping disabled")
		}
	})

	t.Run("exact match passes through for bare IP label", func(t *testing.T) {
		svc := newTestService(t)
		insertTestAggregates(t, svc.db, []aggregatedEntry{
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "192.0.2.1", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
			{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "example.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 10, Download: 20, Count: 1},
		})

		rows, err := svc.querySubstats("host", "192.0.2.1", 0, 60_000)
		if err != nil {
			t.Fatalf("querySubstats: %v", err)
		}
		if len(rows) != 1 {
			t.Errorf("expected 1 row for bare IP, got %d: %v", len(rows), rows)
		}
		if rows[0].Label != "192.0.2.1" {
			t.Errorf("expected label 192.0.2.1, got %s", rows[0].Label)
		}
	})
}

func TestConnectionDetailsSubdomainSecondary(t *testing.T) {
	svc := newTestService(t)
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 100, Download: 200, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.3", Host: "r1---sn-abc.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 50, Download: 80, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "r4---sn-xyz.googlevideo.com", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 10, Download: 20, Count: 1},
	})

	// secondary is a raw subdomain — should return all source IPs for that host
	details, err := svc.queryConnectionDetails("host", "googlevideo.com", "r1---sn-abc.googlevideo.com", 0, 60_000)
	if err != nil {
		t.Fatalf("queryConnectionDetails: %v", err)
	}
	if len(details) != 2 {
		t.Errorf("expected 2 detail rows (one per source IP), got %d: %v", len(details), details)
	}
	sourceIPs := make(map[string]bool)
	for _, d := range details {
		sourceIPs[d.SourceIP] = true
	}
	if !sourceIPs["192.168.1.2"] || !sourceIPs["192.168.1.3"] {
		t.Errorf("expected both source IPs, got %v", sourceIPs)
	}

	// secondary is a source IP — existing behaviour unchanged
	details, err = svc.queryConnectionDetails("host", "googlevideo.com", "192.168.1.2", 0, 60_000)
	if err != nil {
		t.Fatalf("queryConnectionDetails (IP secondary): %v", err)
	}
	if len(details) == 0 {
		t.Error("expected results for source IP secondary")
	}
	for _, d := range details {
		if d.SourceIP != "192.168.1.2" {
			t.Errorf("expected only source IP 192.168.1.2, got %s", d.SourceIP)
		}
	}

	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.9", Host: "64.233.170.91", DestinationIP: "64.233.170.91", Process: "chrome", Outbound: "NodeA", Chains: `["NodeA"]`, Upload: 300, Download: 700, Count: 1},
	})

	details, err = svc.queryConnectionDetails("host", "64.233.170.91", "64.233.170.91", 0, 60_000)
	if err != nil {
		t.Fatalf("queryConnectionDetails (grouped IP host): %v", err)
	}
	if len(details) != 1 {
		t.Fatalf("expected 1 detail row for grouped IP host, got %d: %v", len(details), details)
	}
	if details[0].SourceIP != "192.168.1.9" || details[0].DestinationIP != "64.233.170.91" {
		t.Fatalf("unexpected grouped IP host detail row: %+v", details[0])
	}
}

func TestQueryAggregateRuleDimension(t *testing.T) {
	svc := newTestService(t)
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "91.108.56.108", DestinationIP: "91.108.56.108", Outbound: "NodeA", Chains: `["NodeA"]`, RuleGroup: "geosite:telegram", Upload: 100, Download: 200, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "t.me", Outbound: "NodeA", Chains: `["NodeA"]`, RuleGroup: "geosite:telegram", Upload: 50, Download: 80, Count: 2},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "223.5.5.5", Outbound: "DIRECT", Chains: `["DIRECT"]`, RuleGroup: "geoip:CN", Upload: 10, Download: 20, Count: 1},
	})
	svc.aggregateBuffer[bucketKey{}] = &aggregatedEntry{
		BucketStart: 60_000, BucketEnd: 120_000, SourceIP: "192.168.1.2", Host: "example.com", Outbound: "NodeA", Chains: `["NodeA"]`, RuleGroup: "geosite:telegram", Upload: 7, Download: 9, Count: 1,
	}

	rows, err := svc.queryAggregate("rule", 0, 120_000, false)
	if err != nil {
		t.Fatalf("queryAggregate(rule): %v", err)
	}

	byLabel := make(map[string]aggregatedData)
	for _, r := range rows {
		byLabel[r.Label] = r
	}

	tg, ok := byLabel["geosite:telegram"]
	if !ok {
		t.Fatalf("expected geosite:telegram row, got %v", rows)
	}
	if tg.Upload != 157 || tg.Download != 289 || tg.Total != 446 || tg.Count != 4 {
		t.Errorf("geosite:telegram unexpected totals: %+v", tg)
	}

	cn, ok := byLabel["geoip:CN"]
	if !ok {
		t.Fatalf("expected geoip:CN row, got %v", rows)
	}
	if cn.Upload != 10 || cn.Download != 20 {
		t.Errorf("geoip:CN unexpected totals: %+v", cn)
	}

	if len(rows) != 2 {
		t.Errorf("expected 2 rule rows, got %d: %v", len(rows), rows)
	}

	// Secondary drilldown: hosts matching one rule group.
	hosts, err := svc.querySubstats("rule", "geosite:telegram", 0, 120_000)
	if err != nil {
		t.Fatalf("querySubstats(rule): %v", err)
	}
	hostLabels := make(map[string]bool)
	for _, h := range hosts {
		hostLabels[h.Label] = true
	}
	if !hostLabels["91.108.56.108"] || !hostLabels["t.me"] || !hostLabels["example.com"] {
		t.Errorf("expected telegram hosts, got %v", hostLabels)
	}

	// Detail drilldown: one host under one rule group.
	details, err := svc.queryConnectionDetails("rule", "geosite:telegram", "91.108.56.108", 0, 120_000)
	if err != nil {
		t.Fatalf("queryConnectionDetails(rule): %v", err)
	}
	if len(details) != 1 || details[0].DestinationIP != "91.108.56.108" {
		t.Errorf("unexpected rule detail rows: %+v", details)
	}
}

func TestQuerySummaryRuleDimension(t *testing.T) {
	svc := newTestService(t)

	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{
			BucketStart: dayStart - day,
			BucketEnd:   dayStart - day + 60000,
			SourceIP:    "192.168.1.8",
			Host:        "91.108.56.108",
			Outbound:    "ProxyA",
			Chains:      `["ProxyA"]`,
			RuleGroup:   "geosite:telegram",
			Upload:      15,
			Download:    25,
			Count:       1,
		},
	})
	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}

	start := dayStart - day
	end := dayStart - 1

	rows, err := svc.querySummaryAggregate("rule", start, end, false)
	if err != nil {
		t.Fatalf("querySummaryAggregate(rule): %v", err)
	}
	if len(rows) != 1 || rows[0].Label != "geosite:telegram" || rows[0].Upload != 15 || rows[0].Download != 25 {
		t.Fatalf("unexpected rule summary: %+v", rows)
	}

	hosts, err := svc.querySummarySecondary("rule", "geosite:telegram", start, end)
	if err != nil {
		t.Fatalf("querySummarySecondary(rule): %v", err)
	}
	if len(hosts) != 1 || hosts[0].Label != "91.108.56.108" {
		t.Fatalf("unexpected rule secondary summary: %+v", hosts)
	}
}

func TestRuleDimensionHidesUnknownButShowsMatch(t *testing.T) {
	svc := newTestService(t)
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "91.108.56.108", Outbound: "NodeA", Chains: `["NodeA"]`, RuleGroup: "geosite:telegram", Upload: 100, Download: 200, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "catchall.example.com", Outbound: "NodeB", Chains: `["NodeB"]`, RuleGroup: "match", Upload: 50, Download: 60, Count: 1},
		{BucketStart: 0, BucketEnd: 60_000, SourceIP: "192.168.1.2", Host: "old.example.com", Outbound: "DIRECT", Chains: `["DIRECT"]`, RuleGroup: "unknown", Upload: 500, Download: 700, Count: 1},
	})

	// Detail mode: "unknown" is hidden; real catch-all "match" stays.
	rows, err := svc.queryAggregate("rule", 0, 60_000, false)
	if err != nil {
		t.Fatalf("queryAggregate(rule): %v", err)
	}
	byLabel := make(map[string]aggregatedData)
	for _, r := range rows {
		byLabel[r.Label] = r
	}
	if len(rows) != 2 {
		t.Fatalf("expected geosite:telegram + match, got %+v", rows)
	}
	if _, ok := byLabel[unknownRuleGroup]; ok {
		t.Fatalf("unknown group should be hidden, got %+v", rows)
	}
	if m, ok := byLabel["match"]; !ok || m.Upload != 50 {
		t.Fatalf("real match group should be shown, got %+v", rows)
	}

	// Summary mode: same behavior after backfill.
	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Date(2026, 8, 6, 15, 0, 0, 0, time.Local).UnixMilli()
	dayStart := (now / day) * day
	insertTestAggregates(t, svc.db, []aggregatedEntry{
		{BucketStart: dayStart - day, BucketEnd: dayStart - day + 60000, SourceIP: "192.168.1.2", Host: "new.example.com", Outbound: "NodeA", Chains: `["NodeA"]`, RuleGroup: "geoip:CN", Upload: 10, Download: 20, Count: 1},
		{BucketStart: dayStart - day, BucketEnd: dayStart - day + 60000, SourceIP: "192.168.1.2", Host: "catchall2.example.com", Outbound: "NodeB", Chains: `["NodeB"]`, RuleGroup: "match", Upload: 7, Download: 8, Count: 1},
		{BucketStart: dayStart - day, BucketEnd: dayStart - day + 60000, SourceIP: "192.168.1.2", Host: "old2.example.com", Outbound: "DIRECT", Chains: `["DIRECT"]`, RuleGroup: "unknown", Upload: 99, Download: 99, Count: 1},
	})
	if err := storage.BackfillSummary(svc.db, now); err != nil {
		t.Fatalf("storage.BackfillSummary: %v", err)
	}
	summaryRows, err := svc.querySummaryAggregate("rule", dayStart-day, dayStart-1, false)
	if err != nil {
		t.Fatalf("querySummaryAggregate(rule): %v", err)
	}
	summaryByLabel := make(map[string]aggregatedData)
	for _, r := range summaryRows {
		summaryByLabel[r.Label] = r
	}
	if len(summaryRows) != 2 {
		t.Fatalf("expected geoip:CN + match in summary, got %+v", summaryRows)
	}
	if _, ok := summaryByLabel[unknownRuleGroup]; ok {
		t.Fatalf("unknown group should be hidden in summary, got %+v", summaryRows)
	}
	if m, ok := summaryByLabel["match"]; !ok || m.Upload != 7 {
		t.Fatalf("real match group should be shown in summary, got %+v", summaryRows)
	}
}
