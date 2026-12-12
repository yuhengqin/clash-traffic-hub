package monitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPreferencesBeforeControllerSetup(t *testing.T) {
	s := newTestService(t)
	handler := s.routes()
	put := func(controller mihomoSettings, days, want int) {
		t.Helper()
		result := syncTestRequest(t, handler, "PUT", "/api/settings", map[string]any{
			"mihomo": controller, "domainGroupingEnabled": false, "filterDirectTraffic": false, "retentionDays": days,
			"preferencesOnly": controller.URL == "",
		})
		if result.Code != want {
			t.Fatalf("保存偏好返回 %d，期望 %d", result.Code, want)
		}
	}
	put(mihomoSettings{}, 35, 200)
	put(mihomoSettings{Secret: "unused"}, 50, 400)
	if s.currentRetentionDays() != 35 || s.currentDomainGroupingEnabled() || s.currentMihomoSettings() != (mihomoSettings{}) {
		t.Fatal("跳过首次连接后无法独立保存看板偏好")
	}
	controller := mihomoSettings{URL: "http://controller.test"}
	put(controller, 35, 200)
	put(mihomoSettings{}, 50, 400)
	if s.currentRetentionDays() != 35 || s.currentMihomoSettings() != controller {
		t.Fatal("空白表单覆盖了正在使用的控制器")
	}
}

