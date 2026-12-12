package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCurrentMinuteAndRuleIdentity(t *testing.T) {
	now := time.Now().Truncate(time.Minute).Add(15 * time.Second)
	ctx := context.Background()
	hub := newSyncTestService(t, "hub", true, now)
	agent := newSyncTestService(t, "sample", false, now)
	connectSyncTestAgent(t, agent, hub.routes())
	for i := 1; i <= 2; i++ {
		mustOK(t, agent.addToAggregateBuffer([]trafficLog{
			{Host: "a.example", RuleGroup: "port:443", Upload: 10},
			{Host: "a.example", RuleGroup: "port:8443", Upload: 20},
		}, now.UnixMilli()))
		for _, svc := range []*service{agent, hub} {
			rows, err := svc.queryAggregate("rule", now.UnixMilli()-minuteMS, now.UnixMilli(), false)
			mustOK(t, err)
			if len(rows) != 2 || rows[0].Upload != int64(20*i) || rows[1].Upload != int64(10*i) {
				t.Fatalf("%s cycle %d: %+v", svc.deviceID, i, rows)
			}
			if svc == agent {
				mustOK(t, agent.syncOnce(ctx))
			}
		}
	}
}

func TestClockChangePreservesBothMinutes(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	ctx := context.Background()
	hub := newSyncTestService(t, "hub", true, now)
	agent := newSyncTestService(t, "sample", false, now)
	connectSyncTestAgent(t, agent, hub.routes())
	for i, offset := range []int{31, 29} {
		at := now.Add(time.Duration(i) * time.Minute)
		agent.now = func() time.Time { return at }
		hub.now = func() time.Time { return at.Add(time.Duration(offset) * time.Second) }
		mustOK(t, agent.addToAggregateBuffer([]trafficLog{{Host: "a.example", Upload: int64(i+1) * 10}}, at.UnixMilli()-minuteMS))
		mustOK(t, agent.syncOnce(ctx))
	}
	var count, upload, slots int
	mustOK(t, hub.db.QueryRow("SELECT COUNT(*),SUM(upload),COUNT(DISTINCT bucket_start) FROM traffic_aggregated").Scan(&count, &upload, &slots))
	if count != 2 || upload != 30 || slots != 1 {
		t.Fatalf("rows %d bytes %d slots %d", count, upload, slots)
	}
}

func TestRejectInvalidAcknowledgement(t *testing.T) {
	now := time.Now()
	ctx := context.Background()
	for _, body := range []string{"{}", "<html>", `{"ok":false,"accepted":1}`, `{"ok":true,"accepted":0}`} {
		agent := newSyncTestService(t, "sample", false, now)
		hub := newSyncTestService(t, "hub", true, now)
		handler := hub.routes()
		connectSyncTestAgent(t, agent, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" {
				handler.ServeHTTP(w, r)
				return
			}
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			var bad map[string]any
			if json.Unmarshal([]byte(body), &bad) == nil {
				bad["hubId"] = payload["hubId"]
				bad["protocolVersion"] = payload["protocolVersion"]
				bad["epoch"] = payload["epoch"]
				_ = json.NewEncoder(w).Encode(bad)
			} else {
				fmt.Fprint(w, body)
			}
		}))
		mustOK(t, agent.addToAggregateBuffer([]trafficLog{{Host: "a.example", Upload: 1}}, now.UnixMilli()-minuteMS))
		if agent.syncOnce(ctx) == nil {
			t.Errorf("accepted %q", body)
		}
		cursor, err := agent.loadUploadCursor(ctx)
		mustOK(t, err)
		if cursor != 0 {
			t.Errorf("advanced to %d", cursor)
		}
	}
}

