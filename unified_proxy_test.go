package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUnifiedRemoteTrafficIsolation(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/traffic/aggregate" || r.URL.RawQuery != "start=1" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"label":"remote"}]`))
	}))
	defer upstream.Close()
	svc := newTestService(t)
	svc.remoteURL = upstream.URL
	h := svc.routes()
	for _, tc := range []struct {
		method, path, source string
		status               int
	}{
		{"GET", "/api/traffic/aggregate?start=1", "lenovo", 200},
		{"PUT", "/api/traffic/aggregate", "lenovo", 403},
		{"GET", "/api/settings/mihomo", "lenovo", 403},
		{"GET", "/api/traffic/aggregate", "other", 400},
	} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1:18081"+tc.path, nil)
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("X-Traffic-Source", tc.source)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s %s source %s: got %d want %d", tc.method, tc.path, tc.source, w.Code, tc.status)
		}
	}
	if calls != 1 {
		t.Fatalf("unexpected upstream request count: %d", calls)
	}
}

func TestLocalNavigationAndCrossSiteApi(t *testing.T) {
	svc := newTestService(t)
	h := svc.routes()
	for _, tc := range []struct {
		path, mode, dest string
		want             int
	}{
		{"/", "navigate", "document", 200},
		{"/", "navigate", "iframe", 403},
		{"/api/traffic/aggregate", "cors", "empty", 403},
	} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18081"+tc.path, nil)
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Sec-Fetch-Mode", tc.mode)
		r.Header.Set("Sec-Fetch-Dest", tc.dest)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s got %d want %d", tc.path, tc.dest, w.Code, tc.want)
		}
	}
}
