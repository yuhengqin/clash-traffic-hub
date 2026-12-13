import { test } from "node:test"
import assert from "node:assert/strict"
import { groupRows, groupSeries, weekLabel } from "../web/core/trendSeries.ts"
import { plottable, trendStats } from "../web/core/trend.ts"

const day = 86400000
const week = 7 * day
const start = Date.UTC(2026, 11, 28)
function point(index, upload, download, flags = {}) {
  const timestamp = start + index * week
  return {
    timestamp, endExclusive: timestamp + week, upload, download, total: upload + download,
    future: false, archivedOnly: false, coverage: "observed", inProgress: false, ...flags,
  }
}

test("分组按主时间轴剔除未来刻度，重排保持配色，其他项不会和同名分组混淆", () => {
  const timeline = [point(0, 0, 1), point(1, 5, 5, { future: true })]
  const groups = [
    { label: "other", name: "同名应用", points: timeline },
    { label: "a", name: "设备 A", points: timeline },
    { label: "other", name: "其他", points: timeline, other: true },
  ]
  const series = groupSeries(groups, timeline)
  assert.deepEqual(groupSeries([...groups].reverse(), timeline).reverse(), series)
  assert.equal(new Set(series.map(g => g.id)).size, 3)
  assert.equal(new Set(series.map(g => g.color)).size, 3)
  assert.deepEqual(series.map(g => g.points), [[timeline[0]], [timeline[0]], [timeline[0]]])
  assert.equal(timeline.length, 2)
})

test("对比按各线最高点标峰值，构成只按列出的分组累加，指标切换重新定位峰值", () => {
  const groups = [
    { label: "a", name: "A", points: [point(0, 11, 2), point(1, 1, 15)] },
    { label: "b", name: "B", points: [point(0, 3, 7), point(1, 1, 0)] },
    { label: "", name: "其他", other: true, points: [point(0, 0, 2), point(1, 0, 1)] },
  ]
  const line = groupRows(groups, "total", false)
  const bars = groupRows(groups, "total", true)
  assert.deepEqual(line.map(p => p.total), [13, 16])
  assert.deepEqual(bars.map(p => [p.upload, p.download, p.total]), [[14, 11, 25], [2, 16, 18]])
  assert.equal(trendStats(line, "total", week).peakPoint.timestamp, start + week)
  assert.equal(trendStats(bars, "total", week).peakPoint.timestamp, start)
  assert.deepEqual(groupRows(groups, "download", false).map(p => p.download), [7, 15])
  assert.deepEqual(groupRows(groups.slice(1), "upload", true).map(p => p.upload), [3, 1])
  assert.deepEqual(groupRows(groups.slice(0, 1), "total", false), groups[0].points)
})

test("无采样、过期、仅归档不补零，部分缺口保留已知值，已采样的零仍可绘制", () => {
  const gap = (i, flags) => point(i, 0, 0, { archivedOnly: true, ...flags })
  const missing = gap(0, { coverage: "unobserved" })
  const expired = gap(1, { coverage: "expired" })
  const archived = gap(1, { archived: true })
  const groups = [
    { label: "a", name: "A", points: [missing, expired, point(2, 0, 0), point(3, 4, 7, { archived: true })] },
    { label: "b", name: "B", points: [point(0, 3, 1), archived, point(2, 0, 0), point(3, 9, 0)] },
  ]
  for (const stacked of [false, true]) {
    const rows = groupRows(groups, "total", stacked)
    assert.deepEqual(rows.map(plottable), [true, false, true, true])
    assert.equal(rows[0].total, 4)
    assert.equal(rows[0].coverage, "partial")
    assert.equal(rows[2].coverage, "observed")
    assert.equal(rows[3].coverage, "partial")
    assert.equal(trendStats(rows, "total", week).averageBytesPerBucket, null)
    assert.equal(plottable(groups[0].points[0]), false)
  }
})

test("空分组或仅含进行中的分组没有峰值或均值", () => {
  const current = point(0, 80, 12, { inProgress: true })
  for (const groups of [[], [{ label: "a", name: "A", points: [current] }]]) {
    const rows = groupRows(groups, "upload", true)
    assert.deepEqual(trendStats(rows, "upload", week), { peakPoint: null, averageBytesPerBucket: null })
  }
})

test("周刻度使用本地或 UTC 的实际起止日，兼容部分周、跨年和零点边界", () => {
  assert.equal(weekLabel(point(0, 0, 0), true), "12-28–01-03")
  assert.equal(weekLabel({ timestamp: start + 2 * day, endExclusive: start + week }, true), "12-30–01-03")
  assert.equal(weekLabel({ timestamp: start, endExclusive: start + day + 1 }, true), "12-28–12-29")
  const local = (d, hour = 0) => new Date(2026, 11, d, hour).getTime()
  assert.equal(weekLabel({ timestamp: local(28), endExclusive: local(35) }, false), "12-28–01-03")
  assert.equal(weekLabel({ timestamp: local(30, 9), endExclusive: local(30, 10) }, false), "12-30")
})