func TestHubReplacementReplaysLocalMinutes(t *testing.T) {
	now := time.Now()
	a := newSyncTestService(t, "sample", false, now)
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "a.example", Upload: 1}}, now.UnixMilli()-minuteMS))
	for i := 0; i < 2; i++ {
		h := newSyncTestService(t, "hub", true, now)
		connectSyncTestAgent(t, a, h.routes())
		mustOK(t, a.syncOnce(context.Background()))
		var n int
		mustOK(t, h.db.QueryRow("SELECT COUNT(*) FROM traffic_aggregated").Scan(&n))
		if n != 1 {
			t.Fatalf("hub %d: %d rows", i, n)
		}
	}
}

func TestHeartbeatAndWatch(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "hub", true, now)
	h := hub.routes()
	list := func() deviceInfo {
		return readSyncResponse[devicesResponse](t, syncTestRequest(t, h, "GET", "/api/devices", nil)).Devices[1]
	}
	_, err := hub.db.Exec("INSERT INTO devices(device_id) VALUES('mac')")
	mustOK(t, err)
	if list().Status != "waiting" {
		t.Fatal("missing heartbeat must remain unknown")
	}
	first := now.UnixMilli()
	beat := syncTestBatch(t, hub, "mac", syncTestBucket(first, 10))
	beat.HeartbeatMS = 120000
	readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", beat))
	now = now.Add(6 * time.Minute)
	hub.now = func() time.Time { return now }
	if list().Status != "offline" {
		t.Fatal("heartbeat should have expired")
	}
	beat.Buckets = nil
	beat.HeartbeatMS = 600000
	readSyncResponse[replication.Ack](t, syncTestRequest(t, h, "POST", "/api/ingest/buckets", beat))
	now = now.Add(10 * time.Minute)
	if got := list(); got.Status != "online" || got.LastUploadAt != first || got.LastSeenAt != first+360000 {
		t.Fatalf("heartbeat and upload times: %+v", got)
	}
	if hub.watch.Active(now) {
		t.Fatal("device queries should not activate live mode")
	}
	readSyncResponse[devicesResponse](t, syncTestRequest(t, h, "GET", "/api/devices?live=1", nil))
	if !hub.watch.Active(now) || hub.watch.Active(now.Add(replication.WatchLease)) {
		t.Fatal("bad live lease")
	}
}

func TestWakeIdleUploadAndCancel(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	hub := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "mac", false, now)
	a.sampled = make(chan struct{}, 1)
	handler := hub.routes()
	waiting := make(chan struct{}, 1)
	posted := make(chan struct{}, 4)
	connectSyncTestAgent(t, a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("waitMs") == "120000" {
			select {
			case waiting <- struct{}{}:
			default:
			}
		}
		handler.ServeHTTP(w, r)
		if r.Method == "POST" {
			select {
			case posted <- struct{}{}:
			default:
			}
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.runUploader(ctx) }()
	expect := func(ch <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("timeout: %s", name)
		}
	}
	defer func() { cancel(); expect(done, "stop uploader") }()
	expect(posted, "startup heartbeat")
	expect(waiting, "long poll")
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "test.example", Upload: 3}}, now.UnixMilli()))
	a.sampled <- struct{}{}
	if len(posted) != 0 {
		t.Fatal("background upload before wake")
	}
	readSyncResponse[devicesResponse](t, syncTestRequest(t, handler, "GET", "/api/devices?live=1", nil))
	expect(posted, "wake")
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "test.example", Upload: 4}}, now.UnixMilli()))
	a.sampled <- struct{}{}
	expect(posted, "live sample")
	var count, total int
	mustOK(t, hub.db.QueryRow("SELECT COUNT(*),SUM(upload) FROM traffic_aggregated").Scan(&count, &total))
	if count != 1 || total != 7 {
		t.Fatalf("rows=%d bytes=%d", count, total)
	}
}

