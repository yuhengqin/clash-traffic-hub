package monitor

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"

	"traffic-monitor/internal/replication"
)

// 从 SQLite 实际编译的查询检查数据源，避免两份数据相同掩盖查询退回路径表。
func trackRollupReads(t *testing.T, s *service) func(string) {
	t.Helper()
	s.db.SetMaxOpenConns(1)
	conn, err := s.db.Conn(context.Background())
	mustOK(t, err)
	reads := map[string]bool{}
	mustOK(t, conn.Raw(func(driver any) error {
		driver.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, table, _, _ string) int {
			if op == sqlite3.SQLITE_READ && (table == "rollups" || table == "device_rollups" || table == "minutes") {
				reads[table] = true
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	}))
	mustOK(t, conn.Close())
	return func(want string) {
		t.Helper()
		if !reads[want] || len(reads) != 1 {
			t.Fatalf("read %v, want only %s", reads, want)
		}
		clear(reads)
	}
}

func TestDeviceRollupQuerySources(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600)).UnixMilli()
	until := start + 30*summaryBucketSize
	s := newSyncTestService(t, "hub", true, time.UnixMilli(until))
	insertTestAggregates(t, s.db, []aggregatedEntry{
		{BucketStart: start - minuteMS, DeviceID: "a", Host: "x.test", Upload: 100},
		{BucketStart: start, DeviceID: "a", Host: "x.test", Upload: 1, Download: 10, Count: 1},
		{BucketStart: start + hourMS - minuteMS, DeviceID: "a", Host: "y.test", Upload: 2, Download: 11, Count: 3},
		{BucketStart: start + hourMS, DeviceID: "b", Host: "x.test", Upload: 4, Download: 12, Count: 5},
		{BucketStart: start + summaryBucketSize, DeviceID: "a", Host: "x.test", Upload: 8, Download: 13, Count: 7},
		{BucketStart: until - minuteMS, DeviceID: "a", Host: "x.test", Upload: 16, Download: 14, Count: 9},
		{BucketStart: until, DeviceID: "b", Host: "x.test", Upload: 100},
	})
	mustOK(t, s.expireTraffic(until))
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "y.test", Upload: 32, Download: 15}}, until-minuteMS))
	checkSource := trackRollupReads(t, s)
	h := s.routes()
	get := func(path string) string {
		return fmt.Sprintf("/api/traffic/%s&start=%d&end=%d", path, start, until-1)
	}
	for _, tc := range []struct {
		query, source                        string
		firstUp, firstDown, secondUp, lastUp int64
	}{
		{"", "device_rollups", 7, 33, 8, 48},
		{"&device=a", "device_rollups", 3, 21, 8, 16},
		{"&dimension=device&label=b", "device_rollups", 4, 12, 0, 0},
		{"&device=a&dimension=device&label=a", "device_rollups", 3, 21, 8, 16},
		{"&device=a&dimension=device&label=b", "device_rollups", 0, 0, 0, 0},
		{"&dimension=host&label=y.test", "rollups", 2, 11, 0, 32},
		{"&dimension=host&label=x.test&device=a", "rollups", 1, 10, 8, 16},
	} {
		path := get("trend?utcOffset=480&bucket=86400000" + tc.query)
		p := readSyncResponse[[]trendPoint](t, syncTestRequest(t, h, "GET", path, nil))
		checkSource(tc.source)
		if len(p) != 30 || p[0].Timestamp != start || p[0].Upload != tc.firstUp || p[0].Download != tc.firstDown ||
			p[1].Upload != tc.secondUp || p[29].Upload != tc.lastUp || p[0].Coverage != "partial" ||
			!p[0].NoDetails || p[0].Precision != "hour" || p[0].Archived || p[0].Inexact || p[29].Precision != "minute" {
			t.Fatalf("%s: %+v", path, p)
		}
	}
	a := aggregatedData{Label: "a", Upload: 27, Download: 48, Total: 75, Count: 20}
	b := aggregatedData{Label: "b", Upload: 4, Download: 12, Total: 16, Count: 5}
	hub := aggregatedData{Label: "hub", Upload: 32, Download: 15, Total: 47, Count: 1}
	for _, tc := range []struct {
		query, source string
		want          []aggregatedData
	}{
		{"aggregate?dimension=device", "device_rollups", []aggregatedData{a, hub, b}},
		{"aggregate?dimension=device&device=b", "device_rollups", []aggregatedData{b}},
		{"devices-by-host?group=device&host=x.test", "rollups", []aggregatedData{
			{Label: "a", Upload: 25, Download: 37, Total: 62, Count: 17}, b}},
	} {
		got := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, h, "GET", get(tc.query), nil))
		checkSource(tc.source)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s: got %+v want %+v", tc.query, got, tc.want)
		}
	}
	rows, err := s.queryAggregate(context.Background(), "device", until-minuteMS, until-1, false, "a")
	mustOK(t, err)
	checkSource("minutes")
	if len(rows) != 1 || rows[0].Upload != 16 || rows[0].Count != 9 {
		t.Fatalf("minute boundary: %+v", rows)
	}
}

