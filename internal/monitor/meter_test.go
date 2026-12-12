package monitor

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
)

func TestMeterSeparatesMissingShortFlowsFromDirect(t *testing.T) {
	now := time.Date(2026, 9, 10, 1, 0, 0, 0, time.UTC)
	ctx := context.Background()
	hub := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "mac", false, now)
	a.filterDirectTraffic = true
	a.lastUploadTotal = 100
	a.lastDownloadTotal = 100
	connectSyncTestAgent(t, a, hub.routes())
	read := func(s *service) deviceMeter {
		t.Helper()
		url := fmt.Sprintf("/api/traffic/meter?device=mac&start=%d&end=%d", now.UnixMilli(), now.UnixMilli()+59999)
		res := readSyncResponse[meterResult](t, syncTestRequest(t, s.routes(), "GET", url, nil))
		if len(res.Devices) != 1 {
			t.Fatal(res)
		}
		return res.Devices[0]
	}
	mustOK(t, a.processConnections(ctx, &connectionsResponse{UploadTotal: 108, DownloadTotal: 500, Connections: []connection{
		testConnection("proxy", []string{"node"}, 20, 125),
		testConnection("direct", []string{"DIRECT"}, 5, 10),
		testConnection("missing", nil, 1, 10),
	}}))
	first := read(a)
	if first.Minutes != 1 || first.Expected != 1 || first.DirectDown != 10 || first.UnknownDown != 10 || first.FilteredDown != 20 ||
		first.ResidualUp != -18 || first.ResidualDown != 255 || first.LinkedUp != 26 {
		t.Fatalf("first: %+v", first)
	}
	mustOK(t, a.syncOnce(ctx))
	if got := read(hub); got != first {
		t.Fatalf("hub: %+v", got)
	}
	before, _, err := a.readUploadBatch(ctx, 0, 0)
	mustOK(t, err)
	before.HubID = a.remoteInstance
	// 短连接已关闭，控制器总量仍在增长。不能伪造主机归因或再加进套餐。
	mustOK(t, a.processConnections(ctx, &connectionsResponse{UploadTotal: 108, DownloadTotal: 600}))
	second := read(a)
	if second.Minutes != 1 || second.Samples != 2 || second.ResidualDown != 355 {
		t.Fatal(second)
	}
	mustOK(t, a.syncOnce(ctx))
	mustOK(t, a.sendUpload(ctx, a.uploaderClient(), before))
	for _, s := range []*service{a, hub} {
		if got := read(s); got != second {
			t.Fatalf("%s replayed %+v, want %+v", s.deviceID, got, second)
		}
		rows, err := s.queryAggregate(ctx, "host", now.UnixMilli(), now.UnixMilli(), true)
		mustOK(t, err)
		if len(rows) != 1 || rows[0].Total != 145 {
			t.Fatal(rows)
		}
	}
	mustOK(t, a.processConnections(ctx, &connectionsResponse{UploadTotal: 1, DownloadTotal: 2}))
	if m := read(a); m.Resets != 1 || m.ControllerUp != 8 || m.LinkedUp != 26 || m.Samples != 3 {
		t.Fatal(m)
	}
	rec := syncTestRequest(t, a.routes(), "DELETE", "/api/traffic/logs", nil)
	if rec.Code != 200 || read(a).Samples != 0 || len(a.meters) != 0 {
		t.Fatal("clear left meters")
	}
}
func TestMeterRollbackAndPlacement(t *testing.T) {
	now := time.Date(2026, 9, 10, 1, 0, 0, 0, time.UTC)
	ctx := context.Background()
	hub := newSyncTestService(t, "hub", true, now)
	orig := now.Add(-40 * 24 * time.Hour).UnixMilli()
	b := syncTestBucket(orig, 0)
	b.Count = 0
	b.ObservedOnly = true
	b.Meter = &replication.Meter{ControllerUp: 100, Samples: 1}
	batch := syncTestBatch(t, hub, "mac", b)
	mustOK(t, hub.expireTraffic(now.UnixMilli()))
	mustOK(t, hub.ingestBuckets(ctx, batch, now.UnixMilli()))
	batch.Buckets[0].BucketStart += minuteMS
	batch.Buckets[0].BucketEnd += minuteMS
	batch.Buckets[0].Meter.ControllerUp = 123
	batch.Buckets[0].Meter.Samples = 2
	mustOK(t, hub.ingestBuckets(ctx, batch, now.UnixMilli()))
	b.AgentBucketStart -= minuteMS
	mustOK(t, hub.ingestBuckets(ctx, syncTestBatch(t, hub, "mac", b), now.UnixMilli()))
	got, err := hub.meterRange(ctx, "", orig, orig)
	mustOK(t, err)
	if len(got.Devices) != 1 || got.Devices[0].Minutes != 1 || got.Devices[0].ControllerUp != 246 {
		t.Fatal(got)
	}
	var masks int
	mustOK(t, hub.db.QueryRow("SELECT count(*) FROM observations").Scan(&masks))
	if masks != 0 {
		t.Fatal("meter-only replay cannot prove a zero-traffic minute")
	}
	mustOK(t, hub.expireTraffic(now.Add(30*24*time.Hour).UnixMilli()))
	batch.Buckets[0].BucketStart = now.UnixMilli()
	batch.Buckets[0].BucketEnd = now.UnixMilli() + minuteMS
	n, err := hub.acceptBatch(ctx, batch, now.UnixMilli())
	mustOK(t, err)
	var count int
	mustOK(t, hub.db.QueryRow("SELECT count(*) FROM meter_minutes").Scan(&count))
	if count != 0 || n != 1 {
		t.Fatalf("%d meters %d expired", count, n)
	}

	a := newSyncTestService(t, "mac", false, now)
	a.uploadURL = "http://hub.invalid"
	mustOK(t, a.processConnections(ctx, &connectionsResponse{UploadTotal: 3, Connections: []connection{testConnection("c", []string{"N"}, 1, 0)}}))
	_, err = a.db.Exec(`CREATE TRIGGER fail_meter BEFORE INSERT ON meter_minutes BEGIN SELECT RAISE(ABORT,'failed'); END`)
	mustOK(t, err)
	if a.flushAggregateBuffer() == nil || len(a.meters) != 1 || a.syncVer != 0 {
		t.Fatal("failed meter persisted")
	}
	mustOK(t, a.db.QueryRow("SELECT count(*) FROM minutes").Scan(&count))
	if count != 0 {
		t.Fatal("partial commit")
	}
	_, err = a.db.Exec("DROP TRIGGER fail_meter")
	mustOK(t, err)
	mustOK(t, a.flushAggregateBuffer())
	mustOK(t, a.expireTraffic(now.Add(90*24*time.Hour).UnixMilli()))
	batch, _, err = a.readUploadBatch(ctx, 0, 0)
	mustOK(t, err)
	if len(batch.Buckets) != 2 || batch.Buckets[1].Meter.ControllerUp != 3 {
		t.Fatal(batch)
	}
}
func TestMeterValidationAndCapability(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	b := syncTestBucket(now.UnixMilli(), 0)
	b.ObservedOnly = true
	b.Count = 0
	for _, m := range []replication.Meter{{}, {Samples: 1, LinkedUp: -1}, {Samples: 1, DirectUp: 1}, {Samples: 2, Gaps: 3}, {Samples: 1, FilteredUp: 2}} {
		b.Meter = &m
		res := syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", syncTestBatch(t, h, "mac", b))
		if res.Code != 400 {
			t.Fatalf("accepted %+v", m)
		}
	}
	a := newSyncTestService(t, "mac", false, now)
	connectSyncTestAgent(t, a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("sent to unsupported hub")
		}
		writeJSON(w, 200, replication.HubTime{ProtocolVersion: replication.ProtocolVersion, HubID: "old", ServerTimeMS: now.UnixMilli()})
	}))
	if a.syncOnce(context.Background()) == nil {
		t.Fatal("missing capability accepted")
	}
}

