package monitor

import (
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"traffic-monitor/internal/replication"
)

const (
	minuteMS               = int64(time.Minute / time.Millisecond)
	defaultUploadInterval  = 2 * time.Minute
	productName            = "Clash Traffic Hub"
	defaultListenAddr      = "127.0.0.1:18080"
	defaultPollInterval    = 15 * time.Second
	aggregateFlushInterval = 10 * time.Minute
	summaryBucketSize      = int64(24 * time.Hour / time.Millisecond)
	hourMS                 = 60 * minuteMS
	defaultRetentionDays   = 7
	// Keep the WAL file bounded between hourly TRUNCATE checkpoints; with high
	// write volume (per-connection deltas) the WAL can otherwise grow
	// to hundreds of MB, which slows every read that must merge it.
	walCheckpointInterval = 5 * time.Minute
)

var isContainerRuntime = func() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

type config struct {
	FlClashProfileID int64
	BackupDir        string
	TLS              *tls.Config
	Access           *accessList
	uploadToken      string
	ListenAddr       string
	MihomoURL        string
	MihomoSecret     string
	DeviceID         string
	HubMode          bool
	UploadURL        string
	UploadInterval   time.Duration
	PollInterval     time.Duration
}

var (
	defaultDeviceID  = ""
	defaultUploadURL = ""
)

func loadConfig() (config, error) {
	interval, err := time.ParseDuration(strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_UPLOAD_INTERVAL")))
	if err != nil {
		interval = defaultUploadInterval
	}
	poll := defaultPollInterval
	if raw := strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_POLL_INTERVAL")); raw != "" {
		poll, err = time.ParseDuration(raw)
		if err != nil || poll < 5*time.Second || poll > time.Minute {
			return config{}, errors.New("TRAFFIC_MONITOR_POLL_INTERVAL 必须在 5s 到 1m 之间")
		}
	}
	hubMode := strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_HUB_MODE"))
	cfg := config{
		BackupDir:      getenv("TRAFFIC_MONITOR_BACKUP_DIR", ""),
		DeviceID:       localDeviceID(getenv("TRAFFIC_MONITOR_DEVICE_ID", defaultDeviceID)),
		HubMode:        hubMode == "1" || strings.EqualFold(hubMode, "true"),
		UploadURL:      strings.TrimRight(getenv("TRAFFIC_MONITOR_UPLOAD_URL", defaultUploadURL), "/"),
		UploadInterval: clampUploadInterval(interval),
		PollInterval:   poll,
		ListenAddr:     getenv("TRAFFIC_MONITOR_LISTEN", defaultListenAddr),
		MihomoURL:      strings.TrimRight(getenv("MIHOMO_URL", ""), "/"),
		MihomoSecret:   getenv("MIHOMO_SECRET", ""),
	}

	if raw := getenv("TRAFFIC_MONITOR_FLCLASH_PROFILE", ""); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if runtime.GOOS != "darwin" || err != nil || id <= 0 {
			return config{}, errors.New("TRAFFIC_MONITOR_FLCLASH_PROFILE 仅支持 macOS 上有效的 FlClash 配置编号")
		}
		cfg.FlClashProfileID = id
	}
	if cfg.BackupDir != "" && !filepath.IsAbs(cfg.BackupDir) {
		return config{}, errors.New("TRAFFIC_MONITOR_BACKUP_DIR 必须使用绝对路径")
	}
	if err := cfg.loadAccessSettings(); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func defaultDatabasePath() string {
	if isContainerRuntime() {
		return "/data/traffic_monitor.db"
	}
	return "./data/traffic_monitor.db"
}

func getenv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func localDeviceID(value string) string {
	return defaultString(replication.NormalizeDeviceID(value), "local")
}

func normalizeDeviceQuery(value string) string {
	return replication.NormalizeDeviceID(value)
}

func clampUploadInterval(interval time.Duration) time.Duration {
	if interval < 10*time.Second {
		return 10 * time.Second
	}
	return min(interval, replication.MaxWait)
}

func uploadIntervalOrDefault(interval time.Duration) time.Duration {
	if interval == 0 {
		return defaultUploadInterval
	}
	return clampUploadInterval(interval)
}
