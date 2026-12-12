package storage

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

func TestRejectFutureDatabaseBeforeSchemaChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(path, "device"); err == nil {
		opened.Close()
		t.Fatal("accepted unsupported schema")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected schema changes: %d, %v", count, err)
	}
}

func TestHubIDStableAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	readID := func(file string) string {
		t.Helper()
		db, err := Open(filepath.Join(dir, file), "hub")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var id string
		if err := db.QueryRow("SELECT value FROM app_settings WHERE key='hub_instance_id'").Scan(&id); err != nil || id == "" {
			t.Fatalf("missing instance id: %v", err)
		}
		return id
	}
	id := readID("hub.db")
	if readID("hub.db") != id || readID("replacement.db") == id {
		t.Fatal("Hub identity must follow the database")
	}
}

func TestRejectExistingOldDatabaseWithoutWrites(t *testing.T) {
	for _, version := range []int{0, 1, 2, 3} {
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			db, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`CREATE TABLE traffic_logs (upload INTEGER);
				INSERT INTO traffic_logs VALUES (120);
				PRAGMA user_version=` + strconv.Itoa(version)); err != nil {
				t.Fatal(err)
			}
			for _, open := range []func(string, string) (*sql.DB, error){Open, OpenHub} {
				if opened, err := open(path, "mac"); err == nil {
					opened.Close()
					t.Fatal("accepted old traffic database")
				}
			}
			var gotVersion, tables, upload int
			var mode string
			err = db.QueryRow(`SELECT user_version, journal_mode,
				(SELECT COUNT(*) FROM sqlite_master), (SELECT SUM(upload) FROM traffic_logs)
				FROM pragma_user_version, pragma_journal_mode`).Scan(&gotVersion, &mode, &tables, &upload)
			if err != nil || gotVersion != version || mode != "delete" || tables != 1 || upload != 120 {
				t.Fatalf("old database changed: %d %s %d %d (%v)", gotVersion, mode, tables, upload, err)
			}
		})
	}
}
