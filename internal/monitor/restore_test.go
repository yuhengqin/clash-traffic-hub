package monitor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAutoRestore(t *testing.T) {
	newTriggerResponses := func(host string) (*connectionsResponse, *connectionsResponse) {
		return &connectionsResponse{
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
				}{SourceIP: "192.168.1.2", Host: host, DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}, &connectionsResponse{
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
				}{SourceIP: "192.168.1.2", Host: host, DestinationIP: "1.1.1.1", Process: "chrome"},
			}},
		}
	}

	t.Run("restore happens after quiet minutes with no new trigger", func(t *testing.T) {
		svc := newTestService(t)
		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     2,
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
		available := []string{"🚩 PROXY", "🇸🇬 Singapore"}
		restoreCount := 0
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["%s","%s"],"now":%q}}}`, available[0], available[1], currentProxy)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					payload, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("read put body: %v", err)
					}
					if strings.Contains(string(payload), "🚩 PROXY") {
						restoreCount++
						currentProxy = "🚩 PROXY"
					} else {
						currentProxy = "🇸🇬 Singapore"
					}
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

		first, trigger := newTriggerResponses("video.example")
		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), trigger); err != nil {
			t.Fatalf("processConnections trigger: %v", err)
		}

		currentTime = currentTime.Add(2 * time.Minute)
		if err := svc.processConnections(context.Background(), &connectionsResponse{}); err != nil {
			t.Fatalf("processConnections restore tick: %v", err)
		}

		if restoreCount != 1 {
			t.Fatalf("expected one restore switch, got %d", restoreCount)
		}
		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 0 {
			t.Fatalf("expected restore session cleanup after restore, got %+v", sessions)
		}

		events, err := listAutoSwitchEvents(svc.db, 10)
		if err != nil {
			t.Fatalf("listAutoSwitchEvents: %v", err)
		}
		if len(events) < 2 {
			t.Fatalf("expected trigger event plus restore event, got %d", len(events))
		}
		if len(events[0].Results) != 1 || events[0].Results[0].Status != "restored" {
			t.Fatalf("expected latest event to record restored status, got %+v", events[0])
		}
	})

	t.Run("new heavy traffic trigger resets quiet waiting", func(t *testing.T) {
		svc := newTestService(t)
		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     2,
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
		restoreCount := 0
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
					payload, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("read put body: %v", err)
					}
					if strings.Contains(string(payload), "🚩 PROXY") {
						restoreCount++
					}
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

		first, trigger := newTriggerResponses("video.example")
		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), trigger); err != nil {
			t.Fatalf("processConnections trigger: %v", err)
		}

		currentTime = currentTime.Add(time.Minute)
		nextMinute := &connectionsResponse{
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
		if err := svc.processConnections(context.Background(), nextMinute); err != nil {
			t.Fatalf("processConnections nextMinute: %v", err)
		}

		currentTime = currentTime.Add(time.Minute)
		if err := svc.processConnections(context.Background(), &connectionsResponse{}); err != nil {
			t.Fatalf("processConnections quiet tick: %v", err)
		}

		if restoreCount != 0 {
			t.Fatalf("expected quiet waiting to reset after new trigger, got %d restores", restoreCount)
		}
		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 1 {
			t.Fatalf("expected restore session to remain pending, got %+v", sessions)
		}
	})

	t.Run("manual proxy change cancels restore session", func(t *testing.T) {
		svc := newTestService(t)
		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     2,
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
		restorePutCount := 0
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["🚩 PROXY","🇸🇬 Singapore","🇯🇵 Japan"],"now":%q}}}`, currentProxy)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					payload, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("read put body: %v", err)
					}
					if strings.Contains(string(payload), "🚩 PROXY") {
						restorePutCount++
					} else {
						currentProxy = "🇸🇬 Singapore"
					}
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

		first, trigger := newTriggerResponses("video.example")
		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), trigger); err != nil {
			t.Fatalf("processConnections trigger: %v", err)
		}

		currentProxy = "🇯🇵 Japan"
		currentTime = currentTime.Add(2 * time.Minute)
		if err := svc.processConnections(context.Background(), &connectionsResponse{}); err != nil {
			t.Fatalf("processConnections restore tick: %v", err)
		}

		if restorePutCount != 0 {
			t.Fatalf("expected no restore call after manual change, got %d", restorePutCount)
		}
		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 0 {
			t.Fatalf("expected manual change to cancel restore session, got %+v", sessions)
		}

		events, err := listAutoSwitchEvents(svc.db, 10)
		if err != nil {
			t.Fatalf("listAutoSwitchEvents: %v", err)
		}
		if len(events) < 2 || len(events[0].Results) != 1 || events[0].Results[0].Status != "restore_skipped" {
			t.Fatalf("expected latest event to record restore_skipped, got %+v", events)
		}
	})

	t.Run("missing original proxy records restore error", func(t *testing.T) {
		svc := newTestService(t)
		if err := saveAutoSwitchSettings(svc.db, autoSwitchSettings{
			Enabled:                 true,
			ThresholdBytesPerMinute: 300,
			CooldownSeconds:         0,
			RestoreEnabled:          true,
			RestoreQuietMinutes:     2,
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
		allList := []string{"🚩 PROXY", "🇸🇬 Singapore"}
		restorePutCount := 0
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					body := fmt.Sprintf(`{"proxies":{"🌍 国外媒体":{"type":"Selector","all":["%s","%s"],"now":%q}}}`, allList[0], allList[1], currentProxy)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/🌍 国外媒体":
					payload, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("read put body: %v", err)
					}
					if strings.Contains(string(payload), "🚩 PROXY") {
						restorePutCount++
					} else {
						currentProxy = "🇸🇬 Singapore"
					}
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

		first, trigger := newTriggerResponses("video.example")
		if err := svc.processConnections(context.Background(), first); err != nil {
			t.Fatalf("processConnections first: %v", err)
		}
		if err := svc.processConnections(context.Background(), trigger); err != nil {
			t.Fatalf("processConnections trigger: %v", err)
		}

		allList = []string{"🇸🇬 Singapore", "🇯🇵 Japan"}
		currentTime = currentTime.Add(2 * time.Minute)
		if err := svc.processConnections(context.Background(), &connectionsResponse{}); err != nil {
			t.Fatalf("processConnections restore tick: %v", err)
		}

		if restorePutCount != 0 {
			t.Fatalf("expected no restore call when original proxy disappeared, got %d", restorePutCount)
		}
		sessions, err := listAutoRestoreSessions(svc.db)
		if err != nil {
			t.Fatalf("listAutoRestoreSessions: %v", err)
		}
		if len(sessions) != 0 {
			t.Fatalf("expected restore session cleanup after restore error, got %+v", sessions)
		}

		events, err := listAutoSwitchEvents(svc.db, 10)
		if err != nil {
			t.Fatalf("listAutoSwitchEvents: %v", err)
		}
		if len(events) < 2 || len(events[0].Results) != 1 || events[0].Results[0].Status != "restore_error" {
			t.Fatalf("expected latest event to record restore_error, got %+v", events)
		}
	})
}
