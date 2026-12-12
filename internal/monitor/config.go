package monitor

import (
	"os"
	"strings"
	"time"
)

const (
	productName            = "Clash Traffic Hub"
	defaultListenAddr      = "127.0.0.1:18080"
	defaultPollInterval    = 5 * time.Second
	aggregateFlushInterval = 10 * time.Minute
	summaryBucketSize      = int64(24 * time.Hour / time.Millisecond)
	summaryBuildInterval   = 10 * time.Minute
	defaultRetentionDays   = 30
	// Keep the WAL file bounded between hourly TRUNCATE checkpoints; with high
	// write volume (5s polls, per-connection deltas) the WAL can otherwise grow
	// to hundreds of MB, which slows every read that must merge it.
	walCheckpointInterval = 5 * time.Minute
)

var isContainerRuntime = func() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

type config struct {
	ListenAddr     string
	MihomoURL      string
	MihomoSecret   string
	DeviceID       string
	HubMode        bool
	UploadURL      string
	UploadInterval time.Duration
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
	hubMode := strings.TrimSpace(os.Getenv("TRAFFIC_MONITOR_HUB_MODE"))
	cfg := config{
		DeviceID:       localDeviceID(getenv("TRAFFIC_MONITOR_DEVICE_ID", defaultDeviceID)),
		HubMode:        hubMode == "1" || strings.EqualFold(hubMode, "true"),
		UploadURL:      strings.TrimRight(getenv("TRAFFIC_MONITOR_UPLOAD_URL", defaultUploadURL), "/"),
		UploadInterval: clampUploadInterval(interval),
		ListenAddr:     getenv("TRAFFIC_MONITOR_LISTEN", defaultListenAddr),
		MihomoURL:      strings.TrimRight(getenv("MIHOMO_URL", ""), "/"),
		MihomoSecret:   getenv("MIHOMO_SECRET", ""),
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
