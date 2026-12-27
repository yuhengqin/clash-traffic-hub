package monitor

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"traffic-monitor/internal/replication"
)

var errMeterLimit = errors.New("本分钟的计数超出可精确计量范围")
var errMeterOrder = errors.New("同一原始分钟的采样计数互相矛盾")

// 采集由 controlMu 串行调用，刷盘只能移动这两部分值，不能改变其合计。
func (s *service) meterUsage(ctx context.Context, at int64) (replication.Meter, error) {
	s.trafficMu.RLock()
	defer s.trafficMu.RUnlock()
	var m replication.Meter
	err := s.db.QueryRowContext(ctx, `SELECT controller_up,controller_down,linked_up,linked_down FROM meter_minutes
 WHERE bucket_start=? AND device_id=? AND origin=0`, at, localDeviceID(s.deviceID)).Scan(&m.ControllerUp, &m.ControllerDown, &m.LinkedUp, &m.LinkedDown)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return m, err
	}
	m.Add(s.meters[at])
	return m, nil
}

// 本机刷盘传入增量，Hub 接收同一原始分钟的累计快照，两者共用事务和落点。
func storeMeter(tx *sql.Tx, device string, start, origin, ver int64, needsAck bool, m replication.Meter) error {
	const insert = `INSERT INTO meter_minutes VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(bucket_start,device_id,origin) DO UPDATE SET `
	const local = `sync_ver=excluded.sync_ver, needs_ack=max(needs_ack,excluded.needs_ack),
 controller_up=controller_up+excluded.controller_up,
 controller_down=controller_down+excluded.controller_down,
 linked_up=linked_up+excluded.linked_up,
 linked_down=linked_down+excluded.linked_down,
 direct_up=direct_up+excluded.direct_up,
 direct_down=direct_down+excluded.direct_down,
 unknown_up=unknown_up+excluded.unknown_up,
 unknown_down=unknown_down+excluded.unknown_down,
 filtered_up=filtered_up+excluded.filtered_up,
 filtered_down=filtered_down+excluded.filtered_down,
 samples=samples+excluded.samples,
 resets=resets+excluded.resets,
 gaps=gaps+excluded.gaps`
	if origin != 0 {
		prev, err := readMeterRow(tx.QueryRow(meterSelect+" WHERE bucket_start=? AND device_id=? AND origin=?", start, device, origin))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, stale := prev.Delta(m); prev == m || stale {
				return nil
			}
			delta, valid := m.Delta(prev)
			if !valid {
				return errMeterOrder
			}
			m = delta
		}
	}
	_, err := tx.Exec(insert+local, start, device, origin, ver, needsAck, m.ControllerUp, m.ControllerDown, m.LinkedUp, m.LinkedDown, m.DirectUp, m.DirectDown, m.UnknownUp, m.UnknownDown, m.FilteredUp, m.FilteredDown, m.Samples, m.Resets, m.Gaps)
	return err
}

const meterSelect = `SELECT controller_up,controller_down,linked_up,linked_down,direct_up,direct_down,unknown_up,unknown_down,filtered_up,filtered_down,samples,resets,gaps FROM meter_minutes`

func readMeterRow(row *sql.Row) (replication.Meter, error) {
	var m replication.Meter
	err := row.Scan(&m.ControllerUp, &m.ControllerDown, &m.LinkedUp, &m.LinkedDown, &m.DirectUp, &m.DirectDown, &m.UnknownUp, &m.UnknownDown, &m.FilteredUp, &m.FilteredDown, &m.Samples, &m.Resets, &m.Gaps)
	return m, err
}
func readMeter(ctx context.Context, tx *sql.Tx, device string, version int64) (*replication.Meter, error) {
	m, err := readMeterRow(tx.QueryRowContext(ctx, meterSelect+" WHERE device_id=? AND sync_ver=? AND sync_ver>0", device, version))
	return &m, err
}

