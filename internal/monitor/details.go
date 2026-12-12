package monitor

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"
)

func (s *service) queryConnectionDetails(ctx context.Context, dimension, primary, secondary string, start, end int64, device ...string) ([]connectionDetail, error) {
	q, err := s.readTraffic(ctx, start, end, device)
	if err != nil {
		return nil, err
	}
	defer q.tx.Rollback()

	if start < q.limits.Minute {
		return nil, fmt.Errorf("部分时段的连接明细已过期，请缩短查询范围")
	}
	filter, args, err := detailFilter(dimension, primary, secondary)
	if err != nil {
		return nil, err
	}
	if dimension == "host" && s.currentDomainGroupingEnabled() {
		if net.ParseIP(primary) != nil {
			filter = "host = ?"
			args = []any{secondary}
		} else if net.ParseIP(secondary) == nil {
			// secondary is a raw subdomain — show all source IPs for that host
			filter = "host = ?"
			args = []any{secondary}
		} else {
			hostFilter, hostArgs := s.hostFilterArgs(primary)
			filter = hostFilter + " AND source_ip = ?"
			args = append(hostArgs, secondary)
		}
	}

	sqlFilter, sqlArgs := deviceFilter(device, filter, args)
	rows, err := q.tx.QueryContext(ctx, `
		SELECT device_id, destination_ip,
		       source_ip,
		       process,
		       outbound,
		       chains, rule_group,
		       COALESCE(SUM(upload), 0) AS upload,
		       COALESCE(SUM(download), 0) AS download,
		       COALESCE(SUM(upload + download), 0) AS total,
		       COALESCE(SUM(count), 0) AS count
		FROM traffic_aggregated
		WHERE bucket_end > ? AND bucket_start BETWEEN ? AND ?
		  AND `+sqlFilter+`
		GROUP BY device_id, destination_ip, source_ip, process, outbound, chains, rule_group
	`, append([]any{start, start - minuteMS + 1, end}, sqlArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	merged := make(map[string]*connectionDetail)
	for rows.Next() {
		var (
			item      connectionDetail
			chainsRaw string
		)
		if err := rows.Scan(
			&item.DeviceID, &item.DestinationIP,
			&item.SourceIP,
			&item.Process,
			&item.Outbound,
			&chainsRaw, &item.RuleGroup,
			&item.Upload,
			&item.Download,
			&item.Total,
			&item.Count,
		); err != nil {
			return nil, err
		}
		route := decodeRoute(chainsRaw)
		item.Chains, item.Providers = sanitizeChains(route.Nodes), route.Providers
		mergeConnectionDetailRows(merged, []connectionDetail{item})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	mergeConnectionDetailRows(merged, q.queryConnectionDetailsFromBuffer(filter, args))
	return sortedConnectionDetailRows(merged), nil
}

func (q *trafficSnapshot) queryConnectionDetailsFromBuffer(filter string, args []any) []connectionDetail {
	merged := make(map[string]*connectionDetail)
	for _, entry := range q.entries {
		if !matchesAggregateEntryFilters(entry, filter, args) {
			continue
		}
		route := decodeRoute(entry.Chains)
		item := connectionDetail{
			Providers: route.Providers, RuleGroup: entry.RuleGroup,
			DeviceID:      entry.DeviceID,
			DestinationIP: entry.DestinationIP,
			SourceIP:      entry.SourceIP,
			Process:       entry.Process,
			Outbound:      entry.Outbound,
			Chains:        sanitizeChains(route.Nodes),
			Upload:        entry.Upload,
			Download:      entry.Download,
			Total:         entry.Upload + entry.Download,
			Count:         entry.Count,
		}
		mergeConnectionDetailRows(merged, []connectionDetail{item})
	}

	return sortedConnectionDetailRows(merged)
}

func mergeConnectionDetailRows(target map[string]*connectionDetail, items []connectionDetail) {
	for _, item := range items {
		key := connectionDetailKey(item)
		existing, ok := target[key]
		if !ok {
			copyItem := item
			target[key] = &copyItem
			continue
		}
		existing.Upload += item.Upload
		existing.Download += item.Download
		existing.Total += item.Total
		existing.Count += item.Count
	}
}

func sortedConnectionDetailRows(items map[string]*connectionDetail) []connectionDetail {
	results := make([]connectionDetail, 0, len(items))
	for _, item := range items {
		results = append(results, *item)
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Total == results[j].Total {
			if results[i].DeviceID != results[j].DeviceID {
				return results[i].DeviceID < results[j].DeviceID
			}
			if results[i].DestinationIP == results[j].DestinationIP {
				if results[i].SourceIP == results[j].SourceIP {
					if results[i].Process != results[j].Process {
						return results[i].Process < results[j].Process
					}
					return connectionDetailKey(results[i]) < connectionDetailKey(results[j])
				}
				return results[i].SourceIP < results[j].SourceIP
			}
			return results[i].DestinationIP < results[j].DestinationIP
		}
		return results[i].Total > results[j].Total
	})
	return results
}

func connectionDetailKey(item connectionDetail) string {
	return strings.Join([]string{
		item.DeviceID, item.DestinationIP,
		item.SourceIP,
		item.Process,
		item.Outbound,
		strings.Join(item.Chains, "\x1f"), strings.Join(item.Providers, "\x1f"), item.RuleGroup,
	}, "\x00")
}

func detailFilter(dimension, primary, secondary string) (string, []any, error) {
	switch dimension {
	case "device":
		return "device_id = ? AND host = ?", []any{primary, secondary}, nil
	case "sourceIP":
		return "source_ip = ? AND host = ?", []any{primary, secondary}, nil
	case "host":
		return "host = ? AND source_ip = ?", []any{primary, secondary}, nil
	case "outbound":
		return "outbound = ? AND host = ?", []any{primary, secondary}, nil
	case "process":
		return "process = ? AND host = ?", []any{primary, secondary}, nil
	case "rule":
		return "rule_group = ? AND host = ?", []any{primary, secondary}, nil
	default:
		return "", nil, fmt.Errorf("unsupported dimension %q", dimension)
	}
}
