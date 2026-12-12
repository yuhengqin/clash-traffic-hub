package monitor

import (
	"context"
	"testing"
	"time"
)

func TestTypedFiltersPreserveWildcardsAndDeviceIntersection(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	s := newSyncTestService(t, "local", false, now)
	at := now.UnixMilli()
	mustOK(t, s.addToAggregateBuffer([]trafficLog{
		{Host: "one.a_b.test", Upload: 10, Process: "a"},
		{Host: "one.axb.test", Upload: 15, Process: "b"},
		{Host: "one.a%b.test", Upload: 18, Process: "b"},
		{Host: "a_b.test", Upload: 20, Process: "blocked"},
	}, at))
	for i := 0; i < 2; i++ {
		for name, want := range map[string]int64{"a_b.test": 10, "a%b.test": 18} {
			f := pathFilter{s.hostTerm(name), {column: "process", values: []string{"a", "b"}}, {column: "process", values: []string{"blocked"}, exclude: true}}
			rows, err := s.queryByFilters(context.Background(), "host", f, at, at, "local")
			mustOK(t, err)
			if len(rows) != 1 || rows[0].Upload != want {
				t.Fatal(i, name, rows)
			}
			f = append(f, equal("device_id", "other"))
			rows, err = s.queryByFilters(context.Background(), "host", f, at, at, "local")
			mustOK(t, err)
			if len(rows) != 0 {
				t.Fatal("device scope lost", i, rows)
			}
		}
		mustOK(t, s.flushAggregateBuffer())
	}
}