type deviceMeter struct {
	DeviceID string `json:"deviceId"`
	replication.Meter
	Minutes      int64 `json:"minutes"`
	Expected     int64 `json:"expected"`
	First        int64 `json:"firstMinute"`
	Last         int64 `json:"lastMinute"`
	ResidualUp   int64 `json:"residualUp"`
	ResidualDown int64 `json:"residualDown"`
}
type meterResult struct {
	Devices []deviceMeter `json:"devices"`
	Expired bool          `json:"expired"`
	Days    []meterPeriod `json:"days,omitempty"`
	Peaks   []meterPeriod `json:"peaks,omitempty"`
}

func (s *service) handleMeter(r *http.Request) trafficResult {
	start, end, err := parseTimeRange(r)
	id := r.URL.Query().Get("device")
	if id == "all" {
		id = ""
	}
	loc, zoneErr := queryZone(r.URL.Query().Get("zone"))
	if err != nil || zoneErr != nil || loc != nil && id == "" || end-start > 1462*summaryBucketSize || id != normalizeDeviceQuery(id) {
		return trafficResult{400, errors.New("请检查设备和对账时段")}
	}
	end = min(end, s.currentTime().UnixMilli())
	if end < start {
		return trafficResult{200, meterResult{Devices: []deviceMeter{}}}
	}
	res, err := s.readMeterRange(r.Context(), id, start, end, loc)
	if err != nil {
		return trafficResult{500, errors.New("无法读取计量数据，请重试")}
	}
	return trafficResult{200, res}
}

func (s *service) meterRange(ctx context.Context, id string, start, end int64) (meterResult, error) {
	return s.readMeterRange(ctx, id, start, end, nil)
}

