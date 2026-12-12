// Package replication 负责 Hub 与 Agent 共用的上报协议、时钟和在线状态规则。
package replication

import (
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"
)

const (
	ProtocolVersion = 4
	minuteMS        = int64(time.Minute / time.Millisecond)
	BatchSize       = 500
)

func NormalizeDeviceID(value string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(value)))
}

type Bucket struct {
	BucketStart      int64  `json:"bucketStart"`
	AgentBucketStart int64  `json:"agentBucketStart"`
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

type Batch struct {
	ProtocolVersion int      `json:"protocolVersion"`
	Epoch           string   `json:"epoch"`
	HubID           string   `json:"hubId"`
	HeartbeatMS     int64    `json:"heartbeatMs,omitempty"`
	More            bool     `json:"more,omitempty"`
	DeviceID        string   `json:"deviceId"`
	DisplayName     string   `json:"displayName"`
	ClientSentAtMS  int64    `json:"clientSentAtMs"`
	ClockOffsetMS   int64    `json:"clockOffsetMs"`
	Buckets         []Bucket `json:"buckets"`
}

type Ack struct {
	ProtocolVersion int    `json:"protocolVersion"`
	Epoch           string `json:"epoch"`
	HubID           string `json:"hubId"`
	Watching        bool   `json:"watching"`
	OK              bool   `json:"ok"`
	Accepted        int    `json:"accepted"`
	ServerTimeMS    int64  `json:"serverTimeMs"`
}

func (a Ack) Confirms(batch Batch) bool {
	return a.OK && a.ProtocolVersion == ProtocolVersion && batch.ProtocolVersion == ProtocolVersion &&
		a.Epoch != "" && a.Epoch == batch.Epoch && a.HubID != "" && a.HubID == batch.HubID && a.Accepted == len(batch.Buckets)
}

type HubTime struct {
	ProtocolVersion int    `json:"protocolVersion"`
	ServerTimeMS    int64  `json:"serverTimeMs"`
	WaitMS          int64  `json:"waitMs"`
	HubID           string `json:"hubId"`
}

func (b Batch) Validate(local string) error {
	if b.DeviceID == "" || b.DeviceID == "all" || b.DeviceID == local || NormalizeDeviceID(b.DeviceID) != b.DeviceID {
		return errors.New("invalid deviceId")
	}
	if b.ProtocolVersion != ProtocolVersion || b.HubID == "" {
		return errors.New("unsupported upload protocol or missing hubId")
	}
	if len(b.Epoch) != 32 || strings.ToLower(b.Epoch) != b.Epoch {
		return errors.New("invalid upload epoch")
	}
	if _, err := hex.DecodeString(b.Epoch); err != nil {
		return errors.New("invalid upload epoch")
	}
	if len(b.Buckets) > BatchSize {
		return errors.New("upload batch too large")
	}
	if b.HeartbeatMS < 0 || b.HeartbeatMS > MaxWait.Milliseconds() {
		return errors.New("invalid heartbeat")
	}
	for _, row := range b.Buckets {
		if row.BucketStart <= 0 || row.BucketStart > math.MaxInt64-24*60*minuteMS ||
			row.BucketEnd != row.BucketStart+minuteMS || row.Upload < 0 || row.Download < 0 || row.Count < 0 ||
			row.AgentBucketStart <= 0 || row.AgentBucketStart%minuteMS != 0 || row.BucketStart%minuteMS != 0 ||
			strings.TrimSpace(row.RuleGroup) == "" {
			return errors.New("invalid traffic bucket")
		}
	}
	return nil
}

// Offset 扣除 Hub 的等待时间，只采用往返时间小于两秒的样本。
func (h HubTime) Offset(sent, received, previous int64) int64 {
	rtt := received - sent - h.WaitMS
	if rtt < -2 || rtt >= 2000 {
		return previous
	}
	return h.ServerTimeMS - (received - max(int64(0), rtt)/2)
}

func MinuteShift(offsetMS int64) int64 {
	return int64(math.Round(float64(offsetMS)/float64(minuteMS))) * minuteMS
}

func Status(nowMS, lastSeenMS, heartbeatMS int64) string {
	if lastSeenMS <= 0 {
		return "waiting"
	}
	if nowMS-lastSeenMS > max((5*time.Minute).Milliseconds(), heartbeatMS*2+30000) {
		return "offline"
	}
	return "online"
}
