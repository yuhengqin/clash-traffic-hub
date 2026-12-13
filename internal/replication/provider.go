package replication

import "strings"

// 只复制可展示的订阅字段，不上报订阅地址、节点配置或认证信息。
type ProviderUsage struct {
	Name    string `json:"name"`
	Used    *int64 `json:"usedBytes,omitempty"`
	Total   *int64 `json:"quotaBytes,omitempty"`
	Expire  int64  `json:"expire,omitempty"`
	Updated int64  `json:"updated,omitempty"`
}

// FlClash 本机缓存只取计量数字。未提供用量与真实的零用量必须区分。
type FlClashUsage struct {
	Used    *int64 `json:"usedBytes"`
	Total   int64  `json:"quotaBytes"`
	Expire  int64  `json:"expire,omitempty"`
	Updated int64  `json:"updated"`
}

func (u FlClashUsage) Valid() bool {
	return u.Used != nil && *u.Used >= 0 && *u.Used <= MaxMinuteBytes &&
		u.Total > 0 && u.Total <= MaxMinuteBytes && u.Updated > 0 && u.Updated <= 253402300799999 &&
		u.Expire >= 0 && u.Expire <= 253402300799999
}

type ProviderSnapshot struct {
	Fetched int64           `json:"fetched"`
	Items   []ProviderUsage `json:"items"`
	FlClash *FlClashUsage   `json:"flClash,omitempty"`
}

func (p ProviderSnapshot) Valid() bool {
	if p.Fetched <= 0 || p.Fetched > 253402300799999 || len(p.Items) > 256 || (p.FlClash != nil && !p.FlClash.Valid()) {
		return false
	}
	seen := map[string]bool{}
	for _, v := range p.Items {
		if v.Name == "" || len(v.Name) > 512 || strings.TrimSpace(v.Name) != v.Name || strings.Contains(v.Name, "://") || seen[v.Name] ||
			(v.Used != nil && (*v.Used < 0 || *v.Used > MaxMinuteBytes)) || (v.Total != nil && (*v.Total <= 0 || *v.Total > MaxMinuteBytes)) ||
			v.Expire < 0 || v.Expire > 253402300799999 || v.Updated < 0 || v.Updated > 253402300799999 {
			return false
		}
		seen[v.Name] = true
	}
	return true
}