func (s *service) readMeterRange(ctx context.Context, id string, start, end int64, loc *time.Location) (meterResult, error) {
	var res = meterResult{Devices: []deviceMeter{}}
	s.trafficMu.RLock()
	q, err := s.readTrafficLocked(ctx, start, end, []string{id})
	if err != nil {
		s.trafficMu.RUnlock()
		return res, err
	}
	defer q.tx.Rollback()
	res.Expired = start < q.limits.Day
	original := start / minuteMS * minuteMS
	lo := max(original, q.limits.Day)
	pending := map[int64]replication.Meter{}
	if id == "" || id == q.local {
		for at, m := range s.meters {
			if at >= lo && at <= end {
				pending[at] = m
			}
		}
	}
	s.trafficMu.RUnlock()

	// COUNT(DISTINCT) 合并校时后相撞的覆盖分钟，字节仍按各原始分钟独立累计。
	rows, err := q.tx.QueryContext(ctx, `SELECT d.device_id,COUNT(DISTINCT m.bucket_start),COALESCE(MIN(m.bucket_start),0),COALESCE(MAX(m.bucket_start),0),
 COALESCE(SUM(m.controller_up),0),
 COALESCE(SUM(m.controller_down),0),
 COALESCE(SUM(m.linked_up),0),
 COALESCE(SUM(m.linked_down),0),
 COALESCE(SUM(m.direct_up),0),
 COALESCE(SUM(m.direct_down),0),
 COALESCE(SUM(m.unknown_up),0),
 COALESCE(SUM(m.unknown_down),0),
 COALESCE(SUM(m.filtered_up),0),
 COALESCE(SUM(m.filtered_down),0),
 COALESCE(SUM(m.samples),0),
 COALESCE(SUM(m.resets),0),
 COALESCE(SUM(m.gaps),0)
 FROM devices d LEFT JOIN meter_minutes m ON m.device_id=d.device_id AND m.bucket_start BETWEEN ? AND ?
 WHERE (?='' OR d.device_id=?) GROUP BY d.device_id ORDER BY d.device_id`, lo, end, id, id)
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var m deviceMeter
		if err = rows.Scan(&m.DeviceID, &m.Minutes, &m.First, &m.Last, &m.ControllerUp, &m.ControllerDown, &m.LinkedUp, &m.LinkedDown, &m.DirectUp, &m.DirectDown, &m.UnknownUp, &m.UnknownDown, &m.FilteredUp, &m.FilteredDown, &m.Samples, &m.Resets, &m.Gaps); err != nil {
			return res, err
		}
		if m.DeviceID == q.local && id == "" && !q.collecting && m.Minutes == 0 && len(pending) == 0 {
			continue
		}
		res.Devices = append(res.Devices, m)
	}
	if err = rows.Err(); err != nil {
		return res, err
	}
	for i := range res.Devices {
		m := &res.Devices[i]
		m.Expected = end/minuteMS - original/minuteMS + 1
		if m.DeviceID == q.local {
			for at, v := range pending {
				var known bool
				if err = q.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM meter_minutes WHERE bucket_start=? AND device_id=?)`, at, m.DeviceID).Scan(&known); err != nil {
					return res, err
				}
				if m.Minutes == 0 || at < m.First {
					m.First = at
				}
				if !known {
					m.Minutes++
				}
				m.Last = max(m.Last, at)
				m.Add(v)
			}
		}
		m.ResidualUp = m.ControllerUp - m.LinkedUp
		m.ResidualDown = m.ControllerDown - m.LinkedDown
	}

	if loc != nil && len(res.Devices) > 0 {
		err = res.timeline(ctx, q.tx, id, original, lo, end, loc, pending)
	}
	return res, err
}

type meterPeriod struct {
	Start       int64 `json:"start"`
	End         int64 `json:"end"`
	Minutes     int64 `json:"minutes"`
	Delta       int64 `json:"delta"`
	Controller  int64 `json:"controller"`
	Valid       int64 `json:"valid"`
	Interrupted bool  `json:"interrupted"`
}

// 仅在展开单台设备时按分钟合并同一读快照中的落盘值与增量。缺采样的日期保留为空。
func (r *meterResult) timeline(ctx context.Context, tx *sql.Tx, id string, start, lo, end int64, loc *time.Location, pending map[int64]replication.Meter) error {
	days := newTrendGrid(start, end, summaryBucketSize, 0, end).calendar(loc)
	points, err := days.points(ctx, coverage{})
	if err != nil {
		return err
	}
	until := (end/minuteMS + 1) * minuteMS
	for i, p := range points {
		stop := until
		if i+1 < len(points) {
			stop = points[i+1].Timestamp
		}
		r.Days = append(r.Days, meterPeriod{Start: p.Timestamp, End: stop})
	}
	hours := map[int64]*meterPeriod{}
	add := func(at int64, m replication.Meter) {
		day := &r.Days[days.slot(at)]
		hour := day.Start + (at-day.Start)/hourMS*hourMS
		if hours[hour] == nil {
			hours[hour] = &meterPeriod{Start: hour, End: min(hour+hourMS, day.End)}
		}
		for _, p := range []*meterPeriod{day, hours[hour]} {
			p.Minutes++
			p.Valid += m.Samples - m.Resets
			p.Interrupted = p.Interrupted || m.Gaps > 0 || m.Resets > 0
			p.Controller += m.ControllerUp + m.ControllerDown
			p.Delta += m.ControllerUp + m.ControllerDown - m.LinkedUp - m.LinkedDown
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT bucket_start,SUM(controller_up),SUM(controller_down),SUM(linked_up),SUM(linked_down),SUM(samples),SUM(resets),SUM(gaps)
 FROM meter_minutes WHERE device_id=? AND bucket_start BETWEEN ? AND ? GROUP BY bucket_start`, id, lo, end)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var m replication.Meter
		if err := rows.Scan(&at, &m.ControllerUp, &m.ControllerDown, &m.LinkedUp, &m.LinkedDown, &m.Samples, &m.Resets, &m.Gaps); err != nil {
			return err
		}
		m.Add(pending[at])
		delete(pending, at)
		add(at, m)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for at, m := range pending {
		add(at, m)
	}
	for _, h := range hours {
		if h.Valid > 0 && h.Delta != 0 {
			r.Peaks = append(r.Peaks, *h)
		}
	}
	slices.SortFunc(r.Peaks, func(a, b meterPeriod) int {
		if diff := cmp.Compare(max(b.Delta, -b.Delta), max(a.Delta, -a.Delta)); diff != 0 {
			return diff
		}
		return cmp.Compare(b.Start, a.Start)
	})
	r.Peaks = r.Peaks[:min(3, len(r.Peaks))]
	return nil
}
