package monitor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrafficHistoryReflectsWritesAndPermissions(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := newSyncTestService(t, "hub", true, now)
	h := s.routes()
	at := now.Add(-2 * time.Hour).UnixMilli()
	path := fmt.Sprintf("/api/traffic/aggregate?dimension=host&start=%d&end=%d", at, at+minuteMS-1)
	get := func() []aggregatedData {
		t.Helper()
		return readSyncResponse[[]aggregatedData](t, syncTestRequest(t, h, "GET", path, nil))
	}
	if len(get()) != 0 || len(s.reads.history) != 1 {
		t.Fatal("empty history not cached")
	}
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "local.test", Upload: 3}}, at))
	if got := get(); len(got) != 1 || got[0].Upload != 3 {
		t.Fatal(got)
	}
	mustOK(t, s.flushAggregateBuffer())
	if got := get(); len(got) != 1 || got[0].Upload != 3 {
		t.Fatal(got)
	}
	post := func(start, up int64) {
		t.Helper()
		b := syncTestBucket(start, up)
		b.Host = "edge.remote.test"
		mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "other", b), now.UnixMilli()))
	}
	post(at, 5)
	if got := get(); len(got) != 2 || got[0].Upload != 5 || got[0].Label != "remote.test" {
		t.Fatal(got)
	}
	post(at+hourMS, 3)
	if len(s.reads.history) != 1 {
		t.Fatal("newer bucket invalidated old history")
	}
	post(at, 11)
	if got := get(); len(got) != 2 || got[0].Upload != 11 {
		t.Fatal(got)
	}
	mustOK(t, s.updateDomainGroupingEnabled(false))
	if got := get(); len(got) != 2 || got[0].Label != "edge.remote.test" {
		t.Fatal(got)
	}
	req := localTestRequest("GET", path, nil)
	req.Header.Set("Origin", "http://untrusted.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("cached response bypassed permissions: %d", w.Code)
	}
	if r := syncTestRequest(t, h, "DELETE", "/api/traffic/logs", nil); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if got := get(); len(got) != 0 {
		t.Fatalf("stale after clear: %v", got)
	}
}

func TestTrafficHistoryUpdatesCoverage(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := newSyncTestService(t, "hub", true, now)
	h := s.routes()
	at := now.Add(-time.Hour).UnixMilli()
	path := fmt.Sprintf("/api/traffic/trend?start=%d&end=%d", at, at+minuteMS-1)
	check := func(want string) {
		t.Helper()
		rows := readSyncResponse[[]trendPoint](t, syncTestRequest(t, h, "GET", path, nil))
		if len(rows) != 1 || rows[0].Coverage != want {
			t.Fatalf("got %v, want %s", rows, want)
		}
	}
	b := syncTestBucket(at, 1)
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "first", b), now.UnixMilli()))
	check("observed")
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "second"), now.UnixMilli()))
	check("partial")
	idle := syncTestBucket(at, 0)
	idle.ObservedOnly = true
	idle.Count = 0
	mustOK(t, s.ingestBuckets(context.Background(), syncTestBatch(t, s, "second", idle), now.UnixMilli()))
	check("observed")
	mustOK(t, s.expireTraffic(now.AddDate(0, 0, 70).UnixMilli()))
	check("expired")
}

func TestHistoryCacheBoundsAndFreshness(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := &service{now: func() time.Time { return now }}
	calls := 0
	handler := s.shareTraffic(func(r *http.Request) trafficResult {
		calls++
		switch r.URL.Query().Get("test") {
		case "failure":
			return trafficResult{500, "not available"}
		case "large":
			return trafficResult{200, []aggregatedData{{Label: strings.Repeat("A", maxLabelBytes+1)}}}
		default:
			return trafficResult{200, []aggregatedData{{Total: int64(calls)}}}
		}
	})
	get := func(path string) string {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, localTestRequest("GET", path, nil))
		return rec.Body.String()
	}
	path := "/api/traffic/aggregate?start=1&end=60000"
	if get(path) != get(path) {
		t.Fatal("no reuse of historical data")
	}
	now = now.Add(historyTTL)
	if get(path) == "" || calls != 2 {
		t.Fatal("expired cache entry returned")
	}
	for _, q := range []string{path + "&test=failure", path + "&test=large", "/api/traffic/plan?end=60000", fmt.Sprintf("/api/traffic/aggregate?start=1&end=%d", now.UnixMilli())} {
		before := calls
		get(q)
		get(q)
		if calls != before+2 {
			t.Fatal("reused", q)
		}
	}
	for i := 0; i < maxHistoryItems*2; i++ {
		get(fmt.Sprintf("%s&device=d%d", path, i))
	}
	if len(s.reads.history) != maxHistoryItems {
		t.Fatal(len(s.reads.history))
	}
}

