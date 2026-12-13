package monitor

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const keepSnapshots = 7

type backupStatus struct {
	Running bool   `json:"running"`
	Failed  bool   `json:"failed"`
	Day     string `json:"day"`
}

func (s *service) runBackups(ctx context.Context) {
	for ctx.Err() == nil {
		today := s.currentTime().UTC().Truncate(24 * time.Hour)
		s.mu.Lock()
		s.backup.Running = true
		s.mu.Unlock()
		attempt, cancel := context.WithTimeout(ctx, 15*time.Minute)
		day, err := s.dailyBackup(attempt, today)
		cancel()
		s.mu.Lock()
		s.backup.Running, s.backup.Failed = false, err != nil
		if day != "" {
			s.backup.Day = day
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		delay := today.Add(24 * time.Hour).Sub(s.currentTime())
		if err != nil {
			if day != "" {
				log.Printf("当日备份已完成，部分旧副本无法轮换：%v", err)
			} else {
				log.Printf("自动备份未完成，一小时后重试：%v", err)
				delay = time.Hour
			}
		}
		timer := time.NewTimer(max(time.Minute, delay))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func snapshotDigest(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		hash.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func snapshotURI(path, query string) string {
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: query}
	return u.String()
}

// 校验使用独立只读连接，避免初始化空库，也不会写入副本或为其创建 WAL 文件。
func checkSnapshot(ctx context.Context, path, id string) error {
	db, err := sql.Open("sqlite3", snapshotURI(path, "mode=ro&immutable=1"))
	if err != nil {
		return err
	}
	defer db.Close()
	var version int
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("备份完整性检查未通过")
	}
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	got, err := hubInstance(ctx, db)
	if err != nil {
		return err
	}
	_, parseErr := hex.DecodeString(got)
	if len(got) != 32 || parseErr != nil || id != "" && got != id || version != 5 {
		return errors.New("备份的实例或数据库版本不一致")
	}
	return nil
}

func snapshotName(name string) (day, digest string, ok bool) {
	if len(name) != 10+1+sha256.Size*2+3 || !strings.HasSuffix(name, ".db") || name[10] != '-' {
		return "", "", false
	}
	if _, err := time.Parse(time.DateOnly, name[:10]); err != nil {
		return "", "", false
	}
	sum := name[11 : len(name)-3]
	if _, err := hex.DecodeString(sum); err != nil {
		return "", "", false
	}
	return name[:10], sum, true
}
func verifySnapshot(ctx context.Context, path, id string) error {
	_, expected, ok := snapshotName(filepath.Base(path))
	if !ok {
		return errors.New("无法识别备份文件名")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("备份路径必须指向普通文件")
	}
	sum, err := snapshotDigest(ctx, path)
	if err != nil {
		return err
	}
	if sum != expected {
		return errors.New("备份摘要不匹配，文件保留供核对")
	}
	return checkSnapshot(ctx, path, id)
}

// SQLite 自行获取一致的读快照，刷盘后不持有流量锁。备份内容含本地设置，必须限制访问。
func (s *service) writeSnapshot(ctx context.Context, dir, day, id string) (string, error) {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return "", err
	}
	path := f.Name()
	defer func() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("备份临时文件清理失败：%v", err)
		}
	}()
	if err = f.Close(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = s.flushAggregateEntriesContext(ctx, func(*aggregatedEntry) bool { return true }); err != nil {
		return "", err
	}
	s.maintenanceMu.Lock()
	_, err = s.db.ExecContext(ctx, "VACUUM INTO ?", path)
	s.maintenanceMu.Unlock()
	if err != nil {
		return "", err
	}
	if err = checkSnapshot(ctx, path, id); err != nil {
		return "", err
	}
	f, err = os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return "", err
	}
	sum, err := snapshotDigest(ctx, path)
	if err != nil {
		return "", err
	}
	final := filepath.Join(dir, day+"-"+sum+".db")
	// 同目录硬链接原子发布完整副本，已有文件绝不覆盖。临时名由 defer 移除。
	if err = os.Link(path, final); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		d, err := os.Open(dir)
		if err != nil {
			return "", err
		}
		if err = errors.Join(d.Sync(), d.Close()); err != nil {
			return "", err
		}
	}
	return final, nil
}

func (s *service) dailyBackup(ctx context.Context, when time.Time) (string, error) {
	root := s.cfg.BackupDir
	if !filepath.IsAbs(root) {
		return "", errors.New("未设置绝对备份路径")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	id, err := hubInstance(ctx, s.db)
	if err != nil {
		return "", err
	}
	// 不同实例使用不同目录，避免设备同名时轮换到其他实例的副本。
	identity := sha256.Sum256([]byte(id))
	dir := filepath.Join(root, fmt.Sprintf("cth-%s-%x", localDeviceID(s.deviceID), identity[:8]))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return "", errors.New("请使用仅本账户可访问的独立备份目录")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	day := when.UTC().Format(time.DateOnly)
	var older []string
	done := false
	for _, f := range files {
		date, _, ok := snapshotName(f.Name())
		if !ok || date > day {
			continue
		}
		path := filepath.Join(dir, f.Name())
		if date < day {
			older = append(older, path)
			continue
		}
		if err = verifySnapshot(ctx, path, id); err != nil {
			return "", err
		}
		done = true
	}
	if !done {
		if _, err = s.writeSnapshot(ctx, dir, day, id); err != nil {
			return "", err
		}
	}
	// 只有新副本校验成功后，才处理本实例七份以外的旧副本。保留摘要不符和无法识别的文件。
	if len(older) < keepSnapshots {
		return day, nil
	}
	var issue error
	valid := 1
	for i := len(older) - 1; i >= 0; i-- {
		path := older[i]
		if err = ctx.Err(); err != nil {
			return day, err
		}
		if err = verifySnapshot(ctx, path, id); err != nil {
			if issue == nil {
				issue = err
			}
			continue
		}
		valid++
		if valid > keepSnapshots {
			if err = os.Remove(path); err != nil {
				return day, err
			}
		}
	}
	return day, issue
}
