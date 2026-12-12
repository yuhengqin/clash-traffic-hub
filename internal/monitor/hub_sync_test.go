package monitor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func TestHubConfigEnvironment(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_DEVICE_ID", " Mac Office!_-09 ")
	t.Setenv("TRAFFIC_MONITOR_HUB_MODE", "TrUe")
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_URL", " http://192.168.0.105:18080/// ")
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_INTERVAL", "1s")
	cfg, err := loadConfig()
	if err != nil || cfg.DeviceID != "macoffice_-09" || !cfg.HubMode ||
		cfg.UploadURL != "http://192.168.0.105:18080" || cfg.UploadInterval != 10*time.Second {
		t.Fatalf("unexpected config: %+v (%v)", cfg, err)
	}
	t.Setenv("TRAFFIC_MONITOR_DEVICE_ID", "!!!")
	t.Setenv("TRAFFIC_MONITOR_HUB_MODE", "1")
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_INTERVAL", "invalid")
	cfg, err = loadConfig()
	if err != nil || cfg.DeviceID != "local" || !cfg.HubMode || cfg.UploadInterval != 2*time.Minute {
		t.Fatalf("unexpected defaults: %+v (%v)", cfg, err)
	}
}

func TestMigrationV1ToV3PreservesData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		PRAGMA user_version = 1;
		CREATE TABLE traffic_aggregated (
			id INTEGER PRIMARY KEY AUTOINCREMENT, bucket_start INTEGER NOT NULL, bucket_end INTEGER NOT NULL,
			source_ip TEXT NOT NULL, host TEXT NOT NULL, destination_ip TEXT NOT NULL, process TEXT NOT NULL,
			outbound TEXT NOT NULL, chains TEXT NOT NULL, rule_group TEXT NOT NULL,
			upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL,
			UNIQUE(bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains)
		);
		INSERT INTO traffic_aggregated VALUES (7, 60000, 120000, 'ip', 'host', '', 'curl', 'DIRECT', '[]', 'match', 12, 34, 2);
		CREATE TABLE traffic_summary (
			id INTEGER PRIMARY KEY AUTOINCREMENT, bucket_start INTEGER NOT NULL, bucket_end INTEGER NOT NULL,
			dimension TEXT NOT NULL, label TEXT NOT NULL, secondary_label TEXT NOT NULL,
			upload INTEGER NOT NULL, download INTEGER NOT NULL, count INTEGER NOT NULL,
			UNIQUE(bucket_start, bucket_end, dimension, label, secondary_label)
		);
		INSERT INTO traffic_summary VALUES (9, 0, 86400000, 'total', 'total', '', 12, 34, 2);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		db, err = openDatabaseForDevice(path, " Lenovo! ")
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
			t.Fatalf("version=%d err=%v", version, err)
		}
		var id, versionOfRow, updated, total int64
		var device, rule, display string
		err = db.QueryRow(`SELECT id, device_id, sync_ver, updated_at, upload + download, rule_group
			FROM traffic_aggregated WHERE id = 7`).Scan(&id, &device, &versionOfRow, &updated, &total, &rule)
		if err != nil || id != 7 || device != "lenovo" || versionOfRow != 7 || updated != 120000 || total != 46 || rule != "match" {
			t.Fatalf("migrated row: %d %s %d %d %d %s err=%v", id, device, versionOfRow, updated, total, rule, err)
		}
		err = db.QueryRow(`SELECT device_id, upload + download FROM traffic_summary WHERE id = 9`).Scan(&device, &total)
		if err != nil || device != "lenovo" || total != 46 {
			t.Fatalf("migrated summary: %s %d err=%v", device, total, err)
		}
		if err := db.QueryRow(`SELECT display_name FROM devices WHERE device_id = 'lenovo'`).Scan(&display); err != nil || display != "lenovo" {
			t.Fatalf("registered device: %q err=%v", display, err)
		}
		if i == 0 {
			if _, err := db.Exec(`INSERT INTO traffic_aggregated
				(device_id, bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, upload, download, count)
				SELECT 'mac', bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, upload, download, count
				FROM traffic_aggregated WHERE id = 7`); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func newSyncTestService(t *testing.T, device string, hub bool, at time.Time) *service {
	t.Helper()
	db, err := openDatabaseForDevice(filepath.Join(t.TempDir(), "sync.db"), device)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := newTestServiceOnDB(db)
	s.deviceID, s.hubMode = device, hub
	s.now = func() time.Time { return at }
	return s
}

func syncTestBucket(start, upload int64) replication.Bucket {
	return replication.Bucket{BucketStart: start, BucketEnd: start + minuteMS, SourceIP: "192.168.0.10",
		Host: "example.com", DestinationIP: "1.1.1.1", Process: "curl", Outbound: "proxy",
		Upload: upload, Download: upload * 2, Count: 2}
}

func syncTestRequest(t *testing.T, h http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := localTestRequest(method, path, bytes.NewReader(data))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func readSyncResponse[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIngestBucketsIdempotentAndMonotonic(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	handler := hub.routes()
	bucket := syncTestBucket(now.UnixMilli()-minuteMS, 10)
	bucket.RuleGroup = "match"
	for _, upload := range []int64{10, 10, 30, 1} {
		bucket.Upload, bucket.Download = upload, upload*2
		if upload == 1 {
			bucket.RuleGroup, bucket.Count = "unknown", 0
		}
		payload := replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{bucket}}
		rec := syncTestRequest(t, handler, "POST", "/api/ingest/buckets", payload)
		if got := readSyncResponse[replication.Ack](t, rec); !got.OK || got.Accepted != 1 {
			t.Fatalf("ingest: %+v", got)
		}
	}
	var count, upload, download, connections int
	var group, chains string
	if err := hub.db.QueryRow(`SELECT COUNT(*), SUM(upload), SUM(download), SUM(count), rule_group, chains
		FROM traffic_aggregated WHERE device_id = 'mac'`).Scan(&count, &upload, &download, &connections, &group, &chains); err != nil {
		t.Fatal(err)
	}
	if count != 1 || upload != 30 || download != 60 || connections != 2 || group != "match" || chains != "[]" {
		t.Fatalf("got %d %d %d %d %q %q", count, upload, download, connections, group, chains)
	}
	for _, id := range []string{"", "all", "mac!"} {
		if rec := syncTestRequest(t, handler, "POST", "/api/ingest/buckets", replication.Batch{DeviceID: id}); rec.Code != 400 {
			t.Fatalf("invalid device %q accepted: %d", id, rec.Code)
		}
	}
	bucket.BucketEnd++
	if rec := syncTestRequest(t, handler, "POST", "/api/ingest/buckets", replication.Batch{
		DeviceID: "invalid-batch", Buckets: []replication.Bucket{syncTestBucket(now.UnixMilli(), 1), bucket},
	}); rec.Code != 400 {
		t.Fatalf("invalid bucket accepted: %d", rec.Code)
	}
	if err := hub.db.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated WHERE device_id = 'invalid-batch'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid batch partially written: %d %v", count, err)
	}
}

func connectSyncTestAgent(t *testing.T, agent *service, handler http.Handler) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err == nil {
		server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
		server.Start()
		t.Cleanup(server.Close)
		agent.uploadURL = server.URL
		agent.uploadClient = nil
		return
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	t.Logf("loopback listener unavailable, exercising HTTP handlers with an in-process transport: %v", err)
	agent.uploadClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec.Result(), nil
	})}
}