func TestFirstBindingWithPartialHubAndExactBatches(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour)
	h := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "mac", false, now)
	ctx := context.Background()
	mustOK(t, h.ingestBuckets(ctx, syncTestBatch(t, h, "mac"), now.UnixMilli()))
	for day := 1; day <= 2; day++ {
		logs := make([]trafficLog, replication.BatchSize)
		for i := range logs {
			logs[i] = trafficLog{Host: fmt.Sprintf("demo%d.example", i), Upload: 1}
		}
		mustOK(t, a.addToAggregateBuffer(logs, now.Add(-time.Duration(day)*24*time.Hour).UnixMilli()))
		mustOK(t, a.flushAggregateBuffer())
	}
	_, err := a.db.Exec("INSERT INTO app_settings(key,value) VALUES ('upload_last_synced_ver:mac','1000')")
	mustOK(t, err)
	connectSyncTestAgent(t, a, h.routes())
	mustOK(t, a.syncOnce(ctx))
	for completed := 0; completed <= 2; completed++ {
		var days, total int
		mustOK(t, h.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(upload),0) FROM traffic_summary WHERE dimension='total'").Scan(&days, &total))
		if days != completed || total != completed*replication.BatchSize {
			t.Fatalf("after %d background steps: days=%d total=%d", completed, days, total)
		}
		rows, err := h.querySummaryAggregate("device", now.UnixMilli()-2*summaryBucketSize, now.UnixMilli()-1, true, "mac")
		mustOK(t, err)
		if len(rows) != 1 || rows[0].Upload != 2*replication.BatchSize {
			t.Fatalf("after %d background steps: %+v", completed, rows)
		}
		more, err := storage.BackfillOneDay(ctx, h.db, now.UnixMilli())
		mustOK(t, err)
		if more != (completed < 2) {
			t.Fatalf("backfill result %v after %d steps", more, completed)
		}
	}
}

func TestPollingLimits(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_UPLOAD_INTERVAL", "")
	for raw, want := range map[string]time.Duration{"": 15 * time.Second, "1m": time.Minute, "5s": 5 * time.Second, "2s": 0, "2m": 0, "invalid": 0} {
		t.Setenv("TRAFFIC_MONITOR_POLL_INTERVAL", raw)
		cfg, err := loadConfig()
		if (err != nil) != (want == 0) || (want != 0 && (cfg.PollInterval != want || cfg.UploadInterval != 2*time.Minute)) {
			t.Fatalf("poll %q: %s %s %v", raw, cfg.PollInterval, cfg.UploadInterval, err)
		}
	}
}

func TestHubResumesInterruptedRollupOnStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	cfg := config{HubMode: true, DeviceID: "hub", ListenAddr: "127.0.0.1:0"}
	now := time.Now().UTC().Truncate(24 * time.Hour)
	db, err := storage.OpenHub(path, cfg.DeviceID)
	mustOK(t, err)
	h := newTestServiceOnDB(db)
	h.deviceID, h.hubMode = "hub", true
	midnight := now.UnixMilli() - summaryBucketSize
	for _, device := range []string{"east", "west", "north"} {
		rows := []replication.Bucket{syncTestBucket(midnight-minuteMS, 100), syncTestBucket(midnight, 30)}
		batch := syncTestBatch(t, h, device, rows...)
		batch.More = true
		mustOK(t, h.ingestBuckets(context.Background(), batch, now.UnixMilli()))
	}
	mustOK(t, db.Close())
	app, err := newApplication(cfg, path)
	mustOK(t, err)
	app.start()
	defer func() { mustOK(t, app.shutdown()) }()
	deadline := time.Now().Add(4 * time.Second)
	for {
		var n, total int
		mustOK(t, app.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(upload),0) FROM traffic_summary WHERE dimension='total'").Scan(&n, &total))
		if n == 6 && total == 390 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("on restart: days=%d bytes=%d", n, total)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClearAgentStartsIndependentTotalsWithinMinute(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "mac", false, now)
	connectSyncTestAgent(t, a, h.routes())
	for i, bytes := range []int64{100, 20, 5} {
		if i > 0 {
			readSyncResponse[map[string]bool](t, syncTestRequest(t, a.routes(), http.MethodDelete, "/api/traffic/logs", nil))
		}
		mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "clear.example", Upload: bytes}}, now.UnixMilli()))
		for replay := 0; replay < 2; replay++ {
			if replay > 0 {
				_, err := a.db.Exec("DELETE FROM app_settings WHERE key='upload_hub_id:mac'")
				mustOK(t, err)
			}
			mustOK(t, a.syncOnce(ctx))
			cursor, err := a.loadUploadCursor(ctx)
			mustOK(t, err)
			var local, remote int64
			mustOK(t, a.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&local))
			mustOK(t, h.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&remote))
			if cursor != int64(i+1) || local != bytes || remote != []int64{100, 120, 125}[i] {
				t.Fatalf("step %d replay %d: cursor=%d agent=%d hub=%d", i, replay, cursor, local, remote)
			}
		}
	}
}

