package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutoSwitchSettingsRoundTrip(t *testing.T) {
	svc := newTestService(t)

	want := autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 512 * 1024 * 1024,
		CooldownSeconds:         900,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
			{GroupName: "🐟 漏网之鱼", TargetProxy: "DIRECT", Enabled: false},
		},
	}

	if err := saveAutoSwitchSettings(svc.db, want); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	got, err := loadAutoSwitchSettings(svc.db)
	if err != nil {
		t.Fatalf("loadAutoSwitchSettings: %v", err)
	}

	if got.Enabled != want.Enabled {
		t.Fatalf("expected enabled %v, got %v", want.Enabled, got.Enabled)
	}
	if got.ThresholdBytesPerMinute != want.ThresholdBytesPerMinute {
		t.Fatalf("expected threshold %d, got %d", want.ThresholdBytesPerMinute, got.ThresholdBytesPerMinute)
	}
	if got.CooldownSeconds != want.CooldownSeconds {
		t.Fatalf("expected cooldown %d, got %d", want.CooldownSeconds, got.CooldownSeconds)
	}
	if len(got.GroupTargets) != len(want.GroupTargets) {
		t.Fatalf("expected %d group targets, got %d", len(want.GroupTargets), len(got.GroupTargets))
	}
	for index, target := range want.GroupTargets {
		if got.GroupTargets[index] != target {
			t.Fatalf("unexpected group target at %d: got %+v want %+v", index, got.GroupTargets[index], target)
		}
	}
}

func TestLoadAutoSwitchSettingsDefaults(t *testing.T) {
	svc := newTestService(t)

	got, err := loadAutoSwitchSettings(svc.db)
	if err != nil {
		t.Fatalf("loadAutoSwitchSettings: %v", err)
	}

	if got.Enabled {
		t.Fatalf("expected auto switch to default disabled")
	}
	if got.ThresholdBytesPerMinute != 0 {
		t.Fatalf("expected zero threshold by default, got %d", got.ThresholdBytesPerMinute)
	}
	if got.CooldownSeconds != 0 {
		t.Fatalf("expected zero cooldown by default, got %d", got.CooldownSeconds)
	}
	if got.RestoreEnabled {
		t.Fatalf("expected auto restore to default disabled")
	}
	if got.RestoreQuietMinutes != 0 {
		t.Fatalf("expected zero restore quiet minutes by default, got %d", got.RestoreQuietMinutes)
	}
	if len(got.GroupTargets) != 0 {
		t.Fatalf("expected no group targets by default, got %d", len(got.GroupTargets))
	}
}

func TestAutoRestoreSettingsRoundTrip(t *testing.T) {
	svc := newTestService(t)

	want := autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 512 * 1024 * 1024,
		CooldownSeconds:         900,
		RestoreEnabled:          true,
		RestoreQuietMinutes:     15,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
		},
	}

	if err := saveAutoSwitchSettings(svc.db, want); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	got, err := loadAutoSwitchSettings(svc.db)
	if err != nil {
		t.Fatalf("loadAutoSwitchSettings: %v", err)
	}

	if got.RestoreEnabled != want.RestoreEnabled {
		t.Fatalf("expected restore enabled %v, got %v", want.RestoreEnabled, got.RestoreEnabled)
	}
	if got.RestoreQuietMinutes != want.RestoreQuietMinutes {
		t.Fatalf("expected restore quiet minutes %d, got %d", want.RestoreQuietMinutes, got.RestoreQuietMinutes)
	}
}

func TestRestoreSessionPersistenceRoundTrip(t *testing.T) {
	svc := newTestService(t)

	session := autoRestoreSession{
		GroupName:          "🌍 国外媒体",
		OriginalProxy:      "🚩 PROXY",
		CurrentProxy:       "🇸🇬 Singapore",
		LastTriggeredAt:    1_700_000_000_000,
		LastTriggeredHost:  "video.example",
		LastTriggeredBytes: 536_870_912,
	}

	if err := upsertAutoRestoreSession(svc.db, session); err != nil {
		t.Fatalf("upsertAutoRestoreSession insert: %v", err)
	}

	got, err := listAutoRestoreSessions(svc.db)
	if err != nil {
		t.Fatalf("listAutoRestoreSessions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 restore session, got %d", len(got))
	}
	if got[0] != session {
		t.Fatalf("unexpected restore session: got %+v want %+v", got[0], session)
	}

	session.CurrentProxy = "🇯🇵 Japan"
	session.LastTriggeredAt = 1_700_000_060_000
	session.LastTriggeredHost = "download.example"
	session.LastTriggeredBytes = 900_000_000
	if err := upsertAutoRestoreSession(svc.db, session); err != nil {
		t.Fatalf("upsertAutoRestoreSession update: %v", err)
	}

	got, err = listAutoRestoreSessions(svc.db)
	if err != nil {
		t.Fatalf("listAutoRestoreSessions after update: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 restore session after update, got %d", len(got))
	}
	if got[0] != session {
		t.Fatalf("unexpected updated restore session: got %+v want %+v", got[0], session)
	}

	if err := deleteAutoRestoreSession(svc.db, session.GroupName); err != nil {
		t.Fatalf("deleteAutoRestoreSession: %v", err)
	}

	got, err = listAutoRestoreSessions(svc.db)
	if err != nil {
		t.Fatalf("listAutoRestoreSessions after delete: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no restore sessions after delete, got %d", len(got))
	}
}

func TestRestoreSessionReloadAfterDatabaseReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "traffic.db")
	db, err := openDatabase(dbPath)
	if err != nil {
		t.Fatalf("openDatabase initial: %v", err)
	}

	session := autoRestoreSession{
		GroupName:          "🌍 国外媒体",
		OriginalProxy:      "🚩 PROXY",
		CurrentProxy:       "🇸🇬 Singapore",
		LastTriggeredAt:    1_700_000_000_000,
		LastTriggeredHost:  "video.example",
		LastTriggeredBytes: 536_870_912,
	}
	if err := upsertAutoRestoreSession(db, session); err != nil {
		t.Fatalf("upsertAutoRestoreSession: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close initial db: %v", err)
	}

	reopened, err := openDatabase(dbPath)
	if err != nil {
		t.Fatalf("openDatabase reopen: %v", err)
	}
	defer reopened.Close()

	got, err := listAutoRestoreSessions(reopened)
	if err != nil {
		t.Fatalf("listAutoRestoreSessions reopened: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 restore session after reopen, got %d", len(got))
	}
	if got[0] != session {
		t.Fatalf("unexpected reopened restore session: got %+v want %+v", got[0], session)
	}
}

func TestListAutoSwitchEventsNewestFirst(t *testing.T) {
	svc := newTestService(t)

	if err := insertAutoSwitchEvent(svc.db, autoSwitchEvent{
		TriggeredAt: 1000,
		Host:        "a.example",
		TotalBytes:  123,
		WindowStart: 0,
		WindowEnd:   60_000,
		Results: []autoSwitchExecutionResult{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Status: "switched"},
		},
	}); err != nil {
		t.Fatalf("insertAutoSwitchEvent first: %v", err)
	}

	if err := insertAutoSwitchEvent(svc.db, autoSwitchEvent{
		TriggeredAt: 2000,
		Host:        "b.example",
		TotalBytes:  456,
		WindowStart: 60_000,
		WindowEnd:   120_000,
		Results: []autoSwitchExecutionResult{
			{GroupName: "🐟 漏网之鱼", TargetProxy: "DIRECT", Status: "skipped"},
		},
		Error: "cooldown",
	}); err != nil {
		t.Fatalf("insertAutoSwitchEvent second: %v", err)
	}

	got, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 events, got %d", len(got))
	}
	if got[0].TriggeredAt != 2000 || got[0].Host != "b.example" {
		t.Fatalf("expected newest event first, got %+v", got[0])
	}
	if got[0].Error != "cooldown" {
		t.Fatalf("expected persisted error, got %q", got[0].Error)
	}
	if len(got[0].Results) != 1 || got[0].Results[0].GroupName != "🐟 漏网之鱼" {
		t.Fatalf("unexpected first event results: %+v", got[0].Results)
	}
	if got[1].TriggeredAt != 1000 || got[1].Host != "a.example" {
		t.Fatalf("expected oldest event second, got %+v", got[1])
	}
}

