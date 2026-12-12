package monitor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

// 暂停真实 SQLite 聚合的第一行，确保写入发生在 SELECT 进行中，
// 同时检验查询没有在释放锁后改读另一份内存增量。
func TestTrafficReadAllowsFlushAndIngest(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := newSyncTestService(t, "hub", true, now)
	at := now.UnixMilli()
	add := func(n int64) {
		t.Helper()
		mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "local.test", Upload: n}}, at))
	}
	add(3)
	mustOK(t, s.flushAggregateBuffer())
	add(5)
	batch := syncTestBatch(t, s, "remote", syncTestBucket(at, 11))
	paused, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := s.db.Conn(ctx)
	mustOK(t, err)
	mustOK(t, conn.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("pause_read", func(n int64) int64 {
			once.Do(func() {
				close(paused)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			return n
		}, false)
	}))
	_, err = conn.ExecContext(ctx, `CREATE TEMP VIEW minutes AS
 SELECT bucket_start,device_id,path_id,pause_read(upload) AS upload,download,count FROM main.minutes`)
	mustOK(t, err)
	mustOK(t, conn.Close())
	type result struct {
		rows []aggregatedData
		err  error
	}
	done := make(chan result, 1)
	go func() {
		r, err := s.queryAggregate(ctx, "host", at, at, false)
		done <- result{r, err}
	}()
	select {
	case <-paused:
	case got := <-done:
		t.Fatalf("query finished before pause: %+v", got)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	updated := make(chan error, 1)
	go func() {
		if err := s.addToAggregateBuffer([]trafficLog{{Host: "local.test", Upload: 7}}, at); err != nil {
			updated <- err
			return
		}
		if err := s.flushAggregateBuffer(); err != nil {
			updated <- err
			return
		}
		updated <- s.ingestBuckets(ctx, batch, at)
	}()
	select {
	case err := <-updated:
		mustOK(t, err)
	case <-ctx.Done():
		t.Fatal("a paused read blocked the writer")
	}
	close(release)
	got := <-done
	mustOK(t, got.err)
	if len(got.rows) != 1 || got.rows[0].Upload != 8 {
		t.Fatalf("old snapshot: %+v", got.rows)
	}
	latest, err := s.queryAggregate(ctx, "host", at, at, false)
	mustOK(t, err)
	if len(latest) != 2 || latest[0].Upload+latest[1].Upload != 26 {
		t.Fatalf("latest snapshot: %+v", latest)
	}
}

func TestCanceledTrafficReadReleasesConnection(t *testing.T) {
	s := newTestService(t)
	s.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, err := s.db.Conn(ctx)
	mustOK(t, err)
	started := make(chan struct{})
	mustOK(t, conn.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("signal_read", func() int64 { close(started); return 1 }, false)
	}))
	_, err = conn.ExecContext(ctx, `CREATE TEMP VIEW minutes AS
 WITH RECURSIVE numbers(n) AS (SELECT signal_read() UNION ALL SELECT n+1 FROM numbers WHERE n<100000000)
 SELECT 60000 AS bucket_start,'local' AS device_id,n AS upload,0 AS download FROM numbers`)
	mustOK(t, err)
	mustOK(t, conn.Close())
	done := make(chan error, 1)
	go func() { _, err := s.queryTrend(ctx, minuteMS, minuteMS, minuteMS, trendFilter{}); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("query did not start: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("query did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SQL kept running after cancellation")
	}
	next, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	mustOK(t, s.db.PingContext(next))
}

// 本机停采后，选区外同一小时的采样在刷盘前后都应参与设备覆盖分母。
func TestCoverageUnchangedAcrossFlushAfterControllerRemoved(t *testing.T) {
	now := time.Now().Truncate(time.Hour)
	at := now.Add(-time.Hour).UnixMilli()
	for _, idle := range []bool{false, true} {
		s := newSyncTestService(t, "hub", true, now)
		s.setMihomoSettings(mihomoSettings{URL: "http://mock.example"})
		b := syncTestBatch(t, s, "remote", syncTestBucket(at, 7))
		mustOK(t, s.ingestBuckets(context.Background(), b, now.UnixMilli()))
		if idle {
			s.observed = map[int64]bool{at + 5*minuteMS: true}
		} else {
			mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "local.test", Upload: 9}}, at+5*minuteMS))
		}
		s.setMihomoSettings(mihomoSettings{})
		for _, phase := range []string{"before", "after"} {
			if phase == "after" {
				mustOK(t, s.flushAggregateBuffer())
			}
			v, e := s.queryTrend(context.Background(), at, at+minuteMS-1, minuteMS, trendFilter{})
			mustOK(t, e)
			if len(v) != 1 || v[0].Coverage != "partial" || v[0].Upload != 7 {
				t.Errorf("%s flush, idle=%t: %+v", phase, idle, v)
			}
		}
	}
}

func TestUsageIgnoresBufferedSamplesOutsidePeriod(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "hub", true, now)
	var err error
	s.plan, err = parsePlan([]byte(`{"quotaBytes":1000,"resetDay":1,"timeZone":"UTC","include":["proxy"]}`))
	mustOK(t, err)
	c := s.plan.cycles(now)
	_, err = s.db.Exec(`INSERT INTO devices(device_id) VALUES ('remote');
 WITH RECURSIVE h(at) AS (SELECT ? UNION ALL SELECT at+3600000 FROM h WHERE at+3600000<?)
 INSERT INTO observations SELECT at,'remote',(1<<60)-1 FROM h`, c.Previous, c.Current)
	mustOK(t, err)
	mustOK(t, s.addToAggregateBuffer([]trafficLog{{Host: "now.test", Upload: 8, Outbound: "proxy"}}, now.UnixMilli()))
	s.observed = map[int64]bool{now.Add(-time.Minute).UnixMilli(): true}
	h := s.routes()
	for _, phase := range []string{"before", "after"} {
		if phase == "after" {
			mustOK(t, s.flushAggregateBuffer())
		}
		u := readSyncResponse[planUsage](t, syncTestRequest(t, h, "GET", "/api/traffic/plan?period=previous", nil))
		if u.Coverage != "observed" || u.Used != 0 {
			t.Errorf("%s flush: %+v", phase, u)
		}
	}
}
