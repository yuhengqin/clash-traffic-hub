package monitor

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// go test ./internal/monitor -run '^$' -bench '^BenchmarkCollector50K$' -benchmem -benchtime=1x -count=5
func BenchmarkCollector50K(b *testing.B) {
	const hosts = 50_000
	var body bytes.Buffer
	fmt.Fprintf(&body, `{"uploadTotal":%d,"downloadTotal":%d,"connections":[`, hosts*10, hosts*20)
	for i := 0; i < hosts; i++ {
		if i > 0 {
			body.WriteByte(',')
		}
		fmt.Fprintf(&body, `{"id":"c%d","upload":10,"download":20,"chains":["Node","Group"],"rule":"MATCH","metadata":{"sourceIP":"192.0.2.1","host":"host%d.example","destinationIP":"192.0.2.2","process":"test"}}`, i, i)
	}
	body.WriteString("]}")
	now := time.Unix(1_800_000_000, 0)
	collect := func(b *testing.B, s *service) {
		resp, err := decodeConnections(bytes.NewReader(body.Bytes()))
		if err != nil {
			b.Fatal(err)
		}
		if err := s.processConnections(context.Background(), resp); err != nil {
			b.Fatal(err)
		}
		if len(s.aggregateBuffer) != hosts {
			b.Fatalf("got %d hosts", len(s.aggregateBuffer))
		}
	}
	for _, mode := range []string{"DecodeProcess", "FirstFlush", "RepeatFlush"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			b.StopTimer()
			for i := 0; i < b.N; i++ {
				db, err := openDatabase(filepath.Join(b.TempDir(), "traffic.db"))
				if err != nil {
					b.Fatal(err)
				}
				s := newTestServiceOnDB(db)
				s.now = func() time.Time { return now }
				if mode == "DecodeProcess" {
					b.StartTimer()
					collect(b, s)
					b.StopTimer()
				} else {
					collect(b, s)
					wantTotal := hosts * 30
					if mode == "RepeatFlush" {
						if err := s.flushAggregateBuffer(); err != nil {
							b.Fatal(err)
						}
						// 同一分钟又出现相同路径的新连接，字典和分钟记录均已存在。
						clear(s.lastConnections)
						collect(b, s)
						wantTotal *= 2
					}
					b.StartTimer()
					err = s.flushAggregateBuffer()
					b.StopTimer()
					if err != nil {
						b.Fatal(err)
					}
					var n, total int
					if err := db.QueryRow("SELECT COUNT(*), SUM(upload + download) FROM minutes").Scan(&n, &total); err != nil {
						b.Fatal(err)
					}
					if n != hosts || total != wantTotal || len(s.aggregateBuffer) != 0 {
						b.Fatalf("minutes=%d total=%d buffered=%d", n, total, len(s.aggregateBuffer))
					}
				}
				if err := db.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
