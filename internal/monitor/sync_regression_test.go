package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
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
	beat := replication.Batch{DeviceID: "mac", HeartbeatMS: 120000, Buckets: []replication.Bucket{syncTestBucket(first, 10)}}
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
	mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac"}, now.UnixMilli()))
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

func TestUpgradeV2ReplaysAlignedAndMergedMinutes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite3", path)
	mustOK(t, err)
	_, err = db.Exec(`PRAGMA user_version=2;
    CREATE TABLE agent_bucket_times(device_id TEXT,agent_bucket_start INTEGER,bucket_start INTEGER,PRIMARY KEY(device_id,agent_bucket_start));
    INSERT INTO agent_bucket_times VALUES('mac',60000,120000),('mac',120000,120000),('mac',180000,240000);
    CREATE TABLE traffic_aggregated (
        id INTEGER PRIMARY KEY, bucket_start INTEGER,bucket_end INTEGER,device_id TEXT,source_ip TEXT,
        host TEXT,destination_ip TEXT,process TEXT,outbound TEXT,chains TEXT,rule_group TEXT,
        upload INTEGER,download INTEGER,count INTEGER,sync_ver INTEGER,updated_at INTEGER
    );
    INSERT INTO traffic_aggregated VALUES
        (1,120000,180000,'mac','ip','a','','app','proxy','[]','match',10,0,1,0,1),
        (2,120000,180000,'mac','ip','b','','app','proxy','[]','match',20,0,1,0,2),
        (3,240000,300000,'mac','ip','b','','app','proxy','[]','match',30,0,1,0,3);`)
	mustOK(t, err)
	mustOK(t, db.Close())
	db, err = openDatabaseForDevice(path, "hub")
	mustOK(t, err)
	defer db.Close()
	h := newTestServiceOnDB(db)
	h.deviceID, h.hubMode = "hub", true
	var buckets []replication.Bucket
	for i, host := range []string{"a", "b", "b"} {
		tick := int64(i+1) * minuteMS
		buckets = append(buckets, replication.Bucket{BucketStart: tick, BucketEnd: tick + minuteMS, AgentBucketStart: tick, Host: host, SourceIP: "ip", Outbound: "proxy", Process: "app", RuleGroup: "match", Upload: int64(i+1) * 10, Count: 1})
	}
	mustOK(t, h.ingestBuckets(context.Background(), replication.Batch{DeviceID: "mac", Buckets: buckets}, time.Now().UnixMilli()))
	var count, total int
	mustOK(t, db.QueryRow("SELECT COUNT(*),SUM(upload) FROM traffic_aggregated").Scan(&count, &total))
	if count != 3 || total != 60 {
		t.Fatalf("%d rows, %d bytes", count, total)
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

func TestLegacyReplayKeepsMergedRuleAndTotal(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(24 * time.Hour)
	start := now.Add(-time.Hour).UnixMilli()
	a, b := syncTestBucket(start, 100), syncTestBucket(start, 10)
	a.AgentBucketStart, b.AgentBucketStart = start-minuteMS, start
	a.RuleGroup, b.RuleGroup = "A", "B"
	batch := replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{a, b}}
	path := filepath.Join(t.TempDir(), "hub.db")
	db, err := openDatabaseForDevice(path, "hub")
	mustOK(t, err)
	h := newTestServiceOnDB(db)
	h.hubMode, h.deviceID = true, "hub"
	// 旧版留下最后命中的 B 标签和 A、B 中的最大累计值。
	old := b
	old.Upload, old.Download = a.Upload, a.Download
	mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{old}}, now.UnixMilli()))
	_, err = db.Exec(`INSERT INTO agent_bucket_times(device_id,agent_bucket_start,bucket_start)
        VALUES('mac',?,?); ALTER TABLE agent_bucket_times DROP COLUMN legacy_merged; PRAGMA user_version=2;`, a.AgentBucketStart, start)
	mustOK(t, err)
	mustOK(t, db.Close())
	for i := 0; i < 2; i++ {
		db, err = openDatabaseForDevice(path, "hub")
		mustOK(t, err)
		h = newTestServiceOnDB(db)
		h.hubMode, h.deviceID = true, "hub"
		for j := 0; j < 2; j++ {
			mustOK(t, h.ingestBuckets(ctx, batch, now.UnixMilli()))
		}
		// 同一校时落点下，新主机首次分批上传，重启后合批重放。
		a.Host, b.Host = "new.example", "new.example"
		if i == 0 {
			for _, row := range []replication.Bucket{a, b} {
				mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{row}}, now.UnixMilli()))
			}
		} else {
			mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{a, b}}, now.UnixMilli()))
		}
		mustOK(t, storage.BackfillSummary(db, now.UnixMilli()))
		var n, upload, daily int
		var rule string
		mustOK(t, db.QueryRow("SELECT COUNT(*),SUM(upload),MIN(rule_group) FROM traffic_aggregated WHERE host=?", old.Host).Scan(&n, &upload, &rule))
		mustOK(t, db.QueryRow("SELECT SUM(upload) FROM traffic_summary WHERE dimension='total'").Scan(&daily))
		if n != 1 || upload != 100 || daily != 210 || rule != "B" {
			t.Fatalf("reopen %d: rows=%d upload=%d daily=%d rule=%s", i, n, upload, daily, rule)
		}
		mustOK(t, db.QueryRow("SELECT COUNT(*),SUM(upload) FROM traffic_aggregated WHERE host='new.example'").Scan(&n, &upload))
		if n != 2 || upload != 110 {
			t.Fatalf("new host replay: rows=%d upload=%d", n, upload)
		}
		mustOK(t, db.Close())
	}
	fresh := newSyncTestService(t, "hub", true, now)
	for i := 0; i < 2; i++ {
		mustOK(t, fresh.ingestBuckets(ctx, batch, now.UnixMilli()))
	}
	var total int
	mustOK(t, fresh.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&total))
	if total != 110 {
		t.Fatalf("fresh total=%d", total)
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
		mustOK(t, h.ingestBuckets(context.Background(), replication.Batch{DeviceID: device, More: true, Buckets: rows}, now.UnixMilli()))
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
	batch := replication.Batch{DeviceID: "mac", Buckets: []replication.Bucket{b}}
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

// 旧 v3 对合并分钟和同一落点的未偏移分钟都曾使用 agent_minute=0。
func TestReplayAfterIntermediateV3(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(24 * time.Hour)
	start := now.Add(-time.Hour).UnixMilli()
	row := func(offset int64, host, rule string, n int64) replication.Bucket {
		b := syncTestBucket(start, n)
		b.AgentBucketStart = start + offset*minuteMS
		b.Host, b.RuleGroup, b.Download = host, rule, 0
		return b
	}
	for _, tc := range []struct {
		name     string
		offset   int64
		newRows  []replication.Bucket
		existing bool
		want     int
	}{
		{"two rules", -1, []replication.Bucket{row(-1, "new", "A", 10), row(0, "new", "B", 100)}, true, 210},
		{"unshifted", -2, []replication.Bucket{row(0, "new", "C", 20)}, true, 120},
		{"new unshifted same rule", -2, []replication.Bucket{row(0, "old", "B", 20)}, false, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "v3.db")
			db, err := openDatabaseForDevice(path, "hub")
			mustOK(t, err)
			old := []replication.Bucket{row(tc.offset, "old", "A", 100), row(tc.offset+1, "old", "B", 10)}
			for _, b := range old {
				_, err = db.Exec("INSERT INTO agent_bucket_times(device_id,agent_bucket_start,bucket_start,legacy_merged) VALUES('mac',?,?,1)", b.AgentBucketStart, start)
				mustOK(t, err)
			}
			seed := []replication.Bucket{row(0, "old", "B", 100)}
			if tc.existing {
				seed = append(seed, tc.newRows...)
			}
			for _, b := range seed[1:] {
				_, err = db.Exec("INSERT OR IGNORE INTO agent_bucket_times(device_id,agent_bucket_start,bucket_start) VALUES('mac',?,?)", b.AgentBucketStart, start)
				mustOK(t, err)
			}
			for _, b := range seed {
				_, err = db.Exec(`INSERT INTO traffic_aggregated(device_id,bucket_start,bucket_end,source_ip,host,destination_ip,process,outbound,chains,rule_group,upload,download,count,agent_minute)
                    VALUES('mac',?,?,?,?,?,?,?,'[]',?,?,0,2,0)`, b.BucketStart, b.BucketEnd, b.SourceIP, b.Host, b.DestinationIP, b.Process, b.Outbound, b.RuleGroup, b.Upload)
				mustOK(t, err)
			}
			_, err = db.Exec("ALTER TABLE agent_bucket_times DROP COLUMN split_unshifted")
			mustOK(t, err)
			mustOK(t, db.Close())
			for i := 0; i < 2; i++ {
				db, err = openDatabaseForDevice(path, "hub")
				mustOK(t, err)
				h := newTestServiceOnDB(db)
				h.hubMode, h.deviceID = true, "hub"
				for j := 0; j < 3; j++ {
					for _, rows := range [][]replication.Bucket{tc.newRows, old} {
						mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac", Buckets: rows}, now.UnixMilli()))
					}
				}
				mustOK(t, storage.BackfillSummary(db, now.UnixMilli()))
				var n, total, daily int
				mustOK(t, db.QueryRow("SELECT COUNT(*),SUM(upload) FROM traffic_aggregated").Scan(&n, &total))
				mustOK(t, db.QueryRow("SELECT SUM(upload) FROM traffic_summary WHERE dimension='total'").Scan(&daily))
				mustOK(t, db.Close())
				if n != 1+len(tc.newRows) || total != tc.want || daily != tc.want {
					t.Fatalf("reopen %d: rows=%d total=%d daily=%d", i, n, total, daily)
				}
			}
		})
	}
}

func TestSummaryWorkerRetriesAfterSQLiteWriteConflict(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour)
	h := newSyncTestService(t, "hub", true, now)
	h.summaryWake = make(chan struct{}, 1)
	row := syncTestBucket(now.UnixMilli()-minuteMS, 15)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mustOK(t, h.ingestBuckets(ctx, replication.Batch{DeviceID: "mac", More: true, Buckets: []replication.Bucket{row}}, now.UnixMilli()))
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
