package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

func TestCollectorAndControlLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	prev := now.UnixMilli() - minuteMS
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("ManualAndRetrigger", func(t *testing.T) {
		a := newSyncTestService(t, "sample", false, now)
		a.setMihomoSettings(mihomoSettings{URL: "http://mock.example"})
		settings := autoSwitchSettings{Enabled: true, ThresholdBytesPerMinute: 10, RestoreEnabled: true, RestoreQuietMinutes: 3, GroupTargets: []autoSwitchGroupTarget{{GroupName: "G", TargetProxy: "B", Enabled: true}}}
		must(saveAutoSwitchSettings(a.db, settings))
		current := "A"
		a.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			if r.Method == "GET" {
				fmt.Fprintf(rec, "{\"proxies\":{\"G\":{\"type\":\"Selector\",\"all\":[\"A\",\"B\",\"C\"],\"now\":%q}}}", current)
			} else if r.Method == "PUT" {
				var target struct{ Name string }
				must(json.NewDecoder(r.Body).Decode(&target))
				current = target.Name
				rec.WriteHeader(204)
			} else {
				t.Fatal("unexpected")
			}
			return rec.Result(), nil
		})}
		for _, n := range []int{0, 1, 4} {
			at := now.Add(time.Duration(n) * time.Minute)
			a.now = func() time.Time { return at }
			if n == 1 {
				current = "C"
			}

			sample := &connectionsResponse{UploadTotal: 100}
			if n < 4 {
				sample.Connections = []connection{testConnection(fmt.Sprint(n), []string{"G"}, 15, 0)}
			}
			must(a.processConnections(ctx, sample))
			if (n < 4 && current != "B") || (n == 4 && current != "C") {
				t.Fatalf("minute %d selected %s", n, current)
			}
		}
	})
	t.Run("NoMihomoFlush", func(t *testing.T) {
		for _, hub := range []bool{false, true} {
			a := newSyncTestService(t, "sample", hub, now)
			a.setMihomoSettings(mihomoSettings{URL: "http://mock.example"})
			a.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, errors.New("unavailable") })}
			must(a.addToAggregateBuffer([]trafficLog{{Host: "one.example", Upload: 10}}, now.Add(-20*time.Minute).UnixMilli()))
			a.collectOnce(ctx)
			var stored int
			must(a.db.QueryRow("select count(*) from traffic_aggregated").Scan(&stored))
			if len(a.aggregateBuffer) > 0 || stored != 1 || a.lastSummaryBuild.IsZero() {
				t.Fatalf("hub mode=%v: persisted=%d", hub, stored)
			}
		}
	})
	t.Run("SettingsChangeInFlight", func(t *testing.T) {
		a := newSyncTestService(t, "sample", false, now)
		a.setMihomoSettings(mihomoSettings{URL: "http://old.example"})
		a.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			id, up := "new", int64(5000)
			if r.URL.Host == "old.example" {
				id, up = "old", 5
				must(a.updateMihomoSettings(mihomoSettings{URL: "http://new.example"}))
			}
			must(json.NewEncoder(w).Encode(connectionsResponse{UploadTotal: up, Connections: []connection{testConnection(id, []string{"P"}, up, 0)}}))
			return w.Result(), nil
		})}
		a.collectOnce(ctx)
		a.collectOnce(ctx)
		rows, err := a.queryAggregate("device", prev, now.UnixMilli(), false)
		must(err)
		if len(rows) != 0 || !a.collectorBaselineReady {
			t.Fatalf("stale sample changed baseline: %+v", rows)
		}
	})
	t.Run("AutoTargets", func(t *testing.T) {
		a := newSyncTestService(t, "sample", false, now)
		s := autoSwitchSettings{Enabled: true, ThresholdBytesPerMinute: 100, GroupTargets: []autoSwitchGroupTarget{{GroupName: "sample", TargetProxy: "A", Enabled: true}}}
		must(saveAutoSwitchSettings(a.db, s))
		s.GroupTargets = []autoSwitchGroupTarget{}
		s.ThresholdBytesPerMinute = 200
		rec := syncTestRequest(t, a.routes(), "PUT", "/api/auto-switch/settings", s)
		got, err := loadAutoSwitchSettings(a.db)
		must(err)
		if rec.Code != 400 || len(got.GroupTargets) != 1 {
			t.Fatalf("status=%d saved targets=%d", rec.Code, len(got.GroupTargets))
		}
		if autoRestoreEligible(now.UnixMilli(), now.UnixMilli()-5000, 1) {
			t.Fatal("five seconds of silence crossed a minute boundary")
		}
	})
	t.Run("ProxySource", func(t *testing.T) {
		h := newSyncTestService(t, "center", true, now)
		start := now.UnixMilli()/summaryBucketSize*summaryBucketSize - summaryBucketSize
		a, b := syncTestBucket(start, 10), syncTestBucket(start, 20)
		a.Outbound = "P1"
		b.Outbound = "P2"
		must(h.ingestBuckets(ctx, replication.Batch{DeviceID: "sample", Buckets: []replication.Bucket{a, b}}, now.UnixMilli()))
		det, err := h.queryProxyStats("sourceIP", a.SourceIP, a.Host, start, start+summaryBucketSize-1)
		must(err)
		sum, err := h.querySummaryProxyStats("sourceIP", a.SourceIP, a.Host, start, start+summaryBucketSize-1)
		must(err)
		if len(sum) != 2 || len(det) != 2 || sum[0] != det[0] || sum[1] != det[1] {
			t.Fatalf("detail=%+v summary=%+v", det, sum)
		}
		must(storage.BackfillSummary(h.db, now.UnixMilli()))
		_, err = h.db.Exec("DELETE FROM traffic_aggregated")
		must(err)
		if _, err = h.querySummaryProxyStats("sourceIP", a.SourceIP, a.Host, start, start+summaryBucketSize-1); err == nil {
			t.Fatal("archived day has no source-to-outbound mapping")
		}
	})
}