func TestRejectMeterOverflowBeforeAdvancing(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Minute)
	a := newSyncTestService(t, "a", false, now)
	a.filterDirectTraffic = true
	sample := func(up int64) error {
		return a.processConnections(ctx, &connectionsResponse{UploadTotal: 5, Connections: []connection{testConnection("d", []string{"DIRECT"}, up, 0), testConnection("e", []string{"DIRECT"}, up, 0)}})
	}
	if sample(1<<62) == nil || a.lastUploadTotal != 0 || len(a.meters) != 0 || len(a.lastConnections) != 0 {
		t.Fatal("overflow advanced baseline")
	}
	mustOK(t, sample(replication.MaxMinuteBytes/2))
	for i := 0; i < 2; i++ {
		if sample(replication.MaxMinuteBytes/2+1) == nil || a.lastConnections["d"].Upload != replication.MaxMinuteBytes/2 {
			t.Fatal("cumulative overflow advanced baseline")
		}
		mustOK(t, a.flushAggregateBuffer())
	}
}
func TestRejectContradictoryMeterSnapshots(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	h := newSyncTestService(t, "hub", true, now)
	b := syncTestBucket(now.UnixMilli(), 0)
	b.Count = 0
	b.ObservedOnly = true
	b.Meter = &replication.Meter{Samples: 1, LinkedUp: 10, DirectUp: 10}
	post := func(code int) {
		result := syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", syncTestBatch(t, h, "mac", b))
		if result.Code != code {
			t.Fatalf("expected %d got %d", code, result.Code)
		}
	}
	post(200)
	post(200)
	b.Meter = &replication.Meter{Samples: 1, LinkedUp: 10, UnknownUp: 10}
	post(400)
	b.Meter.Samples = 2
	post(400)
	b.Meter.DirectUp = 10
	b.Meter.LinkedUp = 20
	post(200)
	b.Meter = &replication.Meter{Samples: 1, LinkedUp: 10, DirectUp: 10}
	post(200)
}
