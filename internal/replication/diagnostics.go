package replication

import "encoding/hex"

// 仅允许固定状态与数值。诊断永远不传送原始错误、主机地址、文件路径或密钥。
type Health struct {
	ResumeAt      int64  `json:"resumeAt,omitempty"`
	Sampling      string `json:"sampling"`
	LastSample    int64  `json:"lastSample"`
	FilterDirect  bool   `json:"filterDirect"`
	PollMS        int64  `json:"pollMs"`
	DatabaseBytes *int64 `json:"databaseBytes,omitempty"`
	Queued        *int64 `json:"queued,omitempty"`
	Revision      string `json:"revision,omitempty"`
	Modified      bool   `json:"modified,omitempty"`
}

const QueueLimit = 10000

func (h Health) Valid() bool {
	switch h.Sampling {
	case "unconfigured", "waiting", "baseline", "active", "denied", "failed":
	default:
		return false
	}
	if h.Revision != "" {
		if len(h.Revision) != 12 {
			return false
		}
		if _, err := hex.DecodeString(h.Revision); err != nil {
			return false
		}
	}
	return h.ResumeAt >= 0 && h.ResumeAt <= 253402300799999 && h.ResumeAt%minuteMS == 0 && h.LastSample >= 0 && h.LastSample <= 253402300799999 && h.PollMS >= 5000 && h.PollMS <= 60000 &&
		(h.Queued == nil || *h.Queued >= 0 && *h.Queued <= QueueLimit+1) &&
		(h.DatabaseBytes == nil || *h.DatabaseBytes >= 0 && *h.DatabaseBytes <= MaxMinuteBytes)
}
