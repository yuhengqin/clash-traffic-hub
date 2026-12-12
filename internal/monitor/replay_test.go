package monitor

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func samplePolicy() autoSwitchSettings {
	return autoSwitchSettings{Enabled: true, ObserveOnly: true, Process: "curl", HostSuffix: "example.org",
		ThresholdBytesPerMinute: 100, SustainedMinutes: 2, CooldownSeconds: 90,
		GroupTargets: []autoSwitchGroupTarget{{GroupName: "G", TargetProxy: "B", Enabled: true}, {GroupName: "H", TargetProxy: "C", Enabled: true}}}
}

func TestSwitchReplayUsesOnlyLocalCompleteMinutes(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 30, 0, time.UTC)
	end := now.Truncate(time.Minute).UnixMilli()
	s := newSyncTestService(t, "local", true, now)
	s.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %v", r.URL)
		return nil, nil
	})}
	cfg := samplePolicy()
	for _, age := range []int64{6, 4, 3, 2, 1, 0} {
		at := end - age*minuteMS
		mustOK(t, s.addToAggregateBuffer([]trafficLog{
			{Host: "a.example.org", Chains: []string{"node", "G", "H"}, Process: "curl", Download: 70},
			{Host: "b.example.org", Chains: []string{"G"}, Process: "curl", Upload: 101},
			{Host: "notexample.org", Chains: []string{"G"}, Process: "curl", Upload: 800},
			{Host: "a.example.org", Chains: []string{"G"}, Process: "other", Upload: 900},
		}, at))
	}
	mustOK(t, s.flushAggregateBuffer())
	for _, age := range []int64{6, 4, 3, 2, 1, 0} {
		mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "a.example.org", Chains: []string{"G"}, Process: "curl", Download: 50}}, end-age*minuteMS))
	}
	b := syncTestBucket(end-minuteMS, 9000)
	b.Chains = `["G"]`
	b.Host = "a.example.org"
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "remote", b), end))
	for i := 0; i < 2; i++ {
		result := readSyncResponse[switchReplay](t, syncTestRequest(t, s.routes(), "POST", "/api/auto-switch/replay", map[string]any{"settings": cfg, "days": 1}))
		if result.Eligible != 2 || result.Suppressed != 1 || result.Total != 240 || result.Observed != 5 || len(result.Recent) != 2 || result.Recent[0].Group != "G" || result.Recent[0].At != end-3*minuteMS {
			t.Fatal(result)
		}
		mustOK(t, s.flushAggregateBuffer())
	}
	if len(s.hostMinuteWindows) != 0 || s.lastObservedAt != 0 {
		t.Fatal("replay changed live state")
	}
	events, err := listAutoSwitchEvents(s.db, 5)
	mustOK(t, err)
	if len(events) != 0 {
		t.Fatal(events)
	}
	mustOK(t, s.expireTraffic(end))
	replay, err := s.replay(context.Background(), end-30*summaryBucketSize, end, cfg)
	mustOK(t, err)
	if replay.Expired != 23*1440 {
		t.Fatalf("expired %d", replay.Expired)
	}
	for _, days := range []int{0, -1, 31} {
		if rec := syncTestRequest(t, s.routes(), "POST", "/api/auto-switch/replay", map[string]any{"settings": cfg, "days": days}); rec.Code != 400 {
			t.Fatal(rec.Code)
		}
	}
	if rec := dashboardRequest(s.routes(), "POST", "/api/auto-switch/replay", true, ""); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
}

