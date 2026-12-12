package storage

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mattn/go-sqlite3"
)

func IsBusyOrLocked(err error) bool {
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code == sqlite3.ErrBusy || sqliteErr.Code == sqlite3.ErrLocked
	}
	return false
}

func Open(path, deviceID string) (*sql.DB, error) {
	return openDatabase(path, deviceID, false)
}

// OpenHub defers summary recovery to the background worker.
func OpenHub(path, deviceID string) (*sql.DB, error) {
	return openDatabase(path, deviceID, true)
}

func openDatabase(path, deviceID string, deferSummaries bool) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}

	if err := initialize(db, deviceID); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化流量数据库失败: %w", err)
	}
	if !deferSummaries {
		if err := BackfillSummary(db, time.Now().UnixMilli()); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

//go:embed schema.sql
var schema string

// 仅空库能初始化。普通启动不迁移、清空或重放任何旧库。
func initialize(db *sql.DB, deviceID string) error {
	var version int
	var populated bool
	if err := db.QueryRow(`SELECT user_version, EXISTS(SELECT 1 FROM sqlite_master)
		FROM pragma_user_version`).Scan(&version, &populated); err != nil {
		return err
	}
	fresh := version == 0 && !populated
	if !fresh && version != 4 {
		return fmt.Errorf("不支持数据库版本 %d，请使用空数据目录或版本 4 的数据库，原数据已保留", version)
	}
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000"); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if fresh {
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO devices(device_id, display_name) VALUES (?, ?)
		ON CONFLICT(device_id) DO NOTHING`, deviceID, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

const (
	minuteMS          = int64(time.Minute / time.Millisecond)
	summaryBucketSize = int64(24 * time.Hour / time.Millisecond)
)

const CursorPrefix = "upload_last_synced_ver:"

func CursorKey(device string) string { return CursorPrefix + device }
