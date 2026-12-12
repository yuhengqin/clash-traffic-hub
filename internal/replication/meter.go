package replication

// 保持单分钟上下行合计在看板可精确表示的整数范围内。
const MaxMinuteBytes int64 = 1<<53 - 1

// 每列均为同一原始分钟内单调递增的值。差额可能为负，只在读取时相减。
type Meter struct {
	ControllerUp   int64 `json:"controllerUp"`
	ControllerDown int64 `json:"controllerDown"`
	LinkedUp       int64 `json:"linkedUp"`
	LinkedDown     int64 `json:"linkedDown"`
	DirectUp       int64 `json:"directUp"`
	DirectDown     int64 `json:"directDown"`
	UnknownUp      int64 `json:"unknownUp"`
	UnknownDown    int64 `json:"unknownDown"`
	FilteredUp     int64 `json:"filteredUp"`
	FilteredDown   int64 `json:"filteredDown"`
	Samples        int64 `json:"samples"`
	Resets         int64 `json:"resets"`
	Gaps           int64 `json:"gaps"`
}

func (m Meter) Valid() bool {
	valid := func(total, linked, direct, unknown, filtered int64) bool {
		return min(total, linked, direct, unknown, filtered) >= 0 && direct <= linked && unknown <= linked-direct && filtered <= direct+unknown
	}
	return m.ControllerUp <= MaxMinuteBytes-m.ControllerDown && m.LinkedUp <= MaxMinuteBytes-m.LinkedDown && m.Samples <= 1<<31-1 && m.Samples > 0 && m.Resets >= 0 && m.Resets <= m.Samples && m.Gaps >= 0 && m.Gaps <= m.Samples &&
		valid(m.ControllerUp, m.LinkedUp, m.DirectUp, m.UnknownUp, m.FilteredUp) &&
		valid(m.ControllerDown, m.LinkedDown, m.DirectDown, m.UnknownDown, m.FilteredDown)
}

func (m *Meter) Add(v Meter) {
	m.ControllerUp += v.ControllerUp
	m.ControllerDown += v.ControllerDown
	m.LinkedUp += v.LinkedUp
	m.LinkedDown += v.LinkedDown
	m.DirectUp += v.DirectUp
	m.DirectDown += v.DirectDown
	m.UnknownUp += v.UnknownUp
	m.UnknownDown += v.UnknownDown
	m.FilteredUp += v.FilteredUp
	m.FilteredDown += v.FilteredDown
	m.Samples += v.Samples
	m.Resets += v.Resets
	m.Gaps += v.Gaps
}

// Delta 只接受各字段均单调且新增分类也能和新增连接数值对上的快照。
func (m Meter) Delta(prev Meter) (Meter, bool) {
	m.ControllerUp -= prev.ControllerUp
	m.ControllerDown -= prev.ControllerDown
	m.LinkedUp -= prev.LinkedUp
	m.LinkedDown -= prev.LinkedDown
	m.DirectUp -= prev.DirectUp
	m.DirectDown -= prev.DirectDown
	m.UnknownUp -= prev.UnknownUp
	m.UnknownDown -= prev.UnknownDown
	m.FilteredUp -= prev.FilteredUp
	m.FilteredDown -= prev.FilteredDown
	m.Samples -= prev.Samples
	m.Resets -= prev.Resets
	m.Gaps -= prev.Gaps
	return m, m.Valid()
}
