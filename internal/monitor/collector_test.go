package monitor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalSamplingStatus(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "")
	s := newTestService(t)
	s.hubMode = true
	handler := s.routes()
	check := func(want string) {
		t.Helper()
		for _, lan := range []bool{false, true} {
			rec := dashboardRequest(handler, "GET", "/api/devices", lan, "")
			var result map[string]any
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatalf("devices HTTP %d", rec.Code)
			}
			status, ok := result["samplingStatus"]
			if lan && ok || !lan && status != want {
				t.Fatalf("LAN=%v，采样状态 %v，期望本机 %q、局域网不返回", lan, status, want)
			}
			if strings.Contains(rec.Body.String(), "private.example") {
				t.Fatal("采样状态泄露控制器配置")
			}
		}
	}
	check("unconfigured")
	s.setMihomoSettings(mihomoSettings{URL: "http://private.example"})
	check("waiting")
	sample := func(code int, body string, change bool) {
		s.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			if change {
				s.setMihomoSettings(mihomoSettings{URL: "http://new.private.example"})
			}
			w := httptest.NewRecorder()
			w.WriteHeader(code)
			w.WriteString(body)
			return w.Result(), nil
		})}
		s.collectOnce(context.Background())
	}
	const valid = `{"connections":[],"uploadTotal":0,"downloadTotal":0}`
	sample(401, "", false)
	check("denied")
	sample(200, "{}", false)
	check("failed")
	sample(200, valid, false)
	check("baseline")
	sample(200, valid, false)
	check("active")
	sample(503, "", false)
	check("failed")
	sample(200, valid, false)
	check("active")
	sample(403, "", true)
	check("waiting")
}