func TestAgentOfflineBufferAndReconnectCatchup(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	agent := newSyncTestService(t, "mac", false, now)
	agent.uploadURL = "http://127.0.0.1:1"
	agent.uploadClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unreachable")
	})}
	logs := make([]trafficLog, 501)
	for i := range logs {
		logs[i] = trafficLog{Host: fmt.Sprintf("host-%d.example", i), Upload: 1, Download: 2}
	}
	if err := agent.addToAggregateBuffer(logs, now.UnixMilli()-minuteMS); err != nil {
		t.Fatal(err)
	}
	if err := agent.addToAggregateBuffer(logs[:1], now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := agent.syncOnce(ctx); err == nil {
		t.Fatal("offline sync succeeded")
	}
	if got, err := agent.loadUploadCursor(ctx); err != nil || got != 0 {
		t.Fatalf("offline cursor %d: %v", got, err)
	}
	var count int
	var maxVersion int64
	if err := agent.db.QueryRow(`SELECT COUNT(*), MAX(sync_ver) FROM traffic_aggregated WHERE device_id = 'mac'`).Scan(&count, &maxVersion); err != nil || count != 502 {
		t.Fatalf("all local buckets: %d (%v)", count, err)
	}

	hub := newSyncTestService(t, "lenovo", true, now)
	var batchesMu sync.Mutex
	var batches []int
	handler := hub.routes()
	connectSyncTestAgent(t, agent, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var payload replication.Batch
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			batchesMu.Lock()
			batches = append(batches, len(payload.Buckets))
			batchesMu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		handler.ServeHTTP(w, r)
	}))
	for i := 0; i < 2; i++ {
		if err := agent.syncOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	batchesMu.Lock()
	gotBatches := fmt.Sprint(batches)
	batchesMu.Unlock()
	if gotBatches != "[500 2 0]" {
		t.Fatalf("batch counts = %s", gotBatches)
	}
	if got, err := agent.loadUploadCursor(ctx); err != nil || got != maxVersion {
		t.Fatalf("synced cursor %d, want %d (%v)", got, maxVersion, err)
	}
	var total int64
	if err := hub.db.QueryRow(`SELECT SUM(upload + download) FROM traffic_aggregated WHERE device_id = 'mac'`).Scan(&total); err != nil || total != 1506 {
		t.Fatalf("hub total %d (%v)", total, err)
	}
}