func TestHandleMihomoSettingsRoundTrip(t *testing.T) {
	svc := newTestService(t)

	req := localTestRequest(http.MethodPut, "/api/settings/mihomo", bytes.NewBufferString(`{"url":"http://127.0.0.1:9090/","secret":"test-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected put status: %d body=%s", rec.Code, rec.Body.String())
	}

	var updated mihomoSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode put response: %v", err)
	}
	if updated.URL != "http://127.0.0.1:9090" {
		t.Fatalf("expected trailing slash to be trimmed, got %q", updated.URL)
	}
	if updated.Secret != "test-secret" {
		t.Fatalf("expected updated secret in response, got %q", updated.Secret)
	}

	stored, err := loadMihomoSettings(svc.db)
	if err != nil {
		t.Fatalf("loadMihomoSettings: %v", err)
	}
	if stored != updated {
		t.Fatalf("expected persisted settings to match response, got %+v want %+v", stored, updated)
	}

	getReq := localTestRequest(http.MethodGet, "/api/settings/mihomo", nil)
	getRec := httptest.NewRecorder()
	svc.routes().ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("unexpected get status: %d body=%s", getRec.Code, getRec.Body.String())
	}

	var fetched mihomoSettings
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode get response: %v", err)
	}
	if fetched != updated {
		t.Fatalf("expected get response to match updated settings, got %+v want %+v", fetched, updated)
	}
}

func TestHandleMihomoSettingsRejectsEmptyURL(t *testing.T) {
	svc := newTestService(t)

	req := localTestRequest(http.MethodPut, "/api/settings/mihomo", bytes.NewBufferString(`{"url":"   ","secret":""}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bad request for empty mihomo url, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAutoSwitchSettingsRoundTrip(t *testing.T) {
	svc := newTestService(t)

	putReq := localTestRequest(http.MethodPut, "/api/auto-switch/settings", bytes.NewBufferString(`{
		"enabled": true,
		"thresholdBytesPerMinute": 536870912,
		"cooldownSeconds": 900,
		"restoreEnabled": true,
		"restoreQuietMinutes": 15,
		"groupTargets": [
			{"groupName":"🌍 国外媒体","targetProxy":"🇸🇬 Singapore","enabled":true}
		]
	}`))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()

	svc.routes().ServeHTTP(putRec, putReq)

	if putRec.Code != http.StatusOK {
		t.Fatalf("unexpected put status: %d body=%s", putRec.Code, putRec.Body.String())
	}

	var updated autoSwitchSettings
	if err := json.Unmarshal(putRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode put response: %v", err)
	}
	if !updated.Enabled || updated.ThresholdBytesPerMinute != 536870912 || updated.CooldownSeconds != 900 {
		t.Fatalf("unexpected saved settings: %+v", updated)
	}
	if !updated.RestoreEnabled || updated.RestoreQuietMinutes != 15 {
		t.Fatalf("unexpected saved restore settings: %+v", updated)
	}
	if len(updated.GroupTargets) != 1 || updated.GroupTargets[0].GroupName != "🌍 国外媒体" {
		t.Fatalf("unexpected saved group targets: %+v", updated.GroupTargets)
	}

	getReq := localTestRequest(http.MethodGet, "/api/auto-switch/settings", nil)
	getRec := httptest.NewRecorder()
	svc.routes().ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("unexpected get status: %d body=%s", getRec.Code, getRec.Body.String())
	}

	var fetched autoSwitchSettings
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode get response: %v", err)
	}
	if fetched.Enabled != updated.Enabled || fetched.ThresholdBytesPerMinute != updated.ThresholdBytesPerMinute {
		t.Fatalf("unexpected fetched settings: %+v want %+v", fetched, updated)
	}
	if fetched.RestoreEnabled != updated.RestoreEnabled || fetched.RestoreQuietMinutes != updated.RestoreQuietMinutes {
		t.Fatalf("unexpected fetched restore settings: %+v want %+v", fetched, updated)
	}
}

func TestHandleAutoSwitchSettingsRejectsInvalidThreshold(t *testing.T) {
	svc := newTestService(t)

	req := localTestRequest(http.MethodPut, "/api/auto-switch/settings", bytes.NewBufferString(`{
		"enabled": true,
		"thresholdBytesPerMinute": 0,
		"cooldownSeconds": 60,
		"groupTargets": [{"groupName":"🌍 国外媒体","targetProxy":"🇸🇬 Singapore","enabled":true}]
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bad request for invalid threshold, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAutoSwitchSettingsRejectsNegativeRestoreQuietMinutes(t *testing.T) {
	svc := newTestService(t)

	req := localTestRequest(http.MethodPut, "/api/auto-switch/settings", bytes.NewBufferString(`{
		"enabled": true,
		"thresholdBytesPerMinute": 300,
		"cooldownSeconds": 60,
		"restoreEnabled": true,
		"restoreQuietMinutes": -1,
		"groupTargets": [{"groupName":"🌍 国外媒体","targetProxy":"🇸🇬 Singapore","enabled":true}]
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bad request for negative restore quiet minutes, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAutoSwitchGroupsReturnsControllableGroups(t *testing.T) {
	svc := newTestService(t)
	svc.setMihomoSettings(mihomoSettings{URL: "http://127.0.0.1:9090"})
	svc.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := `{
				"proxies": {
					"🌍 国外媒体": {"type":"Selector","all":["⏬ 大流量节点","🚩 PROXY"],"now":"🚩 PROXY"},
					"♻️ 自动选择": {"type":"URLTest","all":["🇯🇵 Japan"],"now":"🇯🇵 Japan"}
				}
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	req := localTestRequest(http.MethodGet, "/api/auto-switch/groups", nil)
	rec := httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []controllableProxyGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got) != 1 || got[0].Name != "🌍 国外媒体" {
		t.Fatalf("unexpected groups: %+v", got)
	}
}

func TestHandleAutoSwitchEventsReturnsRecentEvents(t *testing.T) {
	svc := newTestService(t)

	if err := insertAutoSwitchEvent(svc.db, autoSwitchEvent{
		TriggeredAt: 1234,
		Host:        "video.example",
		TotalBytes:  999,
		WindowStart: 0,
		WindowEnd:   60_000,
		Results: []autoSwitchExecutionResult{
			{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Status: "switched"},
		},
	}); err != nil {
		t.Fatalf("insertAutoSwitchEvent: %v", err)
	}

	req := localTestRequest(http.MethodGet, "/api/auto-switch/events", nil)
	rec := httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []autoSwitchEvent
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got) != 1 || got[0].Host != "video.example" {
		t.Fatalf("unexpected events payload: %+v", got)
	}
}

func TestHandleAutoSwitchEventsLimitsToFifty(t *testing.T) {
	svc := newTestService(t)

	for i := 0; i < 55; i++ {
		if err := insertAutoSwitchEvent(svc.db, autoSwitchEvent{
			TriggeredAt: int64(1_000 + i),
			Host:        fmt.Sprintf("video-%02d.example", i),
			TotalBytes:  int64(1_000 + i),
			WindowStart: int64(i) * 60_000,
			WindowEnd:   int64(i+1) * 60_000,
			Results: []autoSwitchExecutionResult{
				{GroupName: "🌍 国外媒体", TargetProxy: "🇸🇬 Singapore", Status: "switched"},
			},
		}); err != nil {
			t.Fatalf("insertAutoSwitchEvent %d: %v", i, err)
		}
	}

	req := localTestRequest(http.MethodGet, "/api/auto-switch/events", nil)
	rec := httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []autoSwitchEvent
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got) != 50 {
		t.Fatalf("expected 50 events, got %d", len(got))
	}
	if got[0].Host != "video-54.example" || got[len(got)-1].Host != "video-05.example" {
		t.Fatalf("unexpected event ordering: first=%q last=%q", got[0].Host, got[len(got)-1].Host)
	}
}

func TestHandleAutoSwitchEventsReturnsRestoreStatuses(t *testing.T) {
	svc := newTestService(t)

	if err := insertAutoSwitchEvent(svc.db, autoSwitchEvent{
		TriggeredAt: 5678,
		Host:        "",
		TotalBytes:  0,
		WindowStart: 120_000,
		WindowEnd:   180_000,
		Results: []autoSwitchExecutionResult{
			{GroupName: "🌍 国外媒体", TargetProxy: "🚩 PROXY", Status: "restored"},
			{GroupName: "🐟 漏网之鱼", TargetProxy: "DIRECT", Status: "restore_error", Message: "original proxy is no longer available"},
		},
		Error: "🐟 漏网之鱼: original proxy unavailable",
	}); err != nil {
		t.Fatalf("insertAutoSwitchEvent: %v", err)
	}

	req := localTestRequest(http.MethodGet, "/api/auto-switch/events", nil)
	rec := httptest.NewRecorder()
	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}

	var got []autoSwitchEvent
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected one event payload, got %d", len(got))
	}
	if len(got[0].Results) != 2 {
		t.Fatalf("expected restore results to round-trip, got %+v", got[0].Results)
	}
	if got[0].Results[0].Status != "restored" || got[0].Results[1].Status != "restore_error" {
		t.Fatalf("expected restore statuses in payload, got %+v", got[0].Results)
	}
}

func TestDomainGroupingEnabled(t *testing.T) {
	svc := newTestService(t)

	// Default: no row in DB → returns true
	if got := loadDomainGroupingEnabled(svc.db); !got {
		t.Fatal("expected default to be true")
	}

	// Save false, reload
	if err := saveDomainGroupingEnabled(svc.db, false); err != nil {
		t.Fatalf("saveDomainGroupingEnabled(false): %v", err)
	}
	if got := loadDomainGroupingEnabled(svc.db); got {
		t.Fatal("expected false after saving false")
	}

	// Save true, reload
	if err := saveDomainGroupingEnabled(svc.db, true); err != nil {
		t.Fatalf("saveDomainGroupingEnabled(true): %v", err)
	}
	if got := loadDomainGroupingEnabled(svc.db); !got {
		t.Fatal("expected true after saving true")
	}
}

func TestHandleDomainGroupingSettings(t *testing.T) {
	svc := newTestService(t)

	t.Run("GET returns default true", func(t *testing.T) {
		req := localTestRequest(http.MethodGet, "/api/settings/domain-grouping", nil)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET status %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]interface{}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp["enabled"] != true {
			t.Fatalf("expected enabled=true, got %v", resp["enabled"])
		}
	})

	t.Run("PUT sets false", func(t *testing.T) {
		body := bytes.NewBufferString(`{"enabled":false}`)
		req := localTestRequest(http.MethodPut, "/api/settings/domain-grouping", body)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("PUT status %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]interface{}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp["enabled"] != false {
			t.Fatalf("expected enabled=false, got %v", resp["enabled"])
		}
		if svc.currentDomainGroupingEnabled() {
			t.Fatal("expected in-memory state to be false")
		}
	})

	t.Run("PUT sets true", func(t *testing.T) {
		body := bytes.NewBufferString(`{"enabled":true}`)
		req := localTestRequest(http.MethodPut, "/api/settings/domain-grouping", body)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("PUT status %d: %s", rec.Code, rec.Body.String())
		}
		if !svc.currentDomainGroupingEnabled() {
			t.Fatal("expected in-memory state to be true")
		}
	})

	t.Run("PUT bad JSON returns 400", func(t *testing.T) {
		body := bytes.NewBufferString(`not-json`)
		req := localTestRequest(http.MethodPut, "/api/settings/domain-grouping", body)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("DELETE returns 405", func(t *testing.T) {
		req := localTestRequest(http.MethodDelete, "/api/settings/domain-grouping", nil)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405, got %d", rec.Code)
		}
	})
}

func TestHandleDirectTrafficFilterSettings(t *testing.T) {
	svc := newTestService(t)

	t.Run("GET returns default false", func(t *testing.T) {
		req := localTestRequest(http.MethodGet, "/api/settings/direct-traffic-filter", nil)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET status %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]interface{}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp["enabled"] != false {
			t.Fatalf("expected enabled=false, got %v", resp["enabled"])
		}
	})

	t.Run("PUT sets true", func(t *testing.T) {
		body := bytes.NewBufferString(`{"enabled":true}`)
		req := localTestRequest(http.MethodPut, "/api/settings/direct-traffic-filter", body)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("PUT status %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]interface{}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp["enabled"] != true {
			t.Fatalf("expected enabled=true, got %v", resp["enabled"])
		}
		if !svc.currentFilterDirectTraffic() {
			t.Fatal("expected in-memory state to be true")
		}
		if !loadFilterDirectTraffic(svc.db) {
			t.Fatal("expected the setting to be persisted")
		}
	})

	t.Run("PUT bad JSON returns 400", func(t *testing.T) {
		body := bytes.NewBufferString(`not-json`)
		req := localTestRequest(http.MethodPut, "/api/settings/direct-traffic-filter", body)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("DELETE returns 405", func(t *testing.T) {
		req := localTestRequest(http.MethodDelete, "/api/settings/direct-traffic-filter", nil)
		rec := httptest.NewRecorder()
		svc.routes().ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405, got %d", rec.Code)
		}
	})
}