func TestProcessConnectionsBuffersAggregatesWithoutPersistingRawLogs(t *testing.T) {
	svc := newTestService(t)

	payload := &connectionsResponse{
		Connections: []connection{
			{
				ID:       "conn-1",
				Upload:   128,
				Download: 256,
				Chains:   []string{"ProxyA", "RelayB"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{
					SourceIP:      "192.168.1.8",
					Host:          "api.example.com",
					DestinationIP: "1.1.1.1",
					Process:       "curl",
				},
			},
		},
	}

	if err := svc.processConnections(context.Background(), payload); err != nil {
		t.Fatalf("processConnections: %v", err)
	}

	var rawCount int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='traffic_logs'`).Scan(&rawCount); err != nil {
		t.Fatalf("count traffic_logs: %v", err)
	}
	if rawCount != 0 {
		t.Fatalf("expected no raw logs table, got %d", rawCount)
	}

	if len(svc.aggregateBuffer) != 1 {
		t.Fatalf("expected 1 aggregate buffer entry, got %d", len(svc.aggregateBuffer))
	}
	for _, entry := range svc.aggregateBuffer {
		if entry.Host != "api.example.com" || entry.DestinationIP != "1.1.1.1" {
			t.Fatalf("unexpected aggregate entry: %+v", entry)
		}
		if entry.Outbound != "ProxyA" || entry.Process != "curl" {
			t.Fatalf("unexpected routing fields: %+v", entry)
		}
		if entry.Upload != 128 || entry.Download != 256 || entry.Count != 1 {
			t.Fatalf("unexpected aggregate totals: %+v", entry)
		}
	}
}

func TestProcessConnectionsSkipsDirectTrafficWhenFilterEnabled(t *testing.T) {
	svc := newTestService(t)
	svc.filterDirectTraffic = true

	payload := &connectionsResponse{
		Connections: []connection{
			testConnection("conn-direct", []string{"DIRECT"}, 9000, 9000),
			testConnection("conn-proxy", []string{"ProxyA", "RelayB"}, 128, 256),
		},
	}

	if err := svc.processConnections(context.Background(), payload); err != nil {
		t.Fatalf("processConnections: %v", err)
	}

	if len(svc.aggregateBuffer) != 1 {
		t.Fatalf("expected only the proxied connection to be buffered, got %d entries", len(svc.aggregateBuffer))
	}
	for _, entry := range svc.aggregateBuffer {
		if entry.Outbound != "ProxyA" {
			t.Fatalf("unexpected buffered outbound: %+v", entry)
		}
		if entry.Upload != 128 || entry.Download != 256 {
			t.Fatalf("unexpected buffered totals: %+v", entry)
		}
	}
}

func TestFilterDirectTrafficSettingDefaultsOffAndSurvivesRestart(t *testing.T) {
	svc := newTestService(t)

	if svc.currentFilterDirectTraffic() {
		t.Fatal("expected direct traffic filter to default to off")
	}

	if err := saveFilterDirectTraffic(svc.db, true); err != nil {
		t.Fatalf("saveFilterDirectTraffic: %v", err)
	}
	if !loadFilterDirectTraffic(svc.db) {
		t.Fatal("expected persisted filter flag to load as true")
	}

	restarted := newTestServiceOnDB(svc.db)
	if !restarted.currentFilterDirectTraffic() {
		t.Fatal("expected restarted service to pick up the persisted filter flag")
	}
}

func TestDirectTrafficFilterKeepsBaselineSoReplayDoesNotSpike(t *testing.T) {
	svc := newTestService(t)

	if err := svc.updateFilterDirectTraffic(true); err != nil {
		t.Fatalf("updateFilterDirectTraffic(true): %v", err)
	}

	first := &connectionsResponse{
		Connections: []connection{testConnection("conn-1", []string{"DIRECT"}, 100, 100)},
	}
	if err := svc.processConnections(context.Background(), first); err != nil {
		t.Fatalf("processConnections first: %v", err)
	}
	if len(svc.aggregateBuffer) != 0 {
		t.Fatalf("expected direct traffic to be dropped, got %d buffer entries", len(svc.aggregateBuffer))
	}

	if err := svc.updateFilterDirectTraffic(false); err != nil {
		t.Fatalf("updateFilterDirectTraffic(false): %v", err)
	}

	second := &connectionsResponse{
		Connections: []connection{testConnection("conn-1", []string{"DIRECT"}, 500, 500)},
	}
	if err := svc.processConnections(context.Background(), second); err != nil {
		t.Fatalf("processConnections second: %v", err)
	}

	if len(svc.aggregateBuffer) != 1 {
		t.Fatalf("expected 1 buffer entry after re-enabling tracking, got %d", len(svc.aggregateBuffer))
	}
	for _, entry := range svc.aggregateBuffer {
		if entry.Upload != 400 || entry.Download != 400 {
			t.Fatalf("expected only the 400 byte delta to be recorded, got %+v", entry)
		}
	}
}

func TestCollectOnceSkipsPollingWhenMihomoURLIsUnset(t *testing.T) {
	svc := newTestService(t)
	svc.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatalf("unexpected outbound request when mihomo url is unset")
			return nil, nil
		}),
	}
	svc.setMihomoSettings(mihomoSettings{})

	svc.collectOnce(context.Background())
}

func TestRuleGroupLabel(t *testing.T) {
	cases := []struct {
		name    string
		rule    string
		payload string
		want    string
	}{
		{name: "empty rule", want: "unknown"},
		{name: "real match rule shown", rule: "MATCH", payload: "", want: "match"},
		{name: "match rule no payload", rule: "MATCH", want: "match"},
		{name: "geosite", rule: "GeoSite", payload: "telegram", want: "geosite:telegram"},
		{name: "geoip keeps payload case", rule: "GeoIP", payload: "CN", want: "geoip:CN"},
		{name: "domain suffix", rule: "DOMAIN-SUFFIX", payload: "telegram.org", want: "domain-suffix:telegram.org"},
		{name: "rule type only", rule: "MATCH", payload: " ", want: "match"},
		{name: "whitespace trimmed", rule: "  GeoSite  ", payload: "  telegram  ", want: "geosite:telegram"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ruleGroupLabel(tc.rule, tc.payload); got != tc.want {
				t.Fatalf("ruleGroupLabel(%q, %q) = %q, want %q", tc.rule, tc.payload, got, tc.want)
			}
		})
	}
}

func TestProcessConnectionsCapturesRuleGroup(t *testing.T) {
	svc := newTestService(t)

	payload := &connectionsResponse{
		Connections: []connection{
			{
				ID:          "conn-tg",
				Upload:      128,
				Download:    256,
				Chains:      []string{"ProxyA"},
				Rule:        "GeoSite",
				RulePayload: "telegram",
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{
					SourceIP:      "192.168.1.8",
					Host:          "91.108.56.108",
					DestinationIP: "91.108.56.108",
					Process:       "Telegram",
				},
			},
			{
				ID:          "conn-ip",
				Upload:      10,
				Download:    20,
				Chains:      []string{"DIRECT"},
				Rule:        "GeoIP",
				RulePayload: "CN",
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{
					SourceIP:      "192.168.1.8",
					Host:          "223.5.5.5",
					DestinationIP: "223.5.5.5",
					Process:       "curl",
				},
			},
			{
				ID:       "conn-plain",
				Upload:   5,
				Download: 5,
				Chains:   []string{"DIRECT"},
				Metadata: struct {
					SourceIP      string "json:\"sourceIP\""
					Host          string "json:\"host\""
					DestinationIP string "json:\"destinationIP\""
					Process       string "json:\"process\""
				}{
					SourceIP: "192.168.1.8",
					Host:     "localhost.localdomain",
				},
			},
		},
	}

	if err := svc.processConnections(context.Background(), payload); err != nil {
		t.Fatalf("processConnections: %v", err)
	}

	want := map[string]int64{
		"geosite:telegram": 1,
		"geoip:CN":         1,
		unknownRuleGroup:   1,
	}
	got := make(map[string]int64)
	for _, entry := range svc.aggregateBuffer {
		got[entry.RuleGroup]++
	}
	if len(got) != len(want) {
		t.Fatalf("expected rule groups %v, got %v", want, got)
	}
	for rule, count := range want {
		if got[rule] != count {
			t.Errorf("rule group %q: expected %d entries, got %d", rule, count, got[rule])
		}
	}
}