func TestClockOffsetCompensation(t *testing.T) {
	for _, offset := range []time.Duration{5 * time.Minute, -8 * time.Hour, 5 * time.Second} {
		t.Run(offset.String(), func(t *testing.T) {
			now := time.Now().Truncate(time.Minute)
			hub := newSyncTestService(t, "lenovo", true, now.Add(offset))
			agent := newSyncTestService(t, "mac", false, now)
			agent.uploadURL = "http://127.0.0.1:18080"
			connectSyncTestAgent(t, agent, hub.routes())
			start := now.UnixMilli() - minuteMS
			if err := agent.addToAggregateBuffer([]trafficLog{{Host: "example.com", Upload: 1}}, start); err != nil {
				t.Fatal(err)
			}
			if err := agent.syncOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			var actualOffset, actualStart, actualEnd int64
			err := hub.db.QueryRow(`SELECT bucket_start, bucket_end, last_clock_offset_ms
				FROM traffic_aggregated JOIN devices USING (device_id) WHERE device_id = 'mac'`).Scan(&actualStart, &actualEnd, &actualOffset)
			wantStart := start
			if offset != 5*time.Second {
				wantStart += offset.Milliseconds()
			}
			if err != nil || actualStart != wantStart || actualEnd != wantStart+minuteMS || actualOffset != offset.Milliseconds() {
				t.Fatalf("got bucket %d–%d offset %d (%v), want %d–%d offset %d",
					actualStart, actualEnd, actualOffset, err, wantStart, wantStart+minuteMS, offset.Milliseconds())
			}
		})
	}
}

func TestLateHistoricalIngestRebuildsSummary(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	handler := hub.routes()
	start := now.Add(-48 * time.Hour).UnixMilli()
	if _, err := hub.db.Exec(`INSERT INTO traffic_aggregated
		(device_id, bucket_start, bucket_end, source_ip, host, process, outbound, upload, download, count)
		VALUES ('lenovo', ?, ?, '192.168.0.10', 'example.com', 'curl', 'proxy', 2, 0, 1)`, start, start+minuteMS); err != nil {
		t.Fatal(err)
	}
	for _, upload := range []int64{10, 20} {
		readSyncResponse[replication.Ack](t, syncTestRequest(t, handler, "POST", "/api/ingest/buckets",
			replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{syncTestBucket(start, upload)}}))
	}
	for device, want := range map[string]int64{"mac": 20, "all": 22, "lenovo": 2} {
		path := fmt.Sprintf("/api/traffic/aggregate?summary=1&dimension=sourceIP&device=%s&start=%d&end=%d", device, start, start+minuteMS)
		rows := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, handler, "GET", path, nil))
		if len(rows) != 1 || rows[0].Upload != want {
			t.Fatalf("device %s summary %+v, want upload %d", device, rows, want)
		}
	}
}

