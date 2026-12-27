package monitor

import (
	"context"
	"fmt"
	"testing"
	"time"
	"traffic-monitor/internal/replication"
)

func TestCalendarClockChanges(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	mustOK(t, err)
	for _, date := range []string{"2026-03-08", "2026-11-01"} {
		first, err := time.ParseInLocation("2006-01-02", date, loc)
		mustOK(t, err)
		until := first.AddDate(0, 0, 9)
		next := first.AddDate(0, 0, 1).UnixMilli()
		s := newSyncTestService(t, "mac", true, until)
		insertTestAggregates(t, s.db, []aggregatedEntry{
			{DeviceID: "mac", Process: "app", BucketStart: next - minuteMS, Upload: 17, Count: 1},
			{DeviceID: "mac", Process: "app", BucketStart: next, Upload: 4, Count: 1},
		})
		params := fmt.Sprintf("?device=mac&start=%d&end=%d&zone=America/Los_Angeles", first.UnixMilli(), until.UnixMilli()-1)
		path := "/api/traffic/trend" + params + "&bucket=86400000"
		check := func(points []trendPoint) {
			t.Helper()
			if len(points) != 9 || points[1].Timestamp != next || points[0].Upload != 17 || points[1].Upload != 4 {
				t.Fatalf("%s %+v", date, points)
			}
		}
		check(readSyncResponse[[]trendPoint](t, syncTestRequest(t, s.routes(), "GET", path, nil)))
		grouped := readSyncResponse[groupedTrend](t, syncTestRequest(t, s.routes(), "GET", path+"&groupBy=process", nil))
		check(grouped.Points)
		check(grouped.Series[0].Points)
		data := readSyncResponse[exploreResult](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/explore"+params, nil))
		check(data.Points)
		week := newTrendGrid(first.UnixMilli(), until.UnixMilli()-1, 7*summaryBucketSize, 0, until.UnixMilli()).calendar(loc)
		if week.slot(next) != 1 || week.slot(next-1) != 0 {
			t.Fatal(week)
		}
		if v, err := s.compareYesterday(context.Background(), "mac", first.Add(5*time.Hour)); err != nil || v.Reason != "暂无等长时段" {
			t.Fatal(v, err)
		}
	}
}

func TestSkippedMidnight(t *testing.T) {
	loc, err := queryZone("America/Santiago")
	mustOK(t, err)
	start := dayStart(2026, 9, 6, loc)
	if start.Day() != 6 || start.Hour() != 1 {
		t.Fatal(start)
	}
	s := newTestService(t)
	v, err := s.compareYesterday(context.Background(), "local", start.Add(time.Hour))
	if err != nil || v.Reason != "暂无等长时段" {
		t.Fatal(v, err)
	}
}

func TestYesterdaySnapshotAndMeterHistory(t *testing.T) {
	now := time.Date(2026, 10, 18, 0, 2, 0, 0, time.UTC)
	s := newSyncTestService(t, "mac", true, now)
	start := now.UnixMilli() - 2*minuteMS
	prev := start - summaryBucketSize
	s.observed = map[int64]bool{start: true, start + minuteMS: true, prev: true, prev + minuteMS: true}
	insertTestAggregates(t, s.db, []aggregatedEntry{{DeviceID: "mac", BucketStart: prev, Upload: 7, Count: 1}})
	s.aggregateBuffer[bucketKey{}] = &aggregatedEntry{DeviceID: "mac", BucketStart: start, BucketEnd: start + minuteMS, Download: 9, Count: 1}
	get := func() dailyComparison {
		return readSyncResponse[dailyComparison](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/yesterday?zone=UTC&device=mac", nil))
	}
	if v := get(); v.Reason != "" || v.Today != 9 || v.Yesterday != 7 {
		t.Fatal(v)
	}
	delete(s.observed, start+minuteMS)
	if get().Reason == "" {
		t.Fatal("compared missing data")
	}
	s.observed[start+minuteMS] = true
	tx, err := s.db.Begin()
	mustOK(t, err)
	mustOK(t, storeMeter(tx, "mac", prev, 0, 1, false, replication.Meter{Samples: 1, LinkedDown: 12}))
	mustOK(t, tx.Commit())
	s.meters = map[int64]replication.Meter{prev: {Samples: 1, ControllerDown: 3}, start: {Samples: 2, ControllerUp: 9, Resets: 1}}
	if get().Reason == "" {
		t.Fatal("compared after reset")
	}
	cal := fmt.Sprintf("/api/traffic/trend?zone=UTC&calendar=1&bucket=86400000&start=%d&end=%d", prev, now.UnixMilli()-1)
	days := readSyncResponse[[]trendPoint](t, syncTestRequest(t, s.routes(), "GET", cal+"&device=mac", nil))
	if len(days) != 2 || days[0].Interrupted || !days[1].Interrupted || days[1].Download != 9 {
		t.Fatal(days)
	}
	if rec := syncTestRequest(t, s.routes(), "GET", cal+"&groupBy=process", nil); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	url := fmt.Sprintf("/api/traffic/meter?start=%d&end=%d&zone=UTC", prev, now.UnixMilli()-1)
	result := readSyncResponse[meterResult](t, syncTestRequest(t, s.routes(), "GET", url+"&device=mac", nil))
	if len(result.Days) != 2 || result.Days[0].Minutes != 1 || result.Days[0].Delta != -9 || result.Days[1].Delta != 9 || !result.Days[1].Interrupted || len(result.Peaks) != 2 || result.Peaks[0].Start != start || result.Devices[0].Minutes != 2 || result.Devices[0].First != prev {
		t.Fatalf("%+v", result)
	}
	for _, path := range []string{url, "/api/traffic/yesterday?zone=Local", "/api/traffic/trend?start=10&end=20&zone=UTC", "/api/traffic/explore?start=60000&end=120000&zone=Bad/Zone"} {
		if rec := syncTestRequest(t, s.routes(), "GET", path, nil); rec.Code != 400 {
			t.Fatal(path, rec.Code)
		}
	}
}

func TestHistoryAndOutletRanking(t *testing.T) {
	now := time.Date(2026, 11, 22, 14, 9, 0, 0, time.UTC)
	s := newSyncTestService(t, "mac", true, now)
	at := now.Truncate(time.Hour).UnixMilli() - hourMS
	coverHours(t, s, "mac", at-hourMS, 3)
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "a.test", Process: "app", Outbound: "node", Chains: []string{"node"}, Providers: []string{"source"}, Upload: 67 * mib}}, at+fiveMinutes))
	insertTestAggregates(t, s.db, []aggregatedEntry{{DeviceID: "mac", Process: "app", Outbound: "node", BucketStart: at + minuteMS, Download: 11, Count: 1}})
	read := func() insights {
		return readSyncResponse[insights](t, syncTestRequest(t, s.routes(), "GET", "/api/traffic/insights?device=mac&period=7d&zone=UTC", nil))
	}
	v := read()
	if v.Observed == 0 || v.Windows <= v.Observed || len(v.Items) == 0 {
		t.Fatal(v)
	}
	found := false
	for _, f := range v.Items {
		if f.Kind == "burst" && f.Start == at+fiveMinutes && f.Bytes == 67*mib {
			found = true
		}
	}
	if !found {
		t.Fatal(v)
	}
	url := fmt.Sprintf("/api/traffic/aggregate?start=%d&end=%d&dimension=outbound&sources=1&device=all", at, at+hourMS-1)
	rows := readSyncResponse[[]rankedOutlet](t, syncTestRequest(t, s.routes(), "GET", url, nil))
	if len(rows) != 1 || rows[0].Total != 67*mib+11 || rows[0].SourceCount != 2 || rows[0].Sources[0].Device != "mac" || rows[0].Sources[0].Providers[0] != "source" || len(rows[0].Sources[1].Providers) > 0 {
		t.Fatal(rows)
	}
	s.meters = map[int64]replication.Meter{
		at - hourMS + minuteMS: {Samples: 1, Gaps: 1},
		at + 50*minuteMS:       {Samples: 1, Resets: 1},
	}
	v = read()
	if len(v.Items) != 1 || v.Items[0].Kind != "burst" || v.Items[0].Start != at+fiveMinutes {
		t.Fatal(v)
	}
	s.meters = map[int64]replication.Meter{at + minuteMS: {Samples: 1, Resets: 1}}
	if v = read(); len(v.Items) != 0 || v.Interrupted != 1 {
		t.Fatal(v)
	}
	for _, url := range []string{"/api/traffic/insights?period=week&zone=UTC", "/api/traffic/insights?period=7d&zone=Local", "/api/traffic/aggregate?dimension=outbound&sources=1&device=!!!&start=10&end=20"} {
		if rec := syncTestRequest(t, s.routes(), "GET", url, nil); rec.Code != 400 {
			t.Fatal(rec.Code)
		}
	}
}

func TestLatestSampleStaysInPeriod(t *testing.T) {
	at := hourMS * 30
	c := coverage{"mac": {at: 1<<5 | 1<<11 | 1<<17}, "windows": {at: 1 << 13}}
	for _, v := range []struct{ start, until, want int64 }{{6, 11, 0}, {6, 12, 11}, {6, 14, 13}, {12, 17, 13}, {18, 30, 0}} {
		got := c.latest(at+v.start*minuteMS, at+v.until*minuteMS)
		want := int64(0)
		if v.want > 0 {
			want = at + v.want*minuteMS
		}
		if got != want {
			t.Fatalf("range %+v: got %d, want %d", v, got, want)
		}
	}
}