func TestClearedAgentWaitsForCompatibleHub(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	ctx := context.Background()
	a := newSyncTestService(t, "mac", false, now)
	readSyncResponse[map[string]bool](t, syncTestRequest(t, a.routes(), http.MethodDelete, "/api/traffic/logs", nil))
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "test.example", Upload: 20}}, now.UnixMilli()))
	connectSyncTestAgent(t, a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("sent cleared traffic to incompatible Hub")
		}
		writeJSON(w, 200, replication.HubTime{HubID: "old", ServerTimeMS: now.UnixMilli()})
	}))
	if a.syncOnce(ctx) == nil {
		t.Fatal("expected error for incompatible hub")
	}
	cursor, err := a.loadUploadCursor(ctx)
	mustOK(t, err)
	if cursor != 0 {
		t.Fatal("acknowledged pending traffic")
	}
	h := newSyncTestService(t, "hub", true, now)
	connectSyncTestAgent(t, a, h.routes())
	mustOK(t, a.syncOnce(ctx))
	var remote int
	mustOK(t, h.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&remote))
	if remote != 20 {
		t.Fatalf("remote=%d", remote)
	}
}

func TestQueuedIngestInvalidatesSummaryBuiltAcrossMidnight(t *testing.T) {
	ctx := context.Background()
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	h := newSyncTestService(t, "hub", true, midnight)
	b := syncTestBucket(midnight.UnixMilli()-minuteMS, 10)
	batch := syncTestBatch(t, h, "mac", b)
	received := midnight.Add(-time.Second).UnixMilli()
	mustOK(t, h.ingestBuckets(ctx, batch, received))
	mustOK(t, storage.BackfillSummary(h.db, midnight.UnixMilli()))
	// 请求时间早于午夜，等待写锁期间上个 UTC 日已完成汇总。
	batch.Buckets[0].Upload = 15
	mustOK(t, h.ingestBuckets(ctx, batch, received))
	rows, err := h.querySummaryAggregate("device", midnight.UnixMilli()-summaryBucketSize, midnight.UnixMilli()-1, true, "mac")
	mustOK(t, err)
	if len(rows) != 1 || rows[0].Upload != 15 {
		t.Fatalf("stale rollup: %+v", rows)
	}
}

