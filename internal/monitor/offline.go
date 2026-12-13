package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"traffic-monitor/internal/storage"
)

// 离线命令永远不会启动控制器采集、托盘、HTTP 监听或上传。
func offlineCommand(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("直接启动服务，或离线运行 verify-backup <副本文件> / restore-backup <副本文件> <新目录>")
		return nil
	}
	if len(args) < 2 || len(args) > 3 || !(len(args) == 2 && args[0] == "verify-backup" || len(args) == 3 && args[0] == "restore-backup") {
		return errors.New("请使用 verify-backup <副本文件> 或 restore-backup <副本文件> <新目录>")
	}
	path, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err = verifySnapshot(ctx, path, ""); err != nil {
		return fmt.Errorf("校验副本失败：%w", err)
	}
	if args[0] == "verify-backup" {
		fmt.Println("副本摘要和数据库检查通过")
		return nil
	}
	dir, err := filepath.Abs(args[2])
	if err != nil {
		return err
	}
	if err = restoreSnapshot(ctx, path, dir); err != nil {
		return fmt.Errorf("恢复到新目录失败：%w", err)
	}
	fmt.Println("已恢复到新目录。自动切换与恢复已暂停，服务未启动。")
	return nil
}

func restoreSnapshot(ctx context.Context, source, dir string) error {
	// 必须是全新的目录，不能让旧的 WAL 或共享内存文件与新库混用。
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	temp := filepath.Join(dir, filepath.Base(source))
	f, err := os.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("清理恢复临时文件失败：%v", err)
		}
	}()
	_, err = io.Copy(f, input)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	// 重新验证复制后的内容，避免源文件在校验后、复制前发生变化。
	if err = verifySnapshot(ctx, temp, ""); err != nil {
		return err
	}
	if err = prepareRestoredDatabase(ctx, temp); err != nil {
		return err
	}
	if err = checkSnapshot(ctx, temp, ""); err != nil {
		return err
	}
	return os.Link(temp, filepath.Join(dir, "traffic_monitor.db"))
}

func prepareRestoredDatabase(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite3", snapshotURI(path, "mode=rw"))
	if err != nil {
		return err
	}
	defer db.Close()
	var mode string
	if err = db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return errors.New("无法生成独立数据库文件")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 保留历史上报代次和去重收据。新采集使用独立代次，允许校正过的时钟再次经过同一原始分钟。
	if err := storage.FreezeUploads(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE app_settings SET value=lower(hex(randomblob(16))) WHERE key='hub_instance_id';
 DELETE FROM app_settings WHERE key GLOB 'upload_hub_id:*';
 UPDATE app_settings SET value='0' WHERE key IN ('auto_switch_enabled','auto_restore_enabled');
 DELETE FROM auto_restore_sessions;
 INSERT INTO app_settings VALUES('restored_capture_from','pending') ON CONFLICT(key) DO UPDATE SET value='pending';`); err != nil {
		return err
	}
	return tx.Commit()
}

// 回滚 Agent 时必须保留历史上报代次以去重，但不能在同一原始分钟上另起一条累计序列。
// 首次启动确定下一完整分钟作为下界并持久化，避免重启后重复延迟。
func loadCaptureFloor(db *sql.DB, now time.Time) (int64, error) {
	var value string
	err := db.QueryRow("SELECT value FROM app_settings WHERE key='restored_capture_from'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if value == "pending" {
		var last int64
		if err := db.QueryRow("SELECT COALESCE(MAX(last_minute),0) FROM upload_epochs").Scan(&last); err != nil {
			return 0, err
		}
		// 不能直接改写备份那一分钟的本地累计行。
		at := max(now.Truncate(time.Minute).UnixMilli(), last) + minuteMS
		_, err := db.Exec("UPDATE app_settings SET value=? WHERE key='restored_capture_from'", strconv.FormatInt(at, 10))
		return at, err
	}
	floor, err := strconv.ParseInt(value, 10, 64)
	if err != nil || floor <= 0 || floor%minuteMS != 0 {
		return 0, errors.New("恢复后的采集起点无效")
	}
	return floor, nil
}
