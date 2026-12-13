package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"traffic-monitor/internal/replication"
)

var errProfileUnavailable = errors.New("当前 FlClash 配置未匹配或没有可用的额度报告")

// 只读取启动时指定的配置，配置名称、地址、编号均不进入上报或日志。
func readFlClash(ctx context.Context, id int64, controller string) (*replication.FlClashUsage, error) {
	u, err := url.Parse(controller)
	if err != nil || !isLoopbackHost(u.Hostname()) || id <= 0 {
		return nil, errProfileUnavailable
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errProfileUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	current := func() bool {
		raw, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "com.follow.clash", "flutter.config").Output()
		var cfg struct {
			ID int64 `json:"currentProfileId"`
		}
		return err == nil && json.Unmarshal(raw, &cfg) == nil && cfg.ID == id
	}
	if !current() {
		return nil, errProfileUnavailable
	}
	path := filepath.Join(home, "Library", "Application Support", "com.follow.clash", "database.sqlite")
	report, err := flClashUsage(ctx, path, id)
	if err != nil || !current() {
		return nil, errProfileUnavailable
	}
	return report, nil
}

func flClashUsage(ctx context.Context, path string, id int64) (*replication.FlClashUsage, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(path) {
		return nil, errProfileUnavailable
	}
	// SQLite URI 的绝对路径须以斜线开头，避免把盘符解析成主机名。
	path = "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_query_only=1&_busy_timeout=1000"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, errProfileUnavailable
	}
	defer db.Close()
	var up, down, total, updated int64
	var expiry sql.NullInt64
	err = db.QueryRowContext(ctx, `SELECT
		json_extract(subscription_info,'$.upload'), json_extract(subscription_info,'$.download'),
		json_extract(subscription_info,'$.total'), json_extract(subscription_info,'$.expire'), last_update_date
		FROM profiles WHERE id=? AND json_type(subscription_info,'$.upload')='integer'
		AND json_type(subscription_info,'$.download')='integer' AND json_type(subscription_info,'$.total')='integer'
		AND COALESCE(json_type(subscription_info,'$.expire'),'null') IN ('integer','null')
		AND typeof(last_update_date)='integer'`, id).Scan(&up, &down, &total, &expiry, &updated)
	if err != nil || up < 0 || down < 0 || up > replication.MaxMinuteBytes-down || updated <= 0 || updated > 253402300799 || expiry.Int64 < 0 || expiry.Int64 > 253402300799 {
		return nil, errProfileUnavailable
	}
	used := up + down
	v := &replication.FlClashUsage{Used: &used, Total: total, Updated: updated * 1000, Expire: expiry.Int64 * 1000}
	if !v.Valid() {
		return nil, errProfileUnavailable
	}
	return v, nil
}
