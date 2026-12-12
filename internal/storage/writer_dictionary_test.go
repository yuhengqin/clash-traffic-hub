package storage

import (
	"path/filepath"
	"testing"
)

func TestWriterMixedDictionaryAndObservations(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "traffic.db"), "local")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	old := Path{Source: "source", Host: "known", Process: "app", Outbound: "node", Chains: `["node"]`, Rule: "match"}
	fresh := old
	fresh.Host = "new"
	add := func(w *Writer, p Path, dest string, upload int64) {
		t.Helper()
		check(w.Add(Row{Device: "local", Start: 59 * Minute, Path: p, Destination: dest, Values: Values{Upload: upload, Count: 1}}))
	}
	tx, err := db.Begin()
	check(err)
	defer tx.Rollback()
	w, err := NewWriter(tx)
	check(err)
	add(w, old, "dest", 1)
	check(tx.Commit())

	tx, err = db.Begin()
	check(err)
	defer tx.Rollback()
	w, err = NewWriter(tx)
	check(err)
	// 新标签之后遇到旧标签，新路径之后遇到旧路径，均应使用字典中原有的 ID。
	add(w, fresh, "other", 2)
	add(w, old, "dest", 4)
	add(w, old, "other", 8)
	check(w.Observe("local", 59*Minute))
	check(w.Observe("remote", 59*Minute))
	check(w.Observe("local", Hour))
	check(w.Observe("local", Minute))
	check(tx.Commit())

	for _, row := range []struct {
		host, dest    string
		upload, count int64
	}{{"known", "dest", 5, 2}, {"new", "other", 2, 1}, {"known", "other", 8, 1}} {
		var upload, count int64
		check(db.QueryRow(`SELECT upload,count FROM traffic_aggregated WHERE host=? AND destination_ip=?
			AND source_ip=? AND process=? AND outbound=? AND chains=? AND rule_group=?`,
			row.host, row.dest, old.Source, old.Process, old.Outbound, old.Chains, old.Rule).Scan(&upload, &count))
		if upload != row.upload || count != row.count {
			t.Fatalf("%+v: upload=%d count=%d", row, upload, count)
		}
	}
	for _, observation := range []struct {
		device     string
		hour, mask int64
	}{{"local", 0, 1<<59 | 1<<1}, {"local", Hour, 1}, {"remote", 0, 1 << 59}} {
		var mask int64
		check(db.QueryRow("SELECT mask FROM observations WHERE device_id=? AND hour=?", observation.device, observation.hour).Scan(&mask))
		if mask != observation.mask {
			t.Fatalf("%+v: mask=%b", observation, mask)
		}
	}
}
