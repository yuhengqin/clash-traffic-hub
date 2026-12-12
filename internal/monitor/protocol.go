package monitor

import (
	"strings"
	"time"
)

const (
	minuteMS              = int64(time.Minute / time.Millisecond)
	defaultUploadInterval = time.Minute
	uploadBatchSize       = 500
	uploadCursorKey       = "upload_last_synced_ver"
)

func normalizeDeviceID(value string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(value)))
}

func localDeviceID(value string) string {
	return defaultString(normalizeDeviceID(value), "local")
}

func normalizeDeviceQuery(value string) string {
	return normalizeDeviceID(value)
}

func clampUploadInterval(interval time.Duration) time.Duration {
	if interval < 10*time.Second {
		return 10 * time.Second
	}
	return interval
}

func uploadIntervalOrDefault(interval time.Duration) time.Duration {
	if interval == 0 {
		return defaultUploadInterval
	}
	return clampUploadInterval(interval)
}

type syncBucket struct {
	BucketStart      int64  `json:"bucketStart"`
	AgentBucketStart int64  `json:"agentBucketStart,omitempty"`
	BucketEnd        int64  `json:"bucketEnd"`
	SourceIP         string `json:"sourceIP"`
	Host             string `json:"host"`
	DestinationIP    string `json:"destinationIP"`
	Process          string `json:"process"`
	Outbound         string `json:"outbound"`
	Chains           string `json:"chains"`
	RuleGroup        string `json:"ruleGroup"`
	Upload           int64  `json:"upload"`
	Download         int64  `json:"download"`
	Count            int64  `json:"count"`
}

type ingestPayload struct {
	DeviceID       string       `json:"deviceId"`
	DisplayName    string       `json:"displayName"`
	ClientSentAtMS int64        `json:"clientSentAtMs"`
	ClockOffsetMS  int64        `json:"clockOffsetMs"`
	Buckets        []syncBucket `json:"buckets"`
}

type ingestResult struct {
	OK           bool  `json:"ok"`
	Accepted     int   `json:"accepted"`
	ServerTimeMS int64 `json:"serverTimeMs"`
}

type deviceInfo struct {
	DeviceID          string `json:"deviceId"`
	DisplayName       string `json:"displayName"`
	IsLocal           bool   `json:"isLocal"`
	LastSeenAt        int64  `json:"lastSeenAt"`
	LastUploadAt      int64  `json:"lastUploadAt"`
	LastClockOffsetMS int64  `json:"lastClockOffsetMs"`
	LastBucketEnd     int64  `json:"lastBucketEnd"`
}

type devicesResponse struct {
	HubMode       bool         `json:"hubMode"`
	LocalDeviceID string       `json:"localDeviceId"`
	Devices       []deviceInfo `json:"devices"`
}