func TestDeviceRollupBillingAndLateUpload(t *testing.T) {
	now := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	h := s.routes()
	day := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
	hour := day + 18*hourMS
	first, second := hour+15*minuteMS, hour+30*minuteMS
	post := func(buckets ...replication.Bucket) {
		t.Helper()
		batch := syncTestBatch(t, s, "a", buckets...)
		ack := readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", batch))
		if !ack.Confirms(batch) || ack.Expired != 0 {
			t.Fatalf("unexpected acknowledgement %+v", ack)
		}
	}
	check := func(lo, hi, up, down, count int64) {
		t.Helper()
		got, err := s.queryAggregate(context.Background(), "device", lo, hi-1, false)
		mustOK(t, err)
		if len(got) != 1 || got[0] != (aggregatedData{"a", up, down, up + down, count}) {
			t.Fatalf("[%d,%d) got %+v", lo, hi, got)
		}
	}
	b := syncTestBucket(second, 4)
	post(syncTestBucket(first-minuteMS, 1), syncTestBucket(first, 2), b)
	for _, tc := range []struct {
		zone           string
		cut, up, count int64
	}{{"Asia/Kathmandu", first, 6, 4}, {"Asia/Kolkata", second, 4, 2}} {
		raw := fmt.Sprintf(`{"quotaBytes":1000,"resetDay":1,"timeZone":%q,"include":["proxy"]}`, tc.zone)
		_, err := s.savePolicy(7, policyInput{}, []byte(raw), nil, map[string]string{})
		mustOK(t, err)
		check(tc.cut, hour+hourMS, tc.up, 2*tc.up, tc.count)
		check(tc.cut, day+summaryBucketSize, tc.up, 2*tc.up, tc.count)
	}
	now = now.Add(40 * 24 * time.Hour)
	s.now = func() time.Time { return now }
	mustOK(t, s.expireTraffic(now.UnixMilli()))
	b.Upload, b.Download, b.Count = 7, 3, 6
	post(b, b)
	check(second, day+summaryBucketSize, 7, 8, 6)
	check(day, second, 3, 6, 4)
	var n int
	mustOK(t, s.db.QueryRow("SELECT COUNT(*) FROM device_rollups").Scan(&n))
	check(first, second, 2, 4, 2)
	if n != 3 {
		t.Fatalf("expected three preserved daily segments, got %d", n)
	}
	readSyncResponse[map[string]bool](t, syncTestRequest(t, h, "DELETE", "/api/traffic/logs", nil))
	mustOK(t, s.db.QueryRow("SELECT COUNT(*) FROM device_rollups").Scan(&n))
	if n != 0 {
		t.Fatalf("clear left %d device rollups", n)
	}
}