func TestSharedTrafficCancellation(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelAll=%t", all), func(t *testing.T) {
			s := &service{}
			path := "/api/traffic/aggregate?start=1&end=60000"
			var calls atomic.Int32
			release := make(chan struct{})
			interrupted := make(chan struct{}, 2)
			h := s.shareTraffic(func(r *http.Request) trafficResult {
				calls.Add(1)
				select {
				case <-release:
					return trafficResult{200, 42}
				case <-r.Context().Done():
					interrupted <- struct{}{}
					return trafficResult{500, context.Canceled}
				}
			})
			launch := func() (context.CancelFunc, <-chan string) {
				ctx, cancel := context.WithCancel(context.Background())
				out := make(chan string, 1)
				go func() {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, localTestRequest("GET", path, nil).WithContext(ctx))
					out <- w.Body.String()
				}()
				return cancel, out
			}
			count := func(n int) {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					s.reads.mu.Lock()
					c := s.reads.running[path]
					ok := c != nil && c.waiters == n
					s.reads.mu.Unlock()
					if ok {
						return
					}
					runtime.Gosched()
				}
				t.Fatalf("expected %d subscribers", n)
			}
			cancel1, out1 := launch()
			defer cancel1()
			count(1)
			s.reads.invalidate(2 * minuteMS) // 新采样不影响历史请求合并。
			cancel2, out2 := launch()
			defer cancel2()
			count(2)
			cancel1()
			count(1)
			if all {
				cancel2()
				select {
				case <-interrupted:
				case <-time.After(time.Second):
					t.Fatal("abandoned SQL not canceled")
				}
			} else {
				close(release)
			}
			if got := <-out1; got != "" {
				t.Fatal("wrote to canceled caller", got)
			}
			if got := <-out2; (!all && got != "42\n") || (all && got != "") {
				t.Fatalf("second result: %q", got)
			}
			if calls.Load() != 1 {
				t.Fatal("duplicate work", calls.Load())
			}
		})
	}
}

func TestInFlightReadCannotRepopulateInvalidatedHistory(t *testing.T) {
	s := &service{}
	path := "/api/traffic/aggregate?start=1&end=60000"
	var n atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h := s.shareTraffic(func(r *http.Request) trafficResult {
		id := n.Add(1)
		if id == 1 {
			close(started)
			<-release
		}
		return trafficResult{200, []aggregatedData{{Total: int64(id)}}}
	})
	get := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, localTestRequest("GET", path, nil))
		return w.Body.String()
	}
	first := make(chan string, 1)
	go func() { first <- get() }()
	<-started
	s.reads.invalidate(0)
	got := get()
	close(release)
	if <-first == got || get() != got || n.Load() != 2 {
		t.Fatal("invalidated read was reused")
	}
}

func TestInFlightReadsRespectMinuteBoundary(t *testing.T) {
	for _, path := range []string{"/api/traffic/plan?period=current", "/api/traffic/trend?start=1&end=1900000000000"} {
		t.Run(path, func(t *testing.T) {
			now := time.Date(2026, 3, 31, 23, 59, 59, 0, time.UTC)
			s := &service{now: func() time.Time { return now }}
			var calls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			h := s.shareTraffic(func(r *http.Request) trafficResult {
				n := calls.Add(1)
				if n == 1 {
					close(started)
					<-release
				}
				return trafficResult{200, n}
			})
			get := func() string {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, localTestRequest("GET", path, nil))
				return w.Body.String()
			}
			first := make(chan string, 1)
			go func() { first <- get() }()
			<-started
			now = now.Add(time.Second)
			result := make(chan string, 1)
			go func() { result <- get() }()
			select {
			case second := <-result:
				close(release)
				if <-first != "1\n" || second != "2\n" {
					t.Fatal("request crossed minute boundary")
				}
			case <-time.After(time.Second):
				close(release)
				t.Fatal("new request joined a stale read")
			}
		})
	}
}
