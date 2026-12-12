package monitor

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func checkDevicesQueryPlan(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+devicesQuery, sql.Named("local", "local"), sql.Named("minute", minuteMS))
	mustOK(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		mustOK(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	mustOK(t, rows.Err())
	details := strings.Join(plan, "\n")
	t.Log(details)
	if !strings.Contains(details, "SEARCH m USING COVERING INDEX idx_minutes_device_start (device_id=?)") {
		t.Fatal("missing indexed device lookup")
	}
}

func TestDevicesQueryPlanNewAndExistingV5(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	db, err := openDatabase(path)
	mustOK(t, err)
	checkDevicesQueryPlan(t, db)

	// 模拟尚未创建设备索引的 v5 库，设备记录可能早于或晚于保留的分钟明细。
	_, err = db.Exec(`DROP INDEX idx_minutes_device_start;
		INSERT INTO devices(device_id,last_bucket_end) VALUES ('a',0),('b',?)`, 9*minuteMS)
	mustOK(t, err)
	insertTestAggregates(t, db, []aggregatedEntry{
		{BucketStart: 4 * minuteMS, Upload: 2}, {BucketStart: minuteMS, Upload: 1},
		{DeviceID: "a", BucketStart: 5 * minuteMS, Upload: 3},
		{DeviceID: "b", BucketStart: 3 * minuteMS, Upload: 4},
	})
	mustOK(t, db.Close())
	db, err = openDatabase(path)
	mustOK(t, err)
	defer db.Close()
	checkDevicesQueryPlan(t, db)
	var version, total int
	mustOK(t, db.QueryRow("SELECT user_version, (SELECT SUM(upload) FROM minutes) FROM pragma_user_version").Scan(&version, &total))
	if version != 5 || total != 10 {
		t.Fatalf("unexpected database version %d or traffic %d", version, total)
	}
	s := newTestServiceOnDB(db)
	s.hubMode = true
	got := readSyncResponse[devicesResponse](t, dashboardRequest(s.routes(), "GET", "/api/devices", false, ""))
	if len(got.Devices) != 3 || got.Devices[0].LastBucketEnd != 5*minuteMS ||
		got.Devices[1].LastBucketEnd != 6*minuteMS || got.Devices[2].LastBucketEnd != 9*minuteMS {
		t.Fatalf("reopened devices: %+v", got.Devices)
	}
}

func TestDevicesQueryFailure(t *testing.T) {
	s := newTestService(t)
	_, err := s.db.Exec("DROP TABLE minutes")
	mustOK(t, err)
	rec := dashboardRequest(s.routes(), "GET", "/api/devices", false, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected error for missing minutes, got HTTP %d", rec.Code)
	}
}

func TestDevicesArchivedIdleAndLocalTraffic(t *testing.T) {
	now := time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC)
	hub := newSyncTestService(t, "hub", true, now)
	h := hub.routes()
	at := now.UnixMilli()
	old := at - 8*summaryBucketSize
	archive := syncTestBatch(t, hub, "archive", syncTestBucket(old, 5))
	archive.DisplayName = "Archive"
	mustOK(t, hub.ingestBuckets(context.Background(), archive, old))
	mustOK(t, hub.expireTraffic(at))
	var n int
	mustOK(t, hub.db.QueryRow("SELECT COUNT(*) FROM minutes").Scan(&n))
	if n != 0 {
		t.Fatal("expected only archived traffic")
	}
	idle := syncTestBatch(t, hub, "idle")
	idle.ClockOffsetMS, idle.HeartbeatMS = -3000, 120000
	mustOK(t, hub.ingestBuckets(context.Background(), idle, at))
	_, err := hub.db.Exec("INSERT INTO devices(device_id) VALUES ('empty')")
	mustOK(t, err)

	want := []deviceInfo{
		{DeviceID: "hub", DisplayName: "hub", IsLocal: true, LastSeenAt: at, Status: "online"},
		{DeviceID: "archive", DisplayName: "Archive", LastSeenAt: old, LastUploadAt: old, LastBucketEnd: old + minuteMS, Status: "offline"},
		{DeviceID: "empty", DisplayName: "empty", Status: "waiting"},
		{DeviceID: "idle", DisplayName: "idle", LastSeenAt: at, LastClockOffsetMS: -3000, HeartbeatMS: 120000, Status: "online"},
	}
	check := func(localEnd int64) {
		t.Helper()
		want[0].LastBucketEnd = localEnd
		got := readSyncResponse[devicesResponse](t, dashboardRequest(h, "GET", "/api/devices", false, ""))
		if !slices.Equal(got.Devices, want) {
			t.Fatalf("devices: %+v, want %+v", got.Devices, want)
		}
	}
	check(0)
	mustOK(t, hub.addToAggregateBuffer([]trafficLog{{Host: "local.example", Upload: 1}}, at-minuteMS))
	mustOK(t, hub.flushAggregateBuffer())
	check(at)
	mustOK(t, hub.addToAggregateBuffer([]trafficLog{{Host: "local.example", Upload: 2}}, at))
	check(at + minuteMS)
}

// 三台 Agent 各保留 10,000 分钟，每分钟十条路径，Hub 本机无流量。
func BenchmarkDevices(b *testing.B) {
	db, err := openDatabaseForDevice(filepath.Join(b.TempDir(), "hub.db"), "hub")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	s := newTestServiceOnDB(db)
	s.deviceID, s.hubMode = "hub", true
	handler := s.routes()
	_, err = db.Exec(`
		INSERT INTO devices(device_id) VALUES ('a'),('b'),('c');
		INSERT INTO labels(value) VALUES ('0'),('1'),('2'),('3'),('4'),('5'),('6'),('7'),('8'),('9');
		INSERT INTO paths(source,host,process,outbound,chains,rule) SELECT 1,id,1,1,1,1 FROM labels;
		WITH RECURSIVE slots(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM slots WHERE n<10000)
		INSERT INTO minutes SELECT 1800000000000-n*60000,device_id,id,1,0,1,2,1,0,0
		FROM slots CROSS JOIN devices CROSS JOIN paths WHERE device_id<>'hub';
		UPDATE devices SET last_bucket_end=1800000000000 WHERE device_id<>'hub';`)
	if err != nil {
		b.Fatal(err)
	}
	for _, extra := range []int{0, 10} {
		for i := 0; i < extra; i++ {
			if _, err := db.Exec("INSERT INTO devices(device_id) VALUES (?)", fmt.Sprintf("idle%d", i)); err != nil {
				b.Fatal(err)
			}
		}
		b.Run(fmt.Sprintf("extraIdle=%d", extra), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				rec := dashboardRequest(handler, http.MethodGet, "/api/devices", false, "")
				if rec.Code != http.StatusOK {
					b.Fatal(rec.Body.String())
				}
			}
		})
	}
}
