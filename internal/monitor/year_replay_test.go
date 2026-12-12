package monitor

import (
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

// 先生成参考账本，再分拆为部分累计、乱序和重复投递。期望值只按生成时的
// 设备和时间累加，不读取数据库或调用生产去重、归档和校时逻辑。
func TestYearReplay(t *testing.T) {
	seed := int64(20261212)
	if v := os.Getenv("CTH_REPLAY_SEED"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		mustOK(t, err)
		seed = n
	}
	t.Logf("CTH_REPLAY_SEED=%d", seed)
	rng := rand.New(rand.NewSource(seed))
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start
	path := filepath.Join(t.TempDir(), "year.db")
	var svc *service
	var handler http.Handler
	open := func() {
		db, err := storage.Open(path, "hub")
		mustOK(t, err)
		svc = newTestServiceOnDB(db)
		svc.deviceID, svc.hubMode, svc.now = "hub", true, func() time.Time { return now }
		svc.staticFS = fstest.MapFS{"web/dist/index.html": &fstest.MapFile{Data: []byte("test")}}
		handler = svc.routes()
	}
	open()
	defer func() { svc.db.Close() }()
	type record struct {
		device string
		b      replication.Bucket
	}
	type sum struct{ up, down, n int64 }
	var book []record
	var late []replication.Batch
	pending := map[int]replication.Bucket{}
	post := func(batch replication.Batch, wantExpired int) {
		t.Helper()
		res := readSyncResponse[replication.Ack](t, syncTestRequest(t, handler, "POST", "/api/ingest/buckets", batch))
		if !res.Confirms(batch) || res.Expired != wantExpired {
			t.Fatalf("day %v ack %+v, expired want %d", now, res, wantExpired)
		}
	}
	check := func(days int) {
		t.Helper()
		lo, hi := now.AddDate(0, 0, -days).UnixMilli(), now.UnixMilli()-1
		byDim := map[string]map[string]sum{}
		for _, d := range []string{"process", "outbound", "host", "rule", "device"} {
			byDim[d] = map[string]sum{}
		}
		daily := make([]sum, days)
		for _, r := range book {
			b := r.b
			if b.BucketStart < lo || b.BucketStart > hi {
				continue
			}
			for k, v := range map[string]string{"device": r.device, "host": b.Host, "outbound": b.Outbound, "process": b.Process, "rule": b.RuleGroup} {
				prev := byDim[k][v]
				byDim[k][v] = sum{prev.up + b.Upload, prev.down + b.Download, prev.n + b.Count}
			}
			i := (b.BucketStart - lo) / storage.Day
			daily[i].up += b.Upload
			daily[i].down += b.Download
		}
		for dim, want := range byDim {
			target := fmt.Sprintf("/api/traffic/aggregate?raw=1&dimension=%s&start=%d&end=%d", dim, lo, hi)
			rows := readSyncResponse[[]aggregatedData](t, syncTestRequest(t, handler, "GET", target, nil))
			got := map[string]sum{}
			for _, row := range rows {
				if _, ok := got[row.Label]; ok || row.Total != row.Upload+row.Download {
					t.Fatalf("invalid aggregate %+v", row)
				}
				got[row.Label] = sum{row.Upload, row.Download, row.Count}
			}
			if !reflect.DeepEqual(want, got) {
				t.Fatalf("%v %s: got %v want %v", now, dim, got, want)
			}
		}
		target := fmt.Sprintf("/api/traffic/trend?start=%d&end=%d&bucket=%d", lo, hi, storage.Day)
		points := readSyncResponse[[]trendPoint](t, syncTestRequest(t, handler, "GET", target, nil))
		if len(points) != days {
			t.Fatalf("got %d days", len(points))
		}
		for i, p := range points {
			if p.Upload != daily[i].up || p.Download != daily[i].down || p.Timestamp != lo+int64(i)*storage.Day || p.Inexact {
				t.Fatalf("%s day %d got %+v want %+v", now, i, p, daily[i])
			}
		}
	}
	// 每 10 天两台设备恢复连接。再次上报时校时改变，部分累计值在归档后才补齐。
	for block := 0; block < 37; block++ {
		now = start.AddDate(0, 0, min(365, 10*(block+1)))
		mustOK(t, svc.expireTraffic(now.UnixMilli()))
		for _, device := range []string{"desktop", "laptop"} {
			var first, retries []replication.Bucket
			for day := block * 10; day < min(365, 10*(block+1)); day++ {
				if rng.Intn(8) == 0 {
					continue
				}
				for j := 0; j < 6; j++ {
					at := start.AddDate(0, 0, day).UnixMilli() + int64(j*240+rng.Intn(239))*minuteMS
					b := syncTestBucket(at, int64(1+rng.Intn(100000)))
					b.Download = int64(rng.Intn(2000000))
					b.Count = int64(2 + rng.Intn(24))
					b.Host = fmt.Sprintf("cdn%d.example", rng.Intn(10))
					b.Process = fmt.Sprintf("app%d", rng.Intn(4))
					b.Outbound = fmt.Sprintf("node%d", rng.Intn(3))
					b.Chains = fmt.Sprintf(`["%s"]`, b.Outbound)
					b.RuleGroup = fmt.Sprintf("rule%d", rng.Intn(5))
					pending[len(book)] = b
					partial := b
					partial.Download /= 2
					partial.Count--
					first = append(first, partial, partial)
					book = append(book, record{device, partial})
					b.Upload /= 2
					b.BucketStart += int64(rng.Intn(301)-150) * minuteMS
					b.BucketEnd = b.BucketStart + minuteMS
					retries = append(retries, b, partial, b)
				}
			}
			rng.Shuffle(len(retries), func(i, j int) { retries[i], retries[j] = retries[j], retries[i] })
			batch := syncTestBatch(t, svc, device, first...)
			batch.Epoch = fmt.Sprintf("%032x", block/6+1)
			post(batch, 0)
			batch.Buckets = retries
			late = append(late, batch)
		}
		if block%5 == 4 || block == 36 {
			check(30)
			mustOK(t, svc.db.Close())
			open()
			for _, batch := range late {
				post(batch, 0)
			}
			for i, b := range pending {
				book[i].b = b
			}
			check(30)
			clear(pending)
			late = nil
		}
	}
	check(63)
	// 已退休的原始分钟即使重新校时至今天，也不能复活。
	old := book[0]
	old.b.BucketStart = now.UnixMilli() - minuteMS
	old.b.BucketEnd = now.UnixMilli()
	batch := syncTestBatch(t, svc, old.device, old.b)
	batch.Epoch = fmt.Sprintf("%032x", 1)
	post(batch, 1)
	check(63)
	var result string
	mustOK(t, svc.db.QueryRow("PRAGMA integrity_check").Scan(&result))
	if result != "ok" {
		t.Fatal(result)
	}
	t.Logf("365 days, %d source rows, 8 restarts", len(book))
}