func TestDashboardSettingsAreAtomic(t *testing.T) {
	s := newSyncTestService(t, "hub", true, time.Now())
	old := mihomoSettings{URL: "http://old.example"}
	mustOK(t, s.updateMihomoSettings(old))
	mustOK(t, upsertAutoRestoreSession(s.db, autoRestoreSession{GroupName: "G", OriginalProxy: "A", CurrentProxy: "B"}))
	handler := s.routes()
	put := func(controller mihomoSettings, want int) {
		t.Helper()
		result := syncTestRequest(t, handler, "PUT", "/api/settings", map[string]any{
			"mihomo": controller, "domainGroupingEnabled": false, "filterDirectTraffic": true, "retentionDays": 60,
		})
		if result.Code != want {
			t.Fatalf("status=%d expected %d %s", result.Code, want, result.Body.String())
		}
	}
	_, err := s.db.Exec(`CREATE TRIGGER fail_update BEFORE INSERT ON app_settings WHEN NEW.key='aggregate_retention_days'
    BEGIN SELECT RAISE(ABORT,'test failure'); END;`)
	mustOK(t, err)
	put(mihomoSettings{URL: "invalid"}, 400)
	put(mihomoSettings{}, 500)
	stored, err := loadMihomoSettings(s.db)
	mustOK(t, err)
	sessions, err := listAutoRestoreSessions(s.db)
	mustOK(t, err)
	if stored != old || s.currentMihomoSettings() != old || !s.currentDomainGroupingEnabled() || s.currentFilterDirectTraffic() ||
		!loadDomainGroupingEnabled(s.db) || loadFilterDirectTraffic(s.db) || len(sessions) != 1 || s.currentRetentionDays() != defaultRetentionDays {
		t.Fatal("failed request partially modified settings")
	}
	_, err = s.db.Exec("DROP TRIGGER fail_update")
	mustOK(t, err)
	put(mihomoSettings{}, 200)
	sessions, err = listAutoRestoreSessions(s.db)
	mustOK(t, err)
	if len(sessions) != 0 || s.currentMihomoSettings().URL != "" || s.currentRetentionDays() != 60 || !s.currentFilterDirectTraffic() || s.currentDomainGroupingEnabled() {
		t.Fatal("receiver-only Hub settings not applied")
	}
	s.hubMode = false
	put(mihomoSettings{}, 400)
}

func TestInvalidSnapshotsKeepLastValidConnectionBaseline(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Minute)
	sample := func(up int) string {
		return fmt.Sprintf(`{"uploadTotal":%d,"downloadTotal":0,"connections":[{"id":"long","upload":%d,"download":0,"chains":["G"],"metadata":{"host":"test.example"}}]}`, up, up)
	}
	for _, bad := range []string{
		`{}`, `null`, `{"uploadTotal":1120,"downloadTotal":0}`,
		`{"uploadTotal":1120,"downloadTotal":0,"connections":null}`,
		`{"uploadTotal":null,"downloadTotal":0,"connections":[]}`,
		`{"uploadTotal":1120,"downloadTotal":0,"connections":[{"id":"long","download":0}]}`,
		`{"uploadTotal":1120,"downloadTotal":0,"connections":[{"id":"long","upload":-1,"download":0}]}`,
		`{"uploadTotal":1120,"downloadTotal":0,"connections":[null]}`,
		sample(1100) + " {}",
	} {
		t.Run(bad, func(t *testing.T) {
			a := newSyncTestService(t, "mac", false, now)
			a.setMihomoSettings(mihomoSettings{URL: "http://mock.example"})
			mustOK(t, saveAutoSwitchSettings(a.db, autoSwitchSettings{Enabled: true, ThresholdBytesPerMinute: 50, GroupTargets: []autoSwitchGroupTarget{{GroupName: "G", Enabled: true, TargetProxy: "B"}}}))
			var body string
			a.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/connections" {
					t.Fatalf("unexpected control request %s", r.URL.Path)
				}
				rec := httptest.NewRecorder()
				fmt.Fprint(rec, body)
				return rec.Result(), nil
			})}
			collect := func(value string) { body = value; a.collectOnce(ctx) }
			collect(bad)
			if a.collectorBaselineReady {
				t.Fatal("invalid first sample established a baseline")
			}
			collect(sample(1120))
			collect(bad)
			if a.lastConnections["long"].Upload != 1120 || a.lastUploadTotal != 1120 {
				t.Fatal("lost valid baseline")
			}
			collect(sample(1130))
			mustOK(t, a.flushAggregateBuffer())
			var total int
			mustOK(t, a.db.QueryRow("SELECT SUM(upload) FROM traffic_aggregated").Scan(&total))
			events, err := listAutoSwitchEvents(a.db, 10)
			mustOK(t, err)
			if total != 10 || len(events) != 0 {
				t.Fatalf("upload=%d events=%d", total, len(events))
			}
			collect(`{"uploadTotal":1130,"downloadTotal":0,"connections":[]}`)
			if len(a.lastConnections) != 0 {
				t.Fatal("valid empty snapshot did not retire connection")
			}
		})
	}
}