func TestListControllableProxyGroupsFiltersToSelectAndFallback(t *testing.T) {
	svc := newTestService(t)
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/proxies" {
				t.Fatalf("unexpected request path: %s", req.URL.Path)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer test-secret" {
				t.Fatalf("expected bearer token, got %q", got)
			}

			body := `{
				"proxies": {
					"🌍 国外媒体": {"type":"Selector","all":["⏬ 大流量节点","🚩 PROXY"],"now":"🚩 PROXY"},
					"⏬ 大流量节点": {"type":"Fallback","all":["🇯🇵 Japan","🇸🇬 Singapore"],"now":"🇯🇵 Japan"},
					"♻️ 自动选择": {"type":"URLTest","all":["🇯🇵 Japan","🇸🇬 Singapore"],"now":"🇸🇬 Singapore"},
					"DIRECT": {"type":"Direct","all":[],"now":"DIRECT"}
				}
			}`

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	got, err := svc.listControllableProxyGroups(context.Background(), mihomoSettings{
		URL:    "http://127.0.0.1:9090",
		Secret: "test-secret",
	})
	if err != nil {
		t.Fatalf("listControllableProxyGroups: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 controllable groups, got %d", len(got))
	}
	if got[0].Name != "⏬ 大流量节点" || got[0].Type != "fallback" {
		t.Fatalf("unexpected first group: %+v", got[0])
	}
	if got[1].Name != "🌍 国外媒体" || got[1].Type != "select" {
		t.Fatalf("unexpected second group: %+v", got[1])
	}
	if got[1].Now != "🚩 PROXY" {
		t.Fatalf("expected current selection to be preserved, got %+v", got[1])
	}
	if len(got[1].All) != 2 || got[1].All[0] != "⏬ 大流量节点" {
		t.Fatalf("unexpected candidates: %+v", got[1].All)
	}
}

func TestSwitchProxyGroupRejectsTargetOutsideCandidates(t *testing.T) {
	svc := newTestService(t)

	err := svc.switchProxyGroup(context.Background(), mihomoSettings{URL: "http://127.0.0.1:9090"}, controllableProxyGroup{
		Name: "🌍 国外媒体",
		Type: "select",
		Now:  "🚩 PROXY",
		All:  []string{"⏬ 大流量节点", "🚩 PROXY"},
	}, "🇺🇸 USA")
	if err == nil {
		t.Fatalf("expected invalid target to be rejected")
	}
	if !strings.Contains(err.Error(), "target proxy") {
		t.Fatalf("expected target validation error, got %v", err)
	}
}

func TestSwitchProxyGroupSendsSelectionRequest(t *testing.T) {
	svc := newTestService(t)
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPut {
				t.Fatalf("expected PUT request, got %s", req.Method)
			}
			if req.URL.Path != "/proxies/🌍 国外媒体" {
				t.Fatalf("unexpected request path: %s", req.URL.Path)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer test-secret" {
				t.Fatalf("expected bearer token, got %q", got)
			}

			var payload map[string]string
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			if payload["name"] != "🇸🇬 Singapore" {
				t.Fatalf("expected target proxy to be posted, got %+v", payload)
			}

			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	err := svc.switchProxyGroup(context.Background(), mihomoSettings{
		URL:    "http://127.0.0.1:9090",
		Secret: "test-secret",
	}, controllableProxyGroup{
		Name: "🌍 国外媒体",
		Type: "select",
		Now:  "🚩 PROXY",
		All:  []string{"⏬ 大流量节点", "🇸🇬 Singapore"},
	}, "🇸🇬 Singapore")
	if err != nil {
		t.Fatalf("switchProxyGroup: %v", err)
	}
}

