package monitor

import (
	"fmt"
	"strings"
)

func aggregateEntryOverlapsRange(entry aggregatedEntry, start, end int64) bool {
	return entry.BucketEnd > start && entry.BucketStart <= end
}

func matchesAggregateEntryFilters(entry aggregatedEntry, filter string, args []any) bool {
	if filter == "" {
		return true
	}

	clauses := strings.Split(filter, " AND ")
	argIdx := 0
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if argIdx >= len(args) {
			return false
		}
		// Handle compound clause: (col = ? OR col LIKE ?)
		// Used for normalized-host LIKE expansion. Consumes 2 args.
		if strings.HasPrefix(clause, "(") && strings.HasSuffix(clause, ")") {
			if argIdx+1 >= len(args) {
				return false
			}
			inner := clause[1 : len(clause)-1]
			parts := strings.SplitN(inner, " OR ", 2)
			if len(parts) != 2 {
				return false
			}
			col := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[0]), "= ?"))
			col = strings.TrimSpace(strings.TrimSuffix(col, " = ?"))
			fieldVal := aggregateEntryFieldValue(entry, col)
			exactVal := fmt.Sprint(args[argIdx])
			likePattern := fmt.Sprint(args[argIdx+1])
			if fieldVal != exactVal && !matchesLikePattern(fieldVal, likePattern) {
				return false
			}
			argIdx += 2
			continue
		}
		// Handle simple clause: col = ?
		column := strings.TrimSpace(strings.TrimSuffix(clause, "= ?"))
		column = strings.TrimSpace(strings.TrimSuffix(column, " = ?"))
		if column == "" {
			return false
		}
		if aggregateEntryFieldValue(entry, column) != fmt.Sprint(args[argIdx]) {
			return false
		}
		argIdx++
	}

	return argIdx == len(args)
}

// matchesLikePattern matches the "%.suffix" pattern (prefix wildcard only).
func matchesLikePattern(value, pattern string) bool {
	if strings.HasPrefix(pattern, "%.") {
		return strings.HasSuffix(value, pattern[1:])
	}
	return value == pattern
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

func deviceFilter(device []string, filter string, args []any) (string, []any) {
	id := specificDevice(device)
	if id == "" {
		return filter, args
	}
	if filter != "" {
		filter = " AND " + filter
	}
	return "device_id = ?" + filter, append([]any{id}, args...)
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
