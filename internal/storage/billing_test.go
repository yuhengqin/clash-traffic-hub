package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSplitAtPreservesIndependentCutsAndColdRollups(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"), "local")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// 模拟已有版本 5 的单个边界。
	_, err = tx.Exec("INSERT INTO billing_cuts VALUES(?,?)", day, day+30*Minute)
	must(err)
	add := func() {
		w, err := NewWriter(tx)
		must(err)
		for i := int64(0); i < 60; i++ {
			must(w.Add(Row{Start: day + i*Minute, Device: "local", Values: Values{Upload: 1, Count: 1}}))
		}
	}
	add()
	for _, m := range []int64{40, 15, 45, 15, 30} {
		must(SplitAt(tx, Limits{}, day+m*Minute))
	}
	add()
	for _, grain := range []int64{Hour, Day} {
		for minute, want := range map[int64]int{0: 30, 15: 30, 30: 20, 40: 10, 45: 30} {
			var n int
			must(tx.QueryRow("SELECT SUM(upload) FROM device_rollups WHERE grain=? AND bucket_start=?", grain, day+minute*Minute).Scan(&n))
			if n != want {
				t.Fatalf("grain %d at %d got %d want %d", grain, minute, n, want)
			}
		}
	}
	l := Limits{Minute: day + Day, Hour: day + Day, Day: day}
	must(Expire(tx, l, false))
	must(SplitAt(tx, l, day+20*Minute))
	cuts, err := dayCuts(tx, day)
	must(err)
	if len(cuts) != 4 {
		t.Fatalf("unexpected cold split %v", cuts)
	}
	var sum int64
	must(tx.QueryRow("SELECT SUM(upload) FROM rollups").Scan(&sum))
	if sum != 120 {
		t.Fatal(sum)
	}
}
