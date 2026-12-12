package monitor

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"traffic-monitor/internal/storage"
)

// 30 个 UTC+8 自然日，每台设备每小时 400 条路径。趋势不能直接使用 UTC 日桶。
func BenchmarkDeviceRollups30Days(b *testing.B) {
	db, err := storage.Open(filepath.Join(b.TempDir(), "bench.db"), "hub")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600)).UnixMilli()
	end := start + 30*summaryBucketSize - 1
	_, err = db.Exec(`WITH RECURSIVE
 hours(h) AS (SELECT 0 UNION ALL SELECT h+1 FROM hours WHERE h<719),
 devices(id) AS (VALUES ('a'),('b'),('c')),
 paths(p) AS (SELECT 1 UNION ALL SELECT p+1 FROM paths WHERE p<400)
 INSERT INTO rollups SELECT 3600000,?+3600000*h,id,p,1,3,2 FROM hours CROSS JOIN devices CROSS JOIN paths;
 INSERT INTO observations SELECT bucket_start,device_id,(1<<60)-1 FROM rollups WHERE path_id=1;
 INSERT INTO rollups SELECT 86400000,bucket_start/86400000*86400000,device_id,path_id,
 SUM(upload),SUM(download),SUM(count) FROM rollups WHERE grain=3600000 GROUP BY 2,3,4`, start)
	if err != nil {
		b.Fatal(err)
	}
	s := newTestServiceOnDB(db)
	s.deviceID, s.now = "hub", func() time.Time { return time.UnixMilli(end) }
	for _, device := range []string{"all", "b"} {
		b.Run("Trend/"+device, func(b *testing.B) {
			want := int64(24 * 400)
			if device == "all" {
				want *= 3
			}
			for i := 0; i < b.N; i++ {
				points, err := s.queryTrend(context.Background(), start, end, summaryBucketSize, trendFilter{offset: 8 * hourMS}, device)
				if err != nil || len(points) != 30 {
					b.Fatalf("points=%d err=%v", len(points), err)
				}
				for _, p := range points {
					if p.Upload != want || p.Download != 3*want || p.Coverage != "observed" {
						b.Fatalf("unexpected point %+v", p)
					}
				}
			}
		})
	}
	b.Run("Ranking", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			rows, err := s.queryAggregate(context.Background(), "device", start, end, false)
			if err != nil || len(rows) != 3 {
				b.Fatalf("rows=%v err=%v", rows, err)
			}
			for _, r := range rows {
				const want = 720 * 400
				if r.Upload != want || r.Download != 3*want || r.Count != 2*want {
					b.Fatalf("unexpected row %+v", r)
				}
			}
		}
	})
}

// 每批 400 条路径连续写入 10 分钟，覆盖首次插入和随后的累计更新。
func BenchmarkDeviceRollupsWriter(b *testing.B) {
	db, err := storage.Open(filepath.Join(b.TempDir(), "bench.db"), "local")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	rows := make([]storage.Row, 4000)
	for i := range rows {
		rows[i] = storage.Row{Device: "local", Start: int64(i/400) * minuteMS,
			Path: storage.Path{Host: strconv.Itoa(i % 400)}, Values: storage.Values{Upload: 1, Download: 3, Count: 2}}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		w, err := storage.NewWriter(tx)
		if err != nil {
			b.Fatal(err)
		}
		for _, row := range rows {
			if err := w.Add(row); err != nil {
				b.Fatal(err)
			}
		}
		if err := tx.Rollback(); err != nil {
			b.Fatal(err)
		}
	}
}