func TestMultiDeviceQueryFilteringAndDevicesAPI(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	handler := hub.routes()
	start := now.UnixMilli()
	if err := hub.addToAggregateBuffer([]trafficLog{{
		SourceIP: "192.168.0.10", Host: "example.com", Outbound: "proxy", Upload: 5,
	}}, start); err != nil {
		t.Fatal(err)
	}
	readSyncResponse[replication.Ack](t, syncTestRequest(t, handler, "POST", "/api/ingest/buckets",
		replication.Batch{DeviceID: "mac", DisplayName: "Mac", Buckets: []replication.Bucket{syncTestBucket(start, 10)}}))
	devices := readSyncResponse[devicesResponse](t, syncTestRequest(t, handler, "GET", "/api/devices", nil))
	if !devices.HubMode || devices.LocalDeviceID != "lenovo" || len(devices.Devices) != 2 ||
		!devices.Devices[0].IsLocal || devices.Devices[0].LastSeenAt != start ||
		devices.Devices[1].DeviceID != "mac" || devices.Devices[1].DisplayName != "Mac" ||
		devices.Devices[1].LastUploadAt != start || devices.Devices[1].LastBucketEnd != start+minuteMS {
		t.Fatalf("unexpected devices: %+v", devices)
	}
	for _, endpoint := range []string{
		"aggregate?dimension=sourceIP", "substats?dimension=sourceIP&label=192.168.0.10",
		"proxy-stats?dimension=sourceIP&parentLabel=192.168.0.10&host=example.com",
		"devices-by-host?host=example.com", "devices-by-proxy-host?proxy=proxy&host=example.com",
	} {
		for device, want := range map[string]int64{"all": 15, "lenovo": 5, "mac": 10} {
			path := fmt.Sprintf("/api/traffic/%s&device=%s&start=%d&end=%d", endpoint, device, start, start)
			rows := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, handler, "GET", path, nil))
			if len(rows) != 1 || rows[0].Upload != want {
				t.Fatalf("%s device %s: %+v, want upload %d", endpoint, device, rows, want)
			}
		}
	}
	path := fmt.Sprintf("/api/traffic/trend?device=mac&start=%d&end=%d", start, start)
	trend := readSyncResponse[[]trendPoint](t, syncTestRequest(t, handler, "GET", path, nil))
	if len(trend) != 1 || trend[0].Upload != 10 {
		t.Fatalf("remote trend: %+v", trend)
	}
	trend = readSyncResponse[[]trendPoint](t, syncTestRequest(t, handler, "GET", path+"&summary=1", nil))
	if len(trend) != 1 || trend[0].Upload != 10 {
		t.Fatalf("remote summary trend: %+v", trend)
	}
	path = fmt.Sprintf("/api/traffic/details?dimension=sourceIP&primary=192.168.0.10&secondary=example.com&device=mac&start=%d&end=%d", start, start)
	details := readSyncResponse[[]connectionDetail](t, syncTestRequest(t, handler, "GET", path, nil))
	if len(details) != 1 || details[0].Upload != 10 {
		t.Fatalf("remote details: %+v", details)
	}
}

func TestLateIngestPreservesRetainedSummary(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(12 * time.Hour)
	hub := newSyncTestService(t, "lenovo", true, now)
	start := now.Add(-45 * 24 * time.Hour).UnixMilli()
	handler := hub.routes()
	for i := 0; i < 2; i++ {
		readSyncResponse[replication.Ack](t, syncTestRequest(t, handler, "POST", "/api/ingest/buckets",
			replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{syncTestBucket(start+int64(i)*minuteMS, 10)}}))
		if i == 0 {
			if err := hub.cleanupOldLogs(now.UnixMilli()); err != nil {
				t.Fatal(err)
			}
		}
	}

	path := fmt.Sprintf("/api/traffic/aggregate?summary=1&dimension=sourceIP&device=mac&start=%d&end=%d", start, start+2*minuteMS)
	rows := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, handler, "GET", path, nil))
	if len(rows) != 1 || rows[0].Upload != 20 {
		t.Fatalf("late batch lost retained traffic: %+v", rows)
	}
}