func TestSummaryWorkerRetriesAfterSQLiteWriteConflict(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour)
	h := newSyncTestService(t, "hub", true, now)
	h.summaryWake = make(chan struct{}, 1)
	row := syncTestBucket(now.UnixMilli()-minuteMS, 15)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	batch := syncTestBatch(t, h, "mac", row)
	batch.More = true
	mustOK(t, h.ingestBuckets(ctx, batch, now.UnixMilli()))
	// 固定一个独立写事务，第二个连接能读到分钟，但暂时不能写汇总。
	h.db.SetMaxOpenConns(2)
	lock, err := h.db.Begin()
	mustOK(t, err)
	defer lock.Rollback()
	_, err = lock.Exec("UPDATE devices SET display_name='pending' WHERE device_id='mac'")
	mustOK(t, err)
	_, err = h.db.Exec("PRAGMA busy_timeout=1")
	mustOK(t, err)
	attempts := make(chan struct{}, 2)
	h.now = func() time.Time {
		select {
		case attempts <- struct{}{}:
		default:
		}
		return now
	}
	done := make(chan struct{})
	go func() { defer close(done); h.runSummaryWorker(ctx) }()
	defer func() { cancel(); <-done }()
	for i := 0; i < 2; i++ {
		select {
		case <-attempts:
		case <-time.After(2 * time.Second):
			t.Fatalf("missing worker attempt %d", i+1)
		}
	}
	rows, err := h.querySummaryAggregate("device", now.UnixMilli()-summaryBucketSize, now.UnixMilli()-1, true, "mac")
	mustOK(t, err)
	if len(rows) != 1 || rows[0].Upload != 15 {
		t.Fatalf("fallback under lock: %+v", rows)
	}
	mustOK(t, lock.Rollback())
	deadline := time.Now().Add(3 * time.Second)
	for {
		var sum int
		mustOK(t, h.db.QueryRow("SELECT COALESCE(SUM(upload),0) FROM traffic_summary WHERE dimension='total'").Scan(&sum))
		if sum == 15 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker stopped after conflict: total=%d", sum)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHubRejectsOldUploadsAndHeartbeatsBeforeWriting(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	handler := h.routes()
	valid := syncTestBatch(t, h, "mac", syncTestBucket(now.UnixMilli(), 100))
	for _, tc := range []struct {
		name   string
		change func(*replication.Batch)
		want   int
	}{
		{"old agent after clear", func(b *replication.Batch) { b.ProtocolVersion = 0 }, 400},
		{"old heartbeat", func(b *replication.Batch) { b.ProtocolVersion = 0; b.Buckets = nil }, 400},
		{"wrong protocol", func(b *replication.Batch) { b.ProtocolVersion++ }, 400},
		{"missing hub", func(b *replication.Batch) { b.HubID = "" }, 400},
		{"changed hub", func(b *replication.Batch) { b.HubID = "other" }, 409},
		{"missing epoch", func(b *replication.Batch) { b.Epoch = "" }, 400},
		{"missing origin", func(b *replication.Batch) { b.Buckets[0].AgentBucketStart = 0 }, 400},
		{"misaligned", func(b *replication.Batch) { b.Buckets[0].AgentBucketStart++ }, 400},
		{"missing rule", func(b *replication.Batch) { b.Buckets[0].RuleGroup = "" }, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := valid
			b.Buckets = append([]replication.Bucket(nil), valid.Buckets...)
			tc.change(&b)
			if r := syncTestRequest(t, handler, "POST", "/api/ingest/buckets", b); r.Code != tc.want {
				t.Fatalf("status=%d want %d", r.Code, tc.want)
			}
		})
	}
	var writes int
	mustOK(t, h.db.QueryRow(`SELECT (SELECT COUNT(*) FROM devices WHERE device_id='mac')
		+ (SELECT COUNT(*) FROM agent_minutes) + (SELECT COUNT(*) FROM traffic_aggregated)`).Scan(&writes))
	if writes != 0 {
		t.Fatal("invalid batch changed hub state")
	}
}

func TestCollidingMinutesAndRulesAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	now := time.Now().UTC().Truncate(24 * time.Hour)
	start := now.UnixMilli() - minuteMS
	a, b, c := syncTestBucket(start, 80), syncTestBucket(start, 20), syncTestBucket(start, 20)
	a.AgentBucketStart = start - minuteMS
	a.RuleGroup, b.RuleGroup, c.RuleGroup = "A", "A", "B"
	for i := 0; i < 2; i++ {
		db, err := storage.OpenHub(path, "hub")
		mustOK(t, err)
		h := newTestServiceOnDB(db)
		h.deviceID, h.hubMode = "hub", true
		post := func(rows ...replication.Bucket) {
			payload := syncTestBatch(t, h, "mac", rows...)
			ack := readSyncResponse[replication.Ack](t, syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", payload))
			if !ack.Confirms(payload) {
				t.Fatal("missing confirmation")
			}
		}
		if i == 0 {
			post(a, b)
			mustOK(t, storage.BackfillSummary(db, now.UnixMilli()))
			post(c)
		}
		// 重试的偏移跨过 UTC 午夜，旧累计值晚到，另一个规则仍在同一落点。
		stale := a
		stale.Upload, stale.Download, stale.Count = 1, 2, 1
		for _, row := range []*replication.Bucket{&a, &b, &c} {
			row.BucketStart += minuteMS
			row.BucketEnd += minuteMS
		}
		post(c, b, a, stale, c)
		mustOK(t, storage.BackfillSummary(db, now.UnixMilli()))
		var rows, origins, upload, download, samples, daily, ruleA int
		mustOK(t, db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT agent_minute_id), SUM(upload), SUM(download), SUM(count)
			FROM traffic_aggregated WHERE bucket_start=?`, start).Scan(&rows, &origins, &upload, &download, &samples))
		mustOK(t, db.QueryRow(`SELECT SUM(upload) FROM traffic_summary WHERE dimension='total'`).Scan(&daily))
		mustOK(t, db.QueryRow(`SELECT SUM(upload) FROM traffic_summary WHERE dimension='rule' AND label='A'`).Scan(&ruleA))
		mustOK(t, db.Close())
		if rows != 3 || origins != 2 || upload != 120 || download != 240 || samples != 6 || daily != 120 || ruleA != 100 {
			t.Fatalf("round %d: rows=%d origins=%d up=%d down=%d count=%d daily=%d A=%d", i, rows, origins, upload, download, samples, daily, ruleA)
		}
	}
}

func TestAgentClearWithPendingAckAndOfflineRestart(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(24 * time.Hour)
	start := now.Add(-2 * time.Minute)
	h := newSyncTestService(t, "hub", true, start)
	path := filepath.Join(t.TempDir(), "agent.db")
	open := func() *service {
		app, err := newApplication(config{ListenAddr: "127.0.0.1:0", DeviceID: "mac", UploadURL: "http://127.0.0.1:1"}, path)
		mustOK(t, err)
		mustOK(t, app.listener.Close())
		app.cancel()
		app.svc.now = func() time.Time { return start }
		return app.svc
	}
	a := open()
	sample := func(n int64) {
		mustOK(t, a.processConnections(ctx, &connectionsResponse{UploadTotal: n,
			Connections: []connection{testConnection("c", []string{"P"}, n, 0)}}))
	}
	sample(100)
	// Hub 已提交首批。确认到达前清除本机数据，同一连接又上传了 20 字节。
	a.uploadClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		h.routes().ServeHTTP(rec, r)
		if r.Method == http.MethodPost {
			readSyncResponse[map[string]bool](t, syncTestRequest(t, a.routes(), "DELETE", "/api/traffic/logs", nil))
			sample(120)
			mustOK(t, a.flushAggregateBuffer())
		}
		return rec.Result(), nil
	})}
	mustOK(t, a.syncOnce(ctx))
	a.uploadClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}
	start = start.Add(time.Minute)
	sample(125)
	if a.syncOnce(ctx) == nil {
		t.Fatal("expected network error")
	}
	mustOK(t, a.db.Close())
	a = open()
	defer a.db.Close()
	h.now = a.now
	connectSyncTestAgent(t, a, h.routes())
	mustOK(t, a.syncOnce(ctx))
	mustOK(t, a.syncOnce(ctx))
	cursor, err := a.loadUploadCursor(ctx)
	mustOK(t, err)
	if cursor != 3 {
		t.Fatalf("unexpected cursor %d", cursor)
	}
	for svc, want := range map[*service]int{a: 25, h: 125} {
		mustOK(t, storage.BackfillSummary(svc.db, now.UnixMilli()))
		var up, daily int
		mustOK(t, svc.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&up))
		mustOK(t, svc.db.QueryRow("SELECT SUM(upload) FROM traffic_summary WHERE dimension='total'").Scan(&daily))
		if up != want || daily != want {
			t.Fatalf("%s: up=%d daily=%d want=%d", svc.deviceID, up, daily, want)
		}
	}
}
