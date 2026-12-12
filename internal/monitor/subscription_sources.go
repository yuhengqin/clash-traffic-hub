package monitor

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

type observedDevice struct {
	Device       string       `json:"device"`
	Bytes        int64        `json:"bytes"`
	UnknownBytes int64        `json:"unknownBytes"`
	Coverage     string       `json:"coverage"`
	Pending      bool         `json:"pending"`
	Interrupted  bool         `json:"interrupted"`
	Nodes        []usageSlice `json:"nodes"`
	NodeCount    int          `json:"nodeCount"`
}
type subscriptionSources struct {
	Start   int64            `json:"start"`
	Until   int64            `json:"until"`
	Inexact bool             `json:"inexact"`
	Devices []observedDevice `json:"devices"`
}

func unknownOutbound(s string) bool { return s == "" || s == "Unknown" }

func proxyTraffic(outbound string, nodes []string) bool {
	if unknownOutbound(outbound) {
		return false
	}
	excluded := func(node string) bool {
		switch strings.ToUpper(strings.TrimSpace(node)) {
		case directOutboundName, "REJECT", "REJECT-DROP", "PASS":
			return true
		}
		return false
	}
	if excluded(outbound) {
		return false
	}
	for _, node := range nodes {
		if excluded(node) {
			return false
		}
	}
	return true
}

// 按设备和出口保留真实的订阅链。一次连接经过多个来源也只计一次，不能把
// 同名节点、策略组或目前选中的订阅当作历史流量归属的证据。
func (s *service) handleSubscriptionSources(r *http.Request) trafficResult {
	ctx := r.Context()
	at := s.currentTime()
	now := at.UnixMilli()
	start := time.Date(at.Year(), at.Month(), at.Day()-29, 0, 0, 0, 0, at.Location()).UnixMilli()
	failure := trafficResult{500, errors.New("无法读取设备代理用量，请刷新重试")}
	q, err := s.readTraffic(ctx, start, now, nil)
	if err != nil {
		return failure
	}
	defer q.tx.Rollback()
	usage, err := q.subscriptionSources(ctx, start, now+1)
	if err != nil {
		return failure
	}
	return trafficResult{200, usage}
}

func (q *trafficSnapshot) subscriptionSources(ctx context.Context, start, until int64) (subscriptionSources, error) {
	out := subscriptionSources{Start: start, Until: until, Devices: []observedDevice{}}
	cov, err := q.observedRange(ctx, start, until-1, "")
	if err != nil {
		return out, err
	}
	gaps, err := q.interruptions(ctx, start, until, "")
	if err != nil {
		return out, err
	}
	type accumulator struct {
		observedDevice
		nodes map[usageKey]int64
	}
	devices := map[string]*accumulator{}
	device := func(id string) *accumulator {
		if devices[id] == nil {
			devices[id] = &accumulator{observedDevice: observedDevice{Device: id, Nodes: []usageSlice{}}, nodes: map[usageKey]int64{}}
		}
		return devices[id]
	}
	for id, hours := range cov {
		d := device(id)
		d.Coverage = coverage{id: hours}.status(start, until, q.limits.Day)
	}
	selection, err := q.walkPaths(ctx, start, until-1, 0, 0, "", nil, func(e aggregatedEntry, _ bool) error {
		n := e.Upload + e.Download
		if n == 0 {
			return nil
		}
		d := device(e.DeviceID)
		route := q.route(e.Chains)
		if !proxyTraffic(e.Outbound, route.Nodes) {
			if unknownOutbound(e.Outbound) {
				d.UnknownBytes += n
			}
			return nil
		}
		d.Bytes += n
		d.nodes[outletKey(e, route)] += n
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Inexact = len(selection.missing) > 0
	for id, d := range devices {
		if d.Coverage == "unobserved" && d.Bytes == 0 && d.UnknownBytes == 0 {
			continue
		}
		d.Pending, err = q.awaitingUpload(ctx, id)
		if err != nil {
			return out, err
		}
		d.Interrupted = gaps[id]
		for key, n := range d.nodes {
			d.Nodes = append(d.Nodes, key.row(n))
		}
		d.NodeCount = len(d.Nodes)
		d.Nodes = topUsage(d.Nodes)
		out.Devices = append(out.Devices, d.observedDevice)
	}
	sort.Slice(out.Devices, func(i, j int) bool {
		if out.Devices[i].Bytes != out.Devices[j].Bytes {
			return out.Devices[i].Bytes > out.Devices[j].Bytes
		}
		return out.Devices[i].Device < out.Devices[j].Device
	})
	return out, nil
}