func TestRetryAfterClockAdjustmentKeepsOriginalBucket(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	agent := newSyncTestService(t, "mac", false, now)
	agent.uploadURL = "http://127.0.0.1:18080"
	attempt := 0
	handler := hub.routes()
	agent.uploadClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if r.Method == "POST" {
			attempt++
			if attempt == 1 && rec.Code == http.StatusOK {
				return nil, errors.New("response dropped after Hub committed")
			}
		}
		return rec.Result(), nil
	})}
	start := now.UnixMilli() - minuteMS
	if err := agent.addToAggregateBuffer([]trafficLog{{Host: "example.com", Upload: 10}}, start); err != nil {
		t.Fatal(err)
	}
	hub.now = func() time.Time { return now.Add(5 * time.Minute) }
	if err := agent.syncOnce(context.Background()); err == nil {
		t.Fatal("missing simulated response loss")
	}
	hub.now = func() time.Time { return now.Add(6 * time.Minute) }
	if err := agent.syncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	var count, upload, bucketStart, offset int64
	err := hub.db.QueryRow(`SELECT COUNT(*), SUM(upload), MIN(bucket_start), last_clock_offset_ms
		FROM traffic_aggregated JOIN devices USING (device_id) WHERE device_id = 'mac'`).
		Scan(&count, &upload, &bucketStart, &offset)
	if err != nil || count != 1 || upload != 10 || bucketStart != start+5*minuteMS || offset != 6*minuteMS {
		t.Fatalf("unexpected retry: %d rows, %d upload, %d start, %d offset (%v)", count, upload, bucketStart, offset, err)
	}
}

func TestUploadCursorBelongsToTheDevice(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	agent := newSyncTestService(t, "mac", false, now)
	agent.uploadURL = "http://127.0.0.1:18080"
	connectSyncTestAgent(t, agent, hub.routes())
	ctx := context.Background()
	for _, device := range []string{"mac", "windows"} {
		agent.deviceID = device
		agent.syncVer = 0
		if err := agent.addToAggregateBuffer([]trafficLog{{Host: "example.com", Upload: 5}}, now.UnixMilli()-minuteMS); err != nil {
			t.Fatal(err)
		}
		if err := agent.syncOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	err := hub.db.QueryRow(`SELECT COUNT(*) FROM traffic_aggregated WHERE device_id IN ('mac', 'windows')`).Scan(&count)
	if err != nil || count != 2 {
		t.Fatalf("switching device skipped a bucket: count %d (%v)", count, err)
	}
}

func TestHubBuildsDailySummaryWithoutMihomo(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(-time.Minute)
	hub := newSyncTestService(t, "lenovo", true, now)
	bucket := syncTestBucket(now.UnixMilli(), 10)
	readSyncResponse[replication.Ack](t, syncTestRequest(t, hub.routes(), "POST", "/api/ingest/buckets",
		replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{bucket}}))
	hub.now = func() time.Time { return now.Add(time.Minute) }
	hub.collectOnce(context.Background())
	var upload int64
	if err := hub.db.QueryRow(`SELECT upload FROM traffic_summary WHERE device_id = 'mac' AND dimension = 'total'`).
		Scan(&upload); err != nil || upload != 10 {
		t.Fatalf("rollup without a collector: %d (%v)", upload, err)
	}
}

