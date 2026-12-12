package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDeviceRollupsBackfillV5(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v5.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 已无分钟明细，且账期切点后的桶与整点桶分开。
	if _, err := db.Exec(schema + `
 INSERT INTO rollups VALUES
 (86400000,0,'a',1,4,7,2),(86400000,0,'a',2,6,8,3),
 (86400000,900000,'a',1,2,3,1),(86400000,0,'b',1,30,20,4),
 (3600000,900000,'a',1,2,3,1);
 CREATE TRIGGER fail_open BEFORE INSERT ON devices BEGIN SELECT RAISE(ABORT,'fail'); END;`); err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(path, "hub"); err == nil {
		opened.Close()
		t.Fatal("expected initialization to roll back")
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='device_rollups' OR tbl_name='rollups' AND type='trigger'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial initialization: %d objects, %v", n, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_open"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		opened, err := Open(path, "hub")
		if err != nil {
			t.Fatal(err)
		}
		if err := opened.Close(); err != nil {
			t.Fatal(err)
		}
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 5 {
			t.Fatalf("version=%d err=%v", version, err)
		}
		checkDeviceRollups(t, db, 4)
		if i == 0 {
			if _, err := db.Exec(`CREATE TRIGGER no_refill BEFORE INSERT ON device_rollups BEGIN SELECT RAISE(ABORT,'refill'); END`); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func checkDeviceRollups(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var n, missing int
	err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM device_rollups), COUNT(*) FROM (
 SELECT grain,bucket_start,device_id,SUM(upload),SUM(download),SUM(count),COUNT(*) FROM rollups GROUP BY 1,2,3
 EXCEPT SELECT grain,bucket_start,device_id,upload,download,count,path_count FROM device_rollups)`).Scan(&n, &missing)
	if err != nil || n != want || missing != 0 {
		t.Fatalf("device rollups: rows=%d want=%d missing=%d err=%v", n, want, missing, err)
	}
}

func TestDeviceRollupsChanges(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "new.db"), "hub")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, want int) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
		checkDeviceRollups(t, db, want)
	}
	exec(`INSERT INTO rollups VALUES (3600000,0,'a',1,1,2,3),(3600000,0,'a',2,0,0,0)`, 1)
	exec(`UPDATE rollups SET upload=7,download=1,count=5 WHERE path_id=1`, 1)
	exec(`BEGIN; UPDATE rollups SET upload=20; DELETE FROM rollups; ROLLBACK`, 1)
	exec(`UPDATE rollups SET device_id='b',bucket_start=3600000,upload=9 WHERE path_id=1`, 2)
	exec(`DELETE FROM rollups WHERE path_id=1`, 1)
	exec(`DELETE FROM rollups`, 0)
}