func TestObserveOnlyAndSwitchReservation(t *testing.T) {
	now := time.Now().Truncate(time.Minute).UnixMilli()
	s := newTestService(t)
	cfg := samplePolicy()
	cfg.RestoreEnabled = true
	cfg.RestoreQuietMinutes = 1
	mustOK(t, saveAutoSwitchSettings(s.db, cfg))
	mustOK(t, upsertAutoRestoreSession(s.db, autoRestoreSession{GroupName: "G", LastTriggeredAt: now - 2*minuteMS}))
	calls := 0
	s.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { calls++; return nil, errors.New("offline") })}
	s.mihomoSettings.URL = "http://mock.invalid"
	logs := []trafficLog{
		{Host: "z.example.org", Process: "curl", Chains: []string{"G"}, Upload: 120},
		{Host: "a.example.org", Process: "curl", Chains: []string{"G"}, Upload: 110},
		{Host: "a.example.org", Process: "curl", Chains: []string{"G"}, Upload: 20},
	}
	ctx := context.Background()
	for i := int64(0); i < 3; i++ {
		mustOK(t, s.evaluateAutoSwitch(ctx, logs, now+i*minuteMS))
		mustOK(t, s.evaluateAutoRestore(ctx, now+i*minuteMS))
	}
	events, err := listAutoSwitchEvents(s.db, 10)
	mustOK(t, err)
	if len(events) != 2 || events[0].Results[0].Message != "cooldown" || events[1].Results[0].Status != "observed" || events[1].Host != "a.example.org" || events[1].TotalBytes != 130 || calls != 0 || s.lastAutoSwitchAt != 0 {
		t.Fatalf("events %+v calls %d", events, calls)
	}
	cfg.ObserveOnly = false
	cfg.SustainedMinutes = 1
	mustOK(t, saveAutoSwitchSettings(s.db, cfg))
	_, err = s.db.Exec(`CREATE TRIGGER fail_intent BEFORE INSERT ON auto_switch_events BEGIN SELECT RAISE(ABORT,'unavailable'); END`)
	mustOK(t, err)
	if s.evaluateAutoSwitch(ctx, logs, now+3*minuteMS) == nil || calls != 0 {
		t.Fatal("controller used before durable reservation")
	}
	_, err = s.db.Exec("DROP TRIGGER fail_intent")
	mustOK(t, err)
	if s.evaluateAutoSwitch(ctx, logs, now+4*minuteMS) == nil || calls != 1 {
		t.Fatal(calls)
	}
	reopened := newTestServiceOnDB(s.db)
	reopened.client = s.client
	reopened.mihomoSettings = s.mihomoSettings
	mustOK(t, reopened.loadSwitchGuard())
	mustOK(t, reopened.evaluateAutoSwitch(ctx, logs, now+5*minuteMS))
	if reopened.lastAutoSwitchAt != now+4*minuteMS || calls != 1 {
		t.Fatal("restart defeated cooldown")
	}
}

func TestPauseOlderSwitchRuleAndRejectExplicitZero(t *testing.T) {
	s := newTestService(t)
	cfg := samplePolicy()
	cfg.ObserveOnly = false
	cfg.CooldownSeconds = 365*24*3600 + 60
	cfg.SustainedMinutes = 0
	cfg.GroupTargets[0].GroupName = " old "
	mustOK(t, saveAutoSwitchSettings(s.db, cfg))
	cfg.Enabled = false
	if r := syncTestRequest(t, s.routes(), "PUT", "/api/auto-switch/settings", cfg); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	saved, err := loadAutoSwitchSettings(s.db)
	mustOK(t, err)
	if saved.Enabled || saved.CooldownSeconds != cfg.CooldownSeconds || saved.GroupTargets[0] != cfg.GroupTargets[0] {
		t.Fatal(saved)
	}
	zero := map[string]any{"sustainedMinutes": 0, "enabled": true, "thresholdBytesPerMinute": 5, "groupTargets": samplePolicy().GroupTargets}
	if r := syncTestRequest(t, s.routes(), "POST", "/api/auto-switch/replay", map[string]any{"days": 1, "settings": zero}); r.Code != 400 {
		t.Fatal(r.Code)
	}
	if r := syncTestRequest(t, s.routes(), "PUT", "/api/auto-switch/settings", zero); r.Code != 400 {
		t.Fatal(r.Code)
	}
	events, err := listAutoSwitchEvents(s.db, 5)
	mustOK(t, err)
	if len(events) != 0 {
		t.Fatal(events)
	}
}