func TestProcessConnectionsAutoSwitchTriggersOncePerMinute(t *testing.T) {
	svc := newTestService(t)

	if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 300,
		CooldownSeconds:         600,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090", Secret: "test-secret"})
	currentTime := time.Date(2026, 4, 27, 12, 0, 10, 0, time.Local)
	svc.now = func() time.Time { return currentTime }

	var putCount int
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/proxies":
				body := `{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":"🚩 PROXY"}}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
				putCount++
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, nil
			}
		}),
	}

	first := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   100,
			Download: 100,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}
	second := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   250,
			Download: 150,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}
	third := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   300,
			Download: 200,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}

	if err := svc.processConnections(context.Background(), first); err != nil {
		t.Fatalf("processConnections first: %v", err)
	}
	if err := svc.processConnections(context.Background(), second); err != nil {
		t.Fatalf("processConnections second: %v", err)
	}
	if err := svc.processConnections(context.Background(), third); err != nil {
		t.Fatalf("processConnections third: %v", err)
	}

	if putCount != 1 {
		t.Fatalf("expected exactly 1 switch request, got %d", putCount)
	}
	if got := svc.hostMinuteWindows["video.example\x00🌍 国外媒体"]; got == nil || got.TotalBytes != 500 {
		t.Fatalf("expected minute window total 500, got %+v", got)
	}

	events, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 auto switch event, got %d", len(events))
	}
	if events[0].Host != "video.example" || events[0].TotalBytes != 400 {
		t.Fatalf("unexpected event payload: %+v", events[0])
	}
	if len(events[0].Results) != 1 || events[0].Results[0].Status != "switched" {
		t.Fatalf("unexpected event results: %+v", events[0].Results)
	}
}

func TestAutoSwitchOnlySwitchesTriggeredEnabledGroup(t *testing.T) {
	svc := newTestService(t)

	if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 300,
		CooldownSeconds:         0,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
			{GroupName: "🐟 漏网之鱼", TargetProxy: "DIRECT", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
	currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
	svc.now = func() time.Time { return currentTime }

	switches := make([]string, 0, 2)
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/proxies":
				body := `{"proxies":{
					"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":"🚩 PROXY"},
					"🐟 漏网之鱼":{"type":"Selector","all":["DIRECT","🚩 PROXY"],"now":"🚩 PROXY"}
				}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			case req.Method == http.MethodPut:
				switches = append(switches, req.URL.Path)
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, nil
			}
		}),
	}

	first := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   100,
			Download: 100,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}
	second := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   250,
			Download: 150,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}

	if err := svc.processConnections(context.Background(), first); err != nil {
		t.Fatalf("processConnections first: %v", err)
	}
	if err := svc.processConnections(context.Background(), second); err != nil {
		t.Fatalf("processConnections second: %v", err)
	}

	if len(switches) != 1 {
		t.Fatalf("expected exactly 1 switch request, got %d (%v)", len(switches), switches)
	}
	if switches[0] != "/proxies/🌍 国外媒体" {
		t.Fatalf("expected only triggered group to switch, got %v", switches)
	}

	events, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 auto switch event, got %d", len(events))
	}
	if len(events[0].Results) != 1 || events[0].Results[0].GroupName != "🌍 国外媒体" {
		t.Fatalf("expected event to contain only triggered group result, got %+v", events[0].Results)
	}
}

func TestAutoSwitchMatchesEnabledGroupWithinChains(t *testing.T) {
	svc := newTestService(t)

	if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 300,
		CooldownSeconds:         0,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🇺🇸 USA", TargetProxy: "z vps |美国 VPS-jbirgl3y", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
	currentTime := time.Date(2026, 4, 30, 2, 49, 10, 0, time.Local)
	svc.now = func() time.Time { return currentTime }

	var switches []string
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/proxies":
				body := `{"proxies":{
					"🇺🇸 USA":{"type":"Selector","all":["z vps |美国 VPS-jbirgl3y","speedVPS |美国 VPS_Speed-nvji7ppb"],"now":"speedVPS |美国 VPS_Speed-nvji7ppb"}
				}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			case req.Method == http.MethodPut:
				switches = append(switches, req.URL.Path)
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, nil
			}
		}),
	}

	first := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   100,
			Download: 100,
			Chains:   []string{"speedVPS |美国 VPS_Speed-nvji7ppb", "🇺🇸 USA", "🤖 人工智能"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "edgedl.me.gvt1.com", DestinationIP: "34.104.35.123", Process: "chrome"},
		}},
	}
	second := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   250,
			Download: 150,
			Chains:   []string{"speedVPS |美国 VPS_Speed-nvji7ppb", "🇺🇸 USA", "🤖 人工智能"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "edgedl.me.gvt1.com", DestinationIP: "34.104.35.123", Process: "chrome"},
		}},
	}

	if err := svc.processConnections(context.Background(), first); err != nil {
		t.Fatalf("processConnections first: %v", err)
	}
	if err := svc.processConnections(context.Background(), second); err != nil {
		t.Fatalf("processConnections second: %v", err)
	}

	if len(switches) != 1 || switches[0] != "/proxies/🇺🇸 USA" {
		t.Fatalf("expected switch for enabled group inside chains, got %v", switches)
	}

	events, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 auto switch event, got %d", len(events))
	}
	if len(events[0].Results) != 1 || events[0].Results[0].GroupName != "🇺🇸 USA" {
		t.Fatalf("unexpected event results: %+v", events[0].Results)
	}
}

func TestAutoSwitchIgnoresTrafficForGroupsNotEnabledInSettings(t *testing.T) {
	svc := newTestService(t)

	if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 300,
		CooldownSeconds:         0,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: false},
			{GroupName: "🐟 漏网之鱼", TargetProxy: "DIRECT", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
	currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
	svc.now = func() time.Time { return currentTime }

	var putCount int
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/proxies":
				body := `{"proxies":{
					"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":"🚩 PROXY"},
					"🐟 漏网之鱼":{"type":"Selector","all":["DIRECT","🚩 PROXY"],"now":"🚩 PROXY"}
				}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			case req.Method == http.MethodPut:
				putCount++
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, nil
			}
		}),
	}

	first := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   100,
			Download: 100,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}
	second := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   250,
			Download: 150,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}

	if err := svc.processConnections(context.Background(), first); err != nil {
		t.Fatalf("processConnections first: %v", err)
	}
	if err := svc.processConnections(context.Background(), second); err != nil {
		t.Fatalf("processConnections second: %v", err)
	}

	if putCount != 0 {
		t.Fatalf("expected no switch request for disabled triggered group, got %d", putCount)
	}

	events, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected no auto switch events, got %+v", events)
	}
}

