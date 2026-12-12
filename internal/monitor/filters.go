package monitor

import (
	"fmt"
	"strings"
)

func aggregateEntryOverlapsRange(entry aggregatedEntry, start, end int64) bool {
	return entry.BucketEnd > start && entry.BucketStart <= end
}

// 条件只由内部列名和绑定值组成。数据库与尚未刷盘的分钟共用同一组条件，
// 同一项中的多值取并集，各项之间取交集，排除作用于该项的整个集合。
type pathTerm struct {
	column          string
	values          []string
	suffix, exclude bool
}
type pathFilter []pathTerm

func equal(column, value string) pathTerm { return pathTerm{column: column, values: []string{value}} }

func (f pathFilter) match(e aggregatedEntry) bool {
	for _, term := range f {
		actual := aggregateEntryFieldValue(e, term.column)
		matched := false
		for _, v := range term.values {
			if actual == v || term.suffix && strings.HasSuffix(actual, "."+v) {
				matched = true
				break
			}
		}
		if matched == term.exclude {
			return false
		}
	}
	return true
}

func (f pathFilter) sql(device []string) (string, []any) {
	var clauses []string
	var args []any
	if id := specificDevice(device); id != "" {
		clauses = append(clauses, "device_id = ?")
		args = append(args, id)
	}
	for _, term := range f {
		var parts []string
		for _, v := range term.values {
			parts = append(parts, term.column+" = ?")
			args = append(args, v)
			if term.suffix {
				// 用字面后缀，不让域名中的下划线或百分号成为 SQL 通配符。
				parts = append(parts, "substr("+term.column+",-length(?)) = ?")
				args = append(args, "."+v, "."+v)
			}
		}
		clause := strings.Join(parts, " OR ")
		if len(parts) > 1 {
			clause = "(" + clause + ")"
		}
		if term.exclude {
			clause = "NOT (" + clause + ")"
		}
		clauses = append(clauses, clause)
	}
	return strings.Join(clauses, " AND "), args
}

func (s *service) hostTerm(host string) pathTerm {
	t := equal("host", host)
	t.suffix = s.currentDomainGroupingEnabled()
	return t
}

func aggregateEntryFieldValue(entry aggregatedEntry, column string) string {
	switch column {
	case "device_id":
		return entry.DeviceID
	case "source_ip":
		return entry.SourceIP
	case "host":
		return entry.Host
	case "destination_ip":
		return entry.DestinationIP
	case "process":
		return entry.Process
	case "outbound":
		return entry.Outbound
	case "chains":
		return entry.Chains
	case "rule_group":
		return entry.RuleGroup
	default:
		return ""
	}
}

func dimensionColumn(dimension string) (string, error) {
	switch dimension {
	case "device":
		return "device_id", nil
	case "sourceIP":
		return "source_ip", nil
	case "host":
		return "host", nil
	case "process":
		return "process", nil
	case "outbound":
		return "outbound", nil
	case "rule":
		return "rule_group", nil
	default:
		return "", fmt.Errorf("unsupported dimension %q", dimension)
	}
}

func specificDevice(device []string) string {
	if len(device) == 0 || device[0] == "all" {
		return ""
	}
	return device[0]
}

func (s *service) includesLocalDevice(devices []string) bool {
	device := specificDevice(devices)
	return device == "" || device == localDeviceID(s.deviceID)
}
