package monitor

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// 在 5 万条不同的主机路径上测量总量、排名和绘图数据一起生成时的代价。
// go test ./internal/monitor -run '^$' -bench '^BenchmarkExplore50K$' -benchmem -benchtime=3x
func BenchmarkExplore50K(b *testing.B) {
	db, err := openDatabase(filepath.Join(b.TempDir(), "large.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	s := newTestServiceOnDB(db)
	const count = 50000
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	for i := 0; i < count; i++ {
		e := trafficLog{Host: fmt.Sprintf("h%05d.test", i), Process: fmt.Sprintf("client-%02d", i%16), Outbound: "edge", Chains: []string{"edge"}, Providers: []string{"provider"}, Download: int64(i + 1)}
		if err = s.addToAggregateBuffer([]trafficLog{e}, start+int64(i%60)*minuteMS); err != nil {
			b.Fatal(err)
		}
	}
	if err = s.flushAggregateBuffer(); err != nil {
		b.Fatal(err)
	}
	for _, filtered := range []bool{false, true} {
		name := "all"
		var spec pathSelector
		var expected int64
		if filtered {
			name = "one-app"
			spec, _, err = parseExplore(`{"conditions":[{"field":"process","values":["client-00"]}]}`)
			if err != nil {
				b.Fatal(err)
			}
		}
		for i := 0; i < count; i++ {
			if !filtered || i%16 == 0 {
				expected += int64(i + 1)
			}
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				u, err := s.explore(context.Background(), "", start, start+hourMS, 0, spec)
				if err != nil {
					b.Fatal(err)
				}
				if u.Download != expected || len(u.Paths) != 20 || len(u.Ranks["host"]) != 100 || cap(u.Paths) != 20 || cap(u.Ranks["host"]) != 100 {
					b.Fatal("incorrect total or unbounded output")
				}
			}
		})
	}
}