func TestHubModeLANSecurity(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "192.168.0.105")
	now := time.Now()
	hub := newSyncTestService(t, "lenovo", true, now)
	hub.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090", Secret: "local-secret"})
	handler := hub.routes()
	for _, tc := range []struct {
		method, path string
		body         string
		want         int
	}{
		{"GET", "/", "", 200},
		{"HEAD", "/app.js", "", 200},
		{"GET", "/api/devices", "", 200},
		{"HEAD", "/api/time", "", 200},
		{"GET", "/api/time", "", 200},
		{"POST", "/api/ingest/buckets", `{"deviceId":"mac","buckets":[]}`, 200},
		{"GET", "/api/traffic/aggregate?dimension=sourceIP&start=1&end=2", "", 200},
		{"GET", "/api/settings/mihomo", "", 200},
		{"PUT", "/api/settings/domain-grouping", `{"enabled":true}`, 403},
		{"PUT", "/api/settings/retention", `{"days":30}`, 403},
		{"GET", "/api/settings", "", 403},
		{"PUT", "/api/settings", "", 403},
		{"GET", "/api/auto-switch/groups", "", 403},
		{"GET", "/api/auto-switch/events", "", 403},
		{"PUT", "/api/settings/mihomo", "", 403},
		{"PUT", "/api/settings/direct-traffic-filter", "", 403},
		{"PUT", "/api/auto-switch/settings", "", 403},
		{"DELETE", "/api/traffic/logs", "", 403},
	} {
		req := httptest.NewRequest(tc.method, "http://192.168.0.105:18080"+tc.path, bytes.NewBufferString(tc.body))
		req.RemoteAddr = "192.168.0.50:54321"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
		if tc.path == "/api/devices" && readSyncResponse[devicesResponse](t, rec).LocalControls {
			t.Fatal("LAN clients must not see local controls")
		}
		if tc.method == "GET" && tc.path == "/api/settings/mihomo" && rec.Code == 200 {
			if got := readSyncResponse[mihomoSettings](t, rec); got.Secret != "" || got.URL == "" {
				t.Errorf("LAN settings: %+v", got)
			}
		}
	}

	for _, tc := range []struct{ peer, host, origin, site string }{
		{"198.51.100.50:54321", "192.168.0.105:18080", "", ""},
		{"192.168.0.50:54321", "other.example:18080", "", ""},
		{"192.168.0.50:54321", "192.168.0.105:18080", "http://other.example", ""},
		{"192.168.0.50:54321", "192.168.0.105:18080", "", "cross-site"},
	} {
		req := httptest.NewRequest("GET", "http://"+tc.host+"/api/devices", nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Sec-Fetch-Site", tc.site)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("unexpected access for %+v: %d", tc, rec.Code)
		}
	}
	local := readSyncResponse[mihomoSettings](t, syncTestRequest(t, handler, "GET", "/api/settings/mihomo", nil))
	if local.Secret != "local-secret" {
		t.Fatal("loopback secret unexpectedly redacted")
	}
}

func TestLoadConfigCompiledDefaultsAndEnvOverride(t *testing.T) {
	origDeviceID, origUploadURL := defaultDeviceID, defaultUploadURL
	defer func() {
		defaultDeviceID, defaultUploadURL = origDeviceID, origUploadURL
	}()

	defaultDeviceID = "windows"
	defaultUploadURL = "http://192.168.0.105:18080/"
	t.Setenv("TRAFFIC_MONITOR_DEVICE_ID", "")
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_URL", "")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig with compiled defaults: %v", err)
	}
	if cfg.DeviceID != "windows" {
		t.Fatalf("got DeviceID %q, want %q", cfg.DeviceID, "windows")
	}
	if cfg.UploadURL != "http://192.168.0.105:18080" {
		t.Fatalf("got UploadURL %q, want %q", cfg.UploadURL, "http://192.168.0.105:18080")
	}

	t.Setenv("TRAFFIC_MONITOR_DEVICE_ID", "win-laptop")
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_URL", "http://192.168.0.200:18080/")
	cfg, err = loadConfig()
	if err != nil {
		t.Fatalf("loadConfig with env override: %v", err)
	}
	if cfg.DeviceID != "win-laptop" {
		t.Fatalf("got DeviceID %q, want %q", cfg.DeviceID, "win-laptop")
	}
	if cfg.UploadURL != "http://192.168.0.200:18080" {
		t.Fatalf("got UploadURL %q, want %q", cfg.UploadURL, "http://192.168.0.200:18080")
	}
}