func TestAutoSwitchCooldownSkipsNextMinuteTrigger(t *testing.T) {
	svc := newTestService(t)

	if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
		Enabled:                 true,
		ThresholdBytesPerMinute: 300,
		CooldownSeconds:         600,
		GroupTargets: []autoSwitchGroupTarget{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("saveAutoSwitchSettings: %v", err)
	}

	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
	currentTime := time.Date(2026, 4, 27, 12, 0, 10, 0, time.Local)
	svc.now = func() time.Time { return currentTime }

	var putCount int
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/proxies":
				body := `{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":"🚩 PROXY"}}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
				putCount++
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, nil
			}
		}),
	}

	firstMinute := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-1",
			Upload:   200,
			Download: 200,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
		}},
	}
	secondMinute := &connectionsResponse{
		Connections: []connection{{
			ID:       "conn-2",
			Upload:   500,
			Download: 0,
			Chains:   []string{"🌍 国外媒体"},
			Metadata: struct {
				SourceIP      string "json:\"sourceIP\""
				Host          string "json:\"host\""
				DestinationIP string "json:\"destinationIP\""
				Process       string "json:\"process\""
			}{SourceIP: "192.168.1.3", Host: "download.example", DestinationIP: "8.8.8.8", Process: "wget"},
		}},
	}

	if err := svc.processConnections(context.Background(), firstMinute); err != nil {
		t.Fatalf("processConnections firstMinute: %v", err)
	}

	currentTime = currentTime.Add(time.Minute)
	if err := svc.processConnections(context.Background(), secondMinute); err != nil {
		t.Fatalf("processConnections secondMinute: %v", err)
	}

	if putCount != 1 {
		t.Fatalf("expected cooldown to keep switch count at 1, got %d", putCount)
	}

	events, err := listAutoSwitchEvents(svc.db, 10)
	if err != nil {
		t.Fatalf("listAutoSwitchEvents: %v", err)
	}
	if len(events) != 2 || len(events[0].Results) != 1 || events[0].Results[0].Message != "cooldown" || events[0].Results[0].Status != "skipped" {
		t.Fatalf("expected one action and an explicit cooldown skip, got %+v", events)
	}
}

func TestAutoSwitchCreatesRestoreSession(t *testing.T) {
	t.Run("successful switch creates restore session", func(t *testing.T) {
		svc := newTestService(t)

		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     15,
			GroupTargets: []autoSwitchGroupTarget{
				{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
			},
		}); err != nil {
			t.Fatalf("saveAutoSwitchSettings: %v", err)
		}

		svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
		currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
		svc.now = func() time.Time { return currentTime }

		currentProxy := "🚩 PROXY"
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":%q}}}`, currentProxy)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					currentProxy = "🇸🇬 Singapore"
					return &http.Response{
						StatusCode: http.StatusNoContent,
						Body:       io.NopCloser(strings.NewReader("")),
						Header:     make(http.Header),
					}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}),
		}

		first := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   100,
				Download: 100,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		second := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   250,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}

		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), second); err != nil {
			t.Fatalf("processConnections second: %v", err)
		}

		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 1 {
			t.Fatalf("expected 1 restore session, got %d", len(sessions))
		}
		if sessions[0].GroupName != "🌍 国外媒体" || sessions[0].OriginalProxy != "🚩 PROXY" {
			t.Fatalf("unexpected restore session identity: %+v", sessions[0])
		}
		if sessions[0].CurrentProxy != "🇸🇬 Singapore" {
			t.Fatalf("expected current proxy to track switched target, got %+v", sessions[0])
		}
		if sessions[0].LastTriggeredAt != currentTime.UnixMilli() {
			t.Fatalf("expected trigger timestamp %d, got %d", currentTime.UnixMilli(), sessions[0].LastTriggeredAt)
		}
		if sessions[0].LastTriggeredHost != "video.example" || sessions[0].LastTriggeredBytes != 400 {
			t.Fatalf("unexpected trigger metadata: %+v", sessions[0])
		}
	})

	t.Run("recursive switch follows enabled nested groups", func(t *testing.T) {
		svc := newTestService(t)

		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     15,
			GroupTargets: []autoSwitchGroupTarget{
				{GroupName: "🌍 国外媒体", TargetProxy: "⏬ 大流量套餐", Enabled: true},
				{GroupName: "⏬ 大流量套餐", TargetProxy: "🇸🇬 Singapore", Enabled: true},
			},
		}); err != nil {
			t.Fatalf("saveAutoSwitchSettings: %v", err)
		}

		svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
		currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
		svc.now = func() time.Time { return currentTime }

		currentProxy := map[string]string{
			"🌍 国外媒体":  "🚩 PROXY",
			"⏬ 大流量套餐": "🇯🇵 Japan",
		}
		switches := make([]string, 0, 2)
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{
						"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","⏬ 大流量套餐"],"now":%q},
						"⏬ 大流量套餐":{"type":"Selector","all":["🇯🇵 Japan","🇸🇬 Singapore"],"now":%q}
					}}`, currentProxy["🌍 国外媒体"], currentProxy["⏬ 大流量套餐"])
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					currentProxy["🌍 国外媒体"] = "⏬ 大流量套餐"
					switches = append(switches, "🌍 国外媒体->⏬ 大流量套餐")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/⏬ 大流量套餐":
					currentProxy["⏬ 大流量套餐"] = "🇸🇬 Singapore"
					switches = append(switches, "⏬ 大流量套餐->🇸🇬 Singapore")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}),
		}

		first := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   100,
				Download: 100,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		second := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   250,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}

		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), second); err != nil {
			t.Fatalf("processConnections second: %v", err)
		}

		if len(switches) != 2 {
			t.Fatalf("expected two recursive switches, got %v", switches)
		}
		if switches[0] != "🌍 国外媒体->⏬ 大流量套餐" || switches[1] != "⏬ 大流量套餐->🇸🇬 Singapore" {
			t.Fatalf("unexpected recursive switch chain: %v", switches)
		}

		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 2 {
			t.Fatalf("expected restore sessions for both switched groups, got %+v", sessions)
		}
		if sessions[0].GroupName != "⏬ 大流量套餐" || sessions[0].OriginalProxy != "🇯🇵 Japan" || sessions[0].CurrentProxy != "🇸🇬 Singapore" {
			t.Fatalf("unexpected nested restore session: %+v", sessions[0])
		}
		if sessions[1].GroupName != "🌍 国外媒体" || sessions[1].OriginalProxy != "🚩 PROXY" || sessions[1].CurrentProxy != "⏬ 大流量套餐" {
			t.Fatalf("unexpected root restore session: %+v", sessions[1])
		}

		events, err := listAutoSwitchEvents(svc.db, 10)
		if err != nil {
			t.Fatalf("listAutoSwitchEvents: %v", err)
		}
		if len(events) != 1 || len(events[0].Results) != 2 {
			t.Fatalf("expected one event with full recursive chain, got %+v", events)
		}
	})

	t.Run("recursive switch stops at non enabled group target", func(t *testing.T) {
		svc := newTestService(t)

		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     15,
			GroupTargets: []autoSwitchGroupTarget{
				{GroupName: "🌍 国外媒体", TargetProxy: "⏬ 大流量套餐", Enabled: true},
			},
		}); err != nil {
			t.Fatalf("saveAutoSwitchSettings: %v", err)
		}

		svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
		currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
		svc.now = func() time.Time { return currentTime }

		var switches []string
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := `{"proxies":{
						"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","⏬ 大流量套餐"],"now":"🚩 PROXY"},
						"⏬ 大流量套餐":{"type":"Selector","all":["🇯🇵 Japan","🇸🇬 Singapore"],"now":"🇯🇵 Japan"}
					}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					switches = append(switches, "🌍 国外媒体->⏬ 大流量套餐")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/⏬ 大流量套餐":
					switches = append(switches, "⏬ 大流量套餐->🇸🇬 Singapore")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}),
		}

		first := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   100,
				Download: 100,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		second := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   250,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}

		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), second); err != nil {
			t.Fatalf("processConnections second: %v", err)
		}

		if len(switches) != 1 || switches[0] != "🌍 国外媒体->⏬ 大流量套餐" {
			t.Fatalf("expected recursion to stop at non enabled group, got %v", switches)
		}

		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 1 || sessions[0].GroupName != "🌍 国外媒体" || sessions[0].CurrentProxy != "⏬ 大流量套餐" {
			t.Fatalf("expected only root restore session when recursion stops, got %+v", sessions)
		}
	})

	t.Run("recursive switch detects cycles", func(t *testing.T) {
		svc := newTestService(t)

		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     15,
			GroupTargets: []autoSwitchGroupTarget{
				{GroupName: "🌍 国外媒体", TargetProxy: "⏬ 大流量套餐", Enabled: true},
				{GroupName: "⏬ 大流量套餐", TargetProxy: "🌍 国外媒体", Enabled: true},
			},
		}); err != nil {
			t.Fatalf("saveAutoSwitchSettings: %v", err)
		}

		svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
		currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
		svc.now = func() time.Time { return currentTime }

		switches := make([]string, 0, 2)
		currentProxy := map[string]string{
			"🌍 国外媒体":  "🚩 PROXY",
			"⏬ 大流量套餐": "🇯🇵 Japan",
		}
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{
						"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","⏬ 大流量套餐"],"now":%q},
						"⏬ 大流量套餐":{"type":"Selector","all":["🇯🇵 Japan","🌍 国外媒体"],"now":%q}
					}}`, currentProxy["🌍 国外媒体"], currentProxy["⏬ 大流量套餐"])
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					currentProxy["🌍 国外媒体"] = "⏬ 大流量套餐"
					switches = append(switches, "🌍 国外媒体->⏬ 大流量套餐")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/⏬ 大流量套餐":
					currentProxy["⏬ 大流量套餐"] = "🌍 国外媒体"
					switches = append(switches, "⏬ 大流量套餐->🌍 国外媒体")
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}),
		}

		first := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   100,
				Download: 100,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		second := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   250,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}

		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), second); err != nil {
			t.Fatalf("processConnections second: %v", err)
		}

		if len(switches) != 2 {
			t.Fatalf("expected cycle test to stop after two concrete switches, got %v", switches)
		}

		events, err := listAutoSwitchEvents(svc.db, 10)
		if err != nil {
			t.Fatalf("listAutoSwitchEvents: %v", err)
		}
		if len(events) != 1 || len(events[0].Results) != 3 {
			t.Fatalf("expected cycle event to record two switches plus cycle error, got %+v", events)
		}
		last := events[0].Results[2]
		if last.Status != "error" || last.Message != "cyclic auto switch target chain" {
			t.Fatalf("expected cycle detection result, got %+v", last)
		}
	})

	t.Run("skipped or failed switch does not create restore session", func(t *testing.T) {
		cases := []struct {
			name       string
			currentNow string
			putStatus  int
		}{
			{name: "skipped", currentNow: "🇸🇬 Singapore", putStatus: http.StatusNoContent},
			{name: "failed", currentNow: "🚩 PROXY", putStatus: http.StatusInternalServerError},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc := newTestService(t)

				if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
					Enabled:                 true,
					ThresholdBytesPerMinute: 300,
					CooldownSeconds:         0,
					RestoreEnabled:          true,
					RestoreQuietMinutes:     15,
					GroupTargets: []autoSwitchGroupTarget{
						{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
					},
				}); err != nil {
					t.Fatalf("saveAutoSwitchSettings: %v", err)
				}

				svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
				currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
				svc.now = func() time.Time { return currentTime }

				svc.client = &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						switch {
						case req.Method == http.MethodGet && req.URL.Path == "/proxies":
							body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":%q}}}`, tc.currentNow)
							return &http.Response{
								StatusCode: http.StatusOK,
								Body:       io.NopCloser(strings.NewReader(body)),
								Header:     make(http.Header),
							}, nil
						case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
							return &http.Response{
								StatusCode: tc.putStatus,
								Body:       io.NopCloser(strings.NewReader("")),
								Header:     make(http.Header),
							}, nil
						default:
							t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
							return nil, nil
						}
					}),
				}

				first := &connectionsResponse{
					Connections: []connection{{
						ID:       "conn-1",
						Upload:   100,
						Download: 100,
						Chains:   []string{"🌍 国外媒体"},
						Metadata: struct {
							SourceIP      string "json:\"sourceIP\""
							Host          string "json:\"host\""
							DestinationIP string "json:\"destinationIP\""
							Process       string "json:\"process\""
						}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
					}},
				}
				second := &connectionsResponse{
					Connections: []connection{{
						ID:       "conn-1",
						Upload:   250,
						Download: 150,
						Chains:   []string{"🌍 国外媒体"},
						Metadata: struct {
							SourceIP      string "json:\"sourceIP\""
							Host          string "json:\"host\""
							DestinationIP string "json:\"destinationIP\""
							Process       string "json:\"process\""
						}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
					}},
				}

				if err := svc.processConnections(context.Background(), first); err != nil {
					t.Fatalf("processConnections first: %v", err)
				}
				if err := svc.processConnections(context.Background(), second); err != nil && tc.name != "failed" {
					t.Fatalf("processConnections second: %v", err)
				}

				sessions, err := listAutoRestoreSessions(svc.db)
				if err != nil {
					t.Fatalf("listAutoRestoreSessions: %v", err)
				}
				if len(sessions) != 0 {
					t.Fatalf("expected no restore sessions for %s path, got %+v", tc.name, sessions)
				}
			})
		}
	})

	t.Run("repeated trigger updates timing without losing original proxy", func(t *testing.T) {
		svc := newTestService(t)

		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     15,
			GroupTargets: []autoSwitchGroupTarget{
				{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Enabled: true},
			},
		}); err != nil {
			t.Fatalf("saveAutoSwitchSettings: %v", err)
		}

		svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
		currentTime := time.Date(2026, 4, 28, 12, 0, 10, 0, time.Local)
		svc.now = func() time.Time { return currentTime }

		currentProxy := "🚩 PROXY"
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore"],"now":%q}}}`, currentProxy)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					currentProxy = "🇸🇬 Singapore"
					return &http.Response{
						StatusCode: http.StatusNoContent,
						Body:       io.NopCloser(strings.NewReader("")),
						Header:     make(http.Header),
					}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}),
		}

		firstMinute := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   100,
				Download: 100,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		firstMinuteTrigger := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-1",
				Upload:   250,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.2", Host: "video.example", DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
		secondMinuteTrigger := &connectionsResponse{
			Connections: []connection{{
				ID:       "conn-2",
				Upload:   350,
				Download: 150,
				Chains:   []string{"🌍 国外媒体"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{SourceIP: "192.168.1.3", Host: "download.example", DestinationIP: "8.8.8.8", Process: "wget"},
			}},
		}

		if err := svc.processConnections(context.Background(), firstMinute); err != nil {
			t.Fatalf("processConnections firstMinute: %v", err)
		}
		if err := svc.processConnections(context.Background(), firstMinuteTrigger); err != nil {
			t.Fatalf("processConnections firstMinuteTrigger: %v", err)
		}

		currentTime = currentTime.Add(time.Minute)
		if err := svc.processConnections(context.Background(), secondMinuteTrigger); err != nil {
			t.Fatalf("processConnections secondMinuteTrigger: %v", err)
		}

		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 1 {
			t.Fatalf("expected 1 restore session after repeated triggers, got %d", len(sessions))
		}
		if sessions[0].OriginalProxy != "🚩 PROXY" {
			t.Fatalf("expected original proxy to be preserved, got %+v", sessions[0])
		}
		if sessions[0].CurrentProxy != "🇸🇬 Singapore" {
			t.Fatalf("expected current proxy to remain target, got %+v", sessions[0])
		}
		if sessions[0].LastTriggeredAt != currentTime.UnixMilli() {
			t.Fatalf("expected timestamp to refresh to %d, got %d", currentTime.UnixMilli(), sessions[0].LastTriggeredAt)
		}
		if sessions[0].LastTriggeredHost != "download.example" || sessions[0].LastTriggeredBytes != 500 {
			t.Fatalf("expected repeated trigger metadata to refresh, got %+v", sessions[0])
		}
	})
}

func TestExecuteAutoSwitchRespectsContextCancellation(t *testing.T) {
	svc := newTestService(t)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer ts.Close()

	svc.setMihomoSettings(mihomoSettings{URL: ts.URL})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	target := autoSwitchGroupTarget{GroupName: "G", TargetProxy: "P", Enabled: true}
	_, err := svc.executeAutoSwitch(ctx, autoSwitchSettings{Enabled: true, GroupTargets: []autoSwitchGroupTarget{target}}, target, time.Now().UnixMilli(), "example.com", 100)
	if err == nil {
		t.Fatal("expected context cancellation error from blocked auto switch request")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
