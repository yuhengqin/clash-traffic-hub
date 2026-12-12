package monitor

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestDecodeConnectionsStream(t *testing.T) {
	const first = `{"id":"a","upload":12,"download":20,"metadata":{"host":"a.example"},"chains":["A","B"]}`
	const second = `{"id":"b","upload":0,"download":0}`
	const prefix = `{"extra":{"nested":[1,2]},"connections":[` + first + ","
	const suffix = `],"downloadTotal":20,"uploadTotal":9223372036854775807}`
	payload, err := decodeConnections(iotest.OneByteReader(strings.NewReader(prefix + second + suffix)))
	mustOK(t, err)
	if payload.UploadTotal != 1<<63-1 || payload.DownloadTotal != 20 || len(payload.Connections) != 2 {
		t.Fatalf("unexpected snapshot: %+v", payload)
	}
	a, b := payload.Connections[0], payload.Connections[1]
	if a.ID != "a" || a.Metadata.Host != "a.example" || !slices.Equal(a.Chains, []string{"A", "B"}) ||
		b.ID != "b" || b.Metadata.Host != "" || b.Chains != nil || b.Upload != 0 || b.Download != 0 {
		t.Fatalf("connection fields leaked across rows: %+v, %+v", a, b)
	}

	for _, bad := range []string{
		prefix + first + suffix,
		prefix + `{"id":"b","download":0}` + suffix,
		prefix + `{"id":"b","upload":0,"download":null}` + suffix,
		prefix + `{"upload":0,"download":0}` + suffix,
		prefix + "null" + suffix,
		prefix + second,
		prefix + second + strings.TrimSuffix(suffix, "}"),
		prefix + second + suffix + " true",
		`{"connections":{},"uploadTotal":12,"downloadTotal":20}`,
	} {
		if got, err := decodeConnections(strings.NewReader(bad)); err == nil || got != nil {
			t.Fatalf("accepted incomplete or invalid snapshot: %s", bad)
		}
	}
}

func TestConnectionTurnoverAndCounterReset(t *testing.T) {
	s := newSyncTestService(t, "agent", false, time.Unix(1_800_000_000, 0))
	process := func(total int64, id string, bytes int64) {
		t.Helper()
		mustOK(t, s.processConnections(context.Background(), &connectionsResponse{
			UploadTotal: total, Connections: []connection{testConnection(id, []string{"node"}, bytes, 0)},
		}))
		if len(s.lastConnections) != 1 || s.lastConnections[id].Upload != bytes {
			t.Fatalf("unexpected baseline: %+v", s.lastConnections)
		}
	}
	process(100, "a", 10)
	process(110, "b", 5)
	process(120, "a", 12)
	process(130, "a", 15)
	process(40, "a", 18)
	if len(s.aggregateBuffer) != 1 {
		t.Fatal(len(s.aggregateBuffer))
	}
	for _, entry := range s.aggregateBuffer {
		if entry.Upload != 10+5+12+3+18 || entry.Count != 5 {
			t.Fatalf("wrong delta after turnover: %+v", entry)
		}
	}
}

func TestAggregateChainNormalization(t *testing.T) {
	s := newTestService(t)
	original := []string{"node", " ", " group "}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{
		{Chains: original, Upload: 1},
		{Chains: []string{"node", "group"}, Upload: 2},
		{Chains: []string{"node,group"}, Upload: 4},
		{Chains: []string{" "}, Upload: 8},
		{Upload: 16},
	}, minuteMS))
	if !slices.Equal(original, []string{"node", " ", " group "}) {
		t.Fatalf("mutated chains: %q", original)
	}
	want := map[string]int64{`["node","group"]`: 3, `["node,group"]`: 4, `["DIRECT"]`: 24}
	for _, entry := range s.aggregateBuffer {
		if want[entry.Chains] != entry.Upload {
			t.Fatalf("wrong chain aggregate: %+v", entry)
		}
		delete(want, entry.Chains)
	}
	if len(want) != 0 {
		t.Fatalf("missing chains: %v", want)
	}
}

func TestPartialFlushRollbackAndRetry(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 10, 0, 0, time.UTC)
	s := newSyncTestService(t, "agent", false, now)
	s.uploadURL = "http://hub.example"
	start := now.UnixMilli()
	s.observed = map[int64]bool{start - 2*minuteMS: true, start: true}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "b", Upload: 10}, {Host: "a", Upload: 20}}, start-minuteMS))
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "b", Upload: 40}}, start))
	_, err := s.db.Exec(`CREATE TRIGGER fail_idle BEFORE INSERT ON idle_uploads BEGIN SELECT RAISE(ABORT,'idle failure'); END`)
	mustOK(t, err)
	if err := s.flushCompletedAggregateBuckets(start); err == nil || !strings.Contains(err.Error(), "idle failure") {
		t.Fatalf("expected idle failure, got %v", err)
	}
	if len(s.aggregateBuffer) != 3 || len(s.observed) != 2 || s.syncVer != 0 {
		t.Fatal("failed flush changed in-memory state")
	}
	for _, table := range []string{"minutes", "rollups", "device_rollups", "labels", "paths", "observations", "idle_uploads"} {
		var n int
		mustOK(t, s.db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n))
		if n != 0 {
			t.Fatalf("partial commit in %s", table)
		}
	}
	_, err = s.db.Exec("DROP TRIGGER fail_idle")
	mustOK(t, err)
	mustOK(t, s.flushCompletedAggregateBuckets(start))
	if len(s.aggregateBuffer) != 1 || len(s.observed) != 1 || !s.observed[start] || s.syncVer != 3 {
		t.Fatal("retry lost current minute or did not commit completed minutes")
	}
	mustOK(t, s.flushAggregateBuffer())
	if len(s.aggregateBuffer) != 0 || len(s.observed) != 0 || s.syncVer != 5 {
		t.Fatal("full flush left pending data or wrong sync version")
	}
	var minutes, upload, pending, rollups, mask, versions int
	mustOK(t, s.db.QueryRow(`SELECT COUNT(*),SUM(upload),SUM(needs_ack),
		(SELECT SUM(upload) FROM rollups), (SELECT mask FROM observations),
		(SELECT COUNT(*) FROM (SELECT sync_ver FROM minutes UNION SELECT sync_ver FROM idle_uploads))
		FROM minutes`).Scan(&minutes, &upload, &pending, &rollups, &mask, &versions))
	if minutes != 3 || upload != 70 || pending != 3 || rollups != 140 || mask != 0b111<<8 || versions != 5 {
		t.Fatalf("minutes=%d upload=%d pending=%d rollups=%d mask=%b versions=%d", minutes, upload, pending, rollups, mask, versions)
	}
}
