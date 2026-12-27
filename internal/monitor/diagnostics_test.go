package monitor

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
)

func TestDeviceDiagnosticsAcrossHeartbeatAndOfflineQueue(t *testing.T) {
	now := time.Date(2026, 6, 3, 2, 17, 10, 0, time.UTC)
	at := now.Truncate(time.Minute).UnixMilli()
	a := newSyncTestService(t, "mac", false, now)
	h := newSyncTestService(t, "hub", true, now)
	connectSyncTestAgent(t, a, h.routes())
	a.mihomoSettings = mihomoSettings{URL: "http://fixture.invalid", Secret: "fixture-secret"}
	a.lastSampleMS = at - 1000
	a.filterDirectTraffic = true
	a.samplingStatus = "active"
	a.captureFrom = at + minuteMS
	if d := a.healthSummary(context.Background(), nil); !d.Valid() || d.ResumeAt != at+minuteMS || d.Sampling != "waiting" {
		t.Fatal(d)
	}
	a.captureFrom = 0
	var logs []trafficLog
	for i := 0; i < 503; i++ {
		logs = append(logs, trafficLog{Host: fmt.Sprintf("h%d.test", i), Upload: 1})
	}
	mustOK(t, a.addToAggregateBuffer(logs, at-minuteMS))
	mustOK(t, a.flushAggregateBuffer())
	ctx := context.Background()
	read := func(s *service) diagnostics {
		r := syncTestRequest(t, s.routes(), "GET", "/api/diagnostics", nil)
		if strings.Contains(r.Body.String(), "fixture") || strings.Contains(r.Body.String(), "h0.test") {
			t.Fatal("private values in diagnostics")
		}
		return readSyncResponse[diagnostics](t, r)
	}
	if q := read(a).Devices[0].Health.Queued; q == nil || *q != 503 {
		t.Fatal(q)
	}
	_, max, err := a.readUploadBatch(ctx, 0, 0)
	mustOK(t, err)
	if u := a.healthSummary(ctx, &max); u.Queued == nil || *u.Queued != 3 || !u.Valid() {
		t.Fatal(u)
	}
	mustOK(t, a.syncOnce(ctx))
	d := read(h)
	if d.Protocol != replication.ProtocolVersion || len(d.Devices) != 2 || d.Devices[0].Health.Sampling != "unconfigured" {
		t.Fatal(d)
	}
	remote := d.Devices[1]
	if remote.DeviceID != "mac" || remote.Covered != 1 || remote.Pending || remote.Status != "online" || remote.LastUploadAt != now.UnixMilli() ||
		remote.Health == nil || remote.Health.Sampling != "active" || remote.Health.LastSample != at-1000 || !remote.Health.FilterDirect || remote.Health.DatabaseBytes == nil || *remote.Health.DatabaseBytes == 0 || remote.Health.Queued == nil || *remote.Health.Queued != 0 {
		t.Fatal(remote)
	}
	now = now.Add(time.Minute)
	h.now = func() time.Time { return now }
	a.now = h.now
	a.samplingStatus = "denied"
	mustOK(t, a.syncOnce(ctx))
	v := read(h).Devices[1]
	if v.Health.Sampling != "denied" || v.LastSeenAt != now.UnixMilli() || v.LastUploadAt != remote.LastUploadAt {
		t.Fatal(v)
	}
	h.now = func() time.Time { return now.Add(10 * time.Minute) }
	if read(h).Devices[1].Status != "offline" {
		t.Fatal("old report shown as live")
	}
	if r := dashboardRequest(h.routes(), "GET", "/api/diagnostics", true, ""); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := syncTestRequest(t, h.routes(), "POST", "/api/diagnostics", nil); r.Code != 405 {
		t.Fatal(r.Code)
	}
}
func TestDiagnosticsCheckStateAndPersistenceBoundary(t *testing.T) {
	now := time.Now().Truncate(time.Hour)
	h := newSyncTestService(t, "hub", true, now)
	b := syncTestBatch(t, h, "a", syncTestBucket(now.UnixMilli()-minuteMS, 10))
	b.Health = &replication.Health{Sampling: "denied", PollMS: 5000}
	b.More = true
	want := func(code int) {
		if r := syncTestRequest(t, h.routes(), "POST", "/api/ingest/buckets", b); r.Code != code {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	want(200)
	b.Health.Sampling = "other"
	want(400)
	b.Health.Sampling = "active"
	b.Health.Revision = "private-text"
	want(400)
	b.Health.Revision = ""
	n := int64(-1)
	b.Health.Queued = &n
	want(400)
	b.Health.Queued = nil
	b.HubID = "unrelated"
	want(409)
	d, err := h.diagnostics(context.Background())
	mustOK(t, err)
	if !d.Devices[1].Pending || d.Devices[1].Health.Sampling != "denied" {
		t.Fatal(d)
	}
	other := newTestServiceOnDB(h.db)
	other.deviceID, other.hubMode = "hub", true
	d, err = other.diagnostics(context.Background())
	mustOK(t, err)
	if !d.Devices[1].Pending || d.Devices[1].Health != nil {
		t.Fatal("recent state survived restart")
	}
}

func TestConfiguredLANAddress(t *testing.T) {
	addrs := []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.1.20")}, &net.IPNet{IP: net.ParseIP("fd00::20")}}
	for _, s := range []string{"", "host.local", "192.168.1.20", "fd00::20", "127.0.0.1", "203.0.113.8"} {
		if missingLANAddress(s, addrs) {
			t.Errorf("false warning for %s", s)
		}
	}
	if !missingLANAddress("192.168.1.21", addrs) || missingLANAddress("192.168.1.21", nil) {
		t.Fatal("address check")
	}
}