func TestDashboardCalendarTotalsAndDeviceIdentity(t *testing.T) {
	day := time.Date(2026, 12, 11, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	start := day.UnixMilli()
	hub := newSyncTestService(t, "lenovo", true, day.Add(72*time.Hour))
	h := hub.routes()
	for _, id := range []string{"mac", "windows"} {
		buckets := []replication.Bucket{}
		for _, v := range []struct{ minute, upload int64 }{{-1, 100}, {0, 1}, {479, 2}, {480, 4}, {1439, 8}, {1440, 200}} {
			b := syncTestBucket(start+v.minute*minuteMS, v.upload)
			b.SourceIP = "127.0.0.1"
			b.RuleGroup = "match"
			if v.minute == 480 {
				b.Outbound = "other"
			}
			buckets = append(buckets, b)
		}
		readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", replication.Batch{DeviceID: id, Buckets: buckets}))
	}
	if err := hub.addToAggregateBuffer([]trafficLog{{Host: "example.com", SourceIP: "127.0.0.1", DestinationIP: "1.1.1.1", Process: "curl", Outbound: "proxy", RuleGroup: "match", Upload: 5, Download: 10}}, start); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		return syncTestRequest(t, h, "GET", "/api/traffic/"+path+fmt.Sprintf("&start=%d&end=%d", start, start+summaryBucketSize-minuteMS), nil)
	}
	for _, summary := range []string{"", "&summary=1"} {
		t.Run("time"+summary, func(t *testing.T) {
			a := readSyncResponse[[]aggregatedData](t, get("aggregate?dimension=outbound"+summary))
			if len(a) != 2 || a[0].Label != "proxy" || a[0].Upload != 27 || a[1].Upload != 8 {
				t.Errorf("proxy totals: %+v", a)
			}
			totals := readSyncResponse[[]trendPoint](t, get("trend?bucket=86400000&utcOffset=480"+summary))
			if len(totals) != 1 || totals[0].Timestamp != start || totals[0].Upload != 35 {
				t.Errorf("calendar trend: %+v", totals)
			}
			for scope, want := range map[string]int64{"outbound&label=proxy": 27, "device&label=windows": 15, "host&label=example.com": 35, "rule&label=match": 35} {
				points := readSyncResponse[[]trendPoint](t, get("trend?bucket=3600000&dimension="+scope+summary))
				var upload int64
				for _, p := range points {
					upload += p.Upload
				}
				if len(points) != 24 || upload != want {
					t.Errorf("scope %s upload=%d, want %d", scope, upload, want)
				}
			}
		})
		t.Run("device"+summary, func(t *testing.T) {
			a := readSyncResponse[[]aggregatedData](t, get("aggregate?dimension=device"+summary))
			if len(a) != 3 || a[0].Label != "mac" || a[1].Label != "windows" || a[2].Label != "lenovo" || a[2].Upload != 5 {
				t.Fatalf("devices: %+v", a)
			}
			byHost := readSyncResponse[[]aggregatedData](t, get("devices-by-host?group=device&host=example.com"+summary))
			if len(byHost) != 3 || byHost[0].Label != "mac" || byHost[1].Label != "windows" || byHost[2].Label != "lenovo" {
				t.Errorf("devices sharing a source IP: %+v", byHost)
			}
			for _, id := range []string{"mac", "lenovo"} {
				b := readSyncResponse[[]aggregatedData](t, get("substats?dimension=device&label="+id+summary))
				if len(b) != 1 || b[0].Label != "example.com" || (id == "mac" && b[0].Upload != 15) || (id == "lenovo" && b[0].Upload != 5) {
					t.Errorf("hosts %s: %+v", id, b)
				}
			}
			b := readSyncResponse[[]aggregatedData](t, get("substats?dimension=device&device=mac&label=windows"+summary))
			if len(b) != 0 {
				t.Errorf("cross-device data leaked: %+v", b)
			}
		})
	}
	details := readSyncResponse[[]map[string]any](t, get("details?dimension=outbound&primary=proxy&secondary=example.com"))
	seen := map[any]bool{}
	for _, d := range details {
		seen[d["deviceId"]] = true
	}
	if len(details) != 3 || !seen["lenovo"] || !seen["mac"] || !seen["windows"] {
		t.Errorf("merged identities: %+v", details)
	}
	only := readSyncResponse[[]map[string]any](t, get("details?dimension=device&primary=mac&secondary=example.com"))
	if len(only) != 2 || only[0]["deviceId"] != "mac" {
		t.Errorf("mac details: %+v", only)
	}
}

func TestDashboardSummaryEdgesAndFilteredTrend(t *testing.T) {
	start := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC).UnixMilli()
	s := newSyncTestService(t, "lenovo", true, time.UnixMilli(start+6*summaryBucketSize))
	h := s.routes()
	buckets := []replication.Bucket{}
	for i := int64(-1); i <= 7; i++ {
		b := syncTestBucket(start+i*summaryBucketSize/2, 1)
		b.Host = "a.example.com"
		buckets = append(buckets, b)
	}
	readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", replication.Batch{DeviceID: "mac", Buckets: buckets}))
	if err := s.updateDomainGroupingEnabled(true); err != nil {
		t.Fatal(err)
	}
	for _, summary := range []string{"", "&summary=1"} {
		for _, label := range []string{"aggregate?dimension=device", "substats?dimension=device&label=mac", "substats?dimension=outbound&label=proxy", "substats?dimension=host&label=example.com"} {
			path := fmt.Sprintf("/api/traffic/%s&start=%d&end=%d%s", label, start, start+3*summaryBucketSize-1, summary)
			rows := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, h, "GET", path, nil))
			if len(rows) != 1 || rows[0].Upload != 6 || (label == "substats?dimension=host&label=example.com" && rows[0].Label != "a.example.com") {
				t.Errorf("%s: %+v", path, rows)
			}
		}
		path := fmt.Sprintf("/api/traffic/trend?dimension=host&label=example.com&bucket=86400000&start=%d&end=%d%s", start, start+3*summaryBucketSize-1, summary)
		points := readSyncResponse[[]trendPoint](t, syncTestRequest(t, h, "GET", path, nil))
		if len(points) != 4 || points[0].Timestamp != start || points[0].Upload != 1 || points[1].Upload != 2 || points[2].Upload != 2 || points[3].Upload != 1 {
			t.Errorf("partial-day trend: %+v", points)
		}
	}
	for _, q := range []string{"dimension=outbound", "label=other", "dimension=bad&label=x", "utcOffset=bad", "utcOffset=1500", "bucket=bad", "bucket=-1"} {
		if rec := syncTestRequest(t, h, "GET", "/api/traffic/trend?start=100&end=101&"+q, nil); rec.Code != 400 {
			t.Errorf("%s: got %d", q, rec.Code)
		}
	}
}

func TestDashboardDoesNotInventMinutesForExpiredTraffic(t *testing.T) {
	day := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC).UnixMilli()
	s := newSyncTestService(t, "lenovo", true, time.UnixMilli(day+40*summaryBucketSize))
	h := s.routes()
	readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", replication.Batch{
		DeviceID: "mac", Buckets: []replication.Bucket{syncTestBucket(day, 13), syncTestBucket(day+minuteMS, 3)},
	}))
	mustOK(t, storage.BackfillSummary(s.db, s.currentTime().UnixMilli()))
	if _, err := s.db.Exec(`DELETE FROM traffic_aggregated WHERE device_id='mac' AND bucket_start=?`, day); err != nil {
		t.Fatal(err)
	}
	get := func(path string, start, end int64) *httptest.ResponseRecorder {
		return syncTestRequest(t, h, "GET", fmt.Sprintf("/api/traffic/%s&start=%d&end=%d", path, start, end-1), nil)
	}
	end := day + summaryBucketSize
	for _, path := range []string{"aggregate?dimension=device", "trend?bucket=86400000", "substats?dimension=device&label=mac"} {
		if rec := get(path+"&summary=1", day+minuteMS, end); rec.Code != 400 {
			t.Errorf("cannot split an archived day: %s got %d", path, rec.Code)
		}
		if rec := get(path+"&summary=1&device=lenovo", day+minuteMS, end); rec.Code != 200 {
			t.Errorf("unrelated device was blocked: %s got %d", path, rec.Code)
		}
	}
	detail := readSyncResponse[[]trendPoint](t, get("trend?bucket=86400000", day, end))
	if len(detail) != 1 || !detail[0].Archived || detail[0].Upload != 3 {
		t.Errorf("expected retained minutes with notice: %+v", detail)
	}
	for _, path := range []string{"trend?bucket=86400000&utcOffset=480", "trend?bucket=3600000&dimension=outbound&label=proxy"} {
		points := readSyncResponse[[]trendPoint](t, get(path+"&summary=1", day, end))
		p := points[0]
		if !p.Archived || p.Upload != 16 || p.Download != 32 || p.ArchivedUpload != 13 || p.ArchivedDownload != 26 {
			t.Errorf("rollup-only portion must be identifiable: %+v", p)
		}
	}
	daily := readSyncResponse[[]trendPoint](t, get("trend?bucket=86400000&summary=1", day, end))
	if len(daily) != 1 || daily[0].Upload != 16 || daily[0].Archived {
		t.Errorf("expected exact UTC rollup: %+v", daily)
	}
}
