import { test } from "node:test"
import assert from "node:assert/strict"
import { toRaw } from "vue"
import {
  state, applyDeviceCatalog, applySnapshot, bucketSize, canUseLocalControls, canUseLocalSettings, clearFilters,
  computeDerivedMetrics, expandToFullUTCDays, inputRange, layer, presetRange, queryParams, restoreOriginalRange,
  setDevice, setDimension, setFocus, setInteractiveRegion, setMode, setRange, setSecondary, shouldRequestLive,
  zoomToWindow, chartScale, setTrendBucket, compareLabel, groupTrend, visibleDimensions,
} from "../web/core/store.ts"
import { around, plottable, verticalScale, trendStats, tickInterval, bucketLabel, readTrend } from "../web/core/trend.ts"
import { controllerAddress, formatPercent, bytesToMegabytes, megabytesToBytes, secondsToMinutes } from "../web/core/utils.ts"
import { createApiClient, UnconfirmedWrite } from "../web/core/api.ts"

const minute = 60000
const hour = 60 * minute
const day = 24 * hour
const now = new Date(2026, 1, 6, 10, 42, 35).getTime()
const catalog = {
  hubMode: true, localControls: true, localDeviceId: "hub", retentionDays: 30, domainGroupingEnabled: true,
  devices: ["hub", "mac", "windows"].map(deviceId => ({ deviceId, isLocal: deviceId === "hub" })),
}

function setup(t, origin = "http://127.0.0.1") {
  globalThis.window = {
    location: new URL(origin),
    localStorage: { getItem() { return null }, setItem() {} },
    history: { replaceState() {} },
  }
  t.after(() => { delete globalThis.window })
  state.runtime.localDeviceId = ""
  state.filters.mode = "detail"
  state.analysis.dimension = "device"
  applyDeviceCatalog(catalog, now)
  clearFilters()
}

test("保留结束分钟，滚动满一小时，连续放大可恢复初始范围", t => {
  setup(t)
  const bounds = inputRange("2026-02-06T09:00", "2026-02-06T09:59")
  assert.equal(bounds.endExclusive - bounds.start, hour)
  assert.equal(bucketSize(bounds.start, bounds.endExclusive), minute)
  assert.equal(bucketSize(bounds.start, bounds.endExclusive + 1), 5 * minute)
  assert.throws(() => inputRange("2026-02-06T09:00", "2026-02-06T08:59"), RangeError)
  const original = presetRange("1h", now)
  assert.equal(original.endExclusive, now + 25000)
  assert.equal(original.endExclusive - original.start, hour)
  setRange("1h", undefined, now)
  zoomToWindow(bounds.start, bounds.endExclusive)
  zoomToWindow(bounds.start, bounds.start + minute)
  assert.equal(queryParams().trend.end, bounds.start + minute - 1)
  restoreOriginalRange()
  assert.equal(state.filters.start, original.start)
  assert.equal(state.filters.endExclusive, original.endExclusive)
  assert.equal(state.filters.range, "1h")
})

test("逐层查询，设备聚焦可继承，未点选时不请求明细", t => {
  setup(t)
  assert.equal(queryParams().secondary, null)
  assert.equal(queryParams().details, null)
  setFocus("mac")
  assert.equal(layer.value, "secondary")
  assert.equal(queryParams().trend.label, "mac")
  setDimension("process")
  assert.equal(state.filters.device, "mac")
  assert.equal(layer.value, "ranking")
  setFocus("Browser")
  setSecondary("cdn.example.org")
  assert.equal(layer.value, "details")
  assert.equal(queryParams().details.primary, "Browser")
  assert.equal(queryParams().details.secondary, "cdn.example.org")
  assert.equal(queryParams().trend.label, "Browser")
  setMode("summary")
  assert.equal(layer.value, "secondary")
  assert.equal(state.analysis.dimension, "process")
  assert.equal(state.analysis.focus, "Browser")
  assert.equal(queryParams().details, null)
  setDevice("all")
  assert.equal(state.filters.device, "all")
  assert.equal(state.filters.mode, "summary")
})

test("关闭域名分组时，主机下钻到设备的请求维度和标签顺序正确", t => {
  setup(t)
  state.settings.domainGroupingEnabled = false
  setDimension("host")
  setFocus("example.org")
  assert.equal(queryParams().secondary.group, "device")
  setSecondary("mac")
  const { details } = queryParams()
  assert.equal(details.primary, "mac")
  assert.equal(details.secondary, "example.org")
  assert.equal(details.dimension, "device")
})

test("本机控制与 live 心跳分别按来源、可见性和时间范围判定", t => {
  setup(t)
  setRange("today", undefined, now)
  assert.equal(shouldRequestLive(state, now, true), true)
  assert.equal(shouldRequestLive(state, now, false), false)
  assert.equal(canUseLocalControls(), false)
  assert.equal(canUseLocalSettings(), true)
  setDevice("windows")
  assert.equal(canUseLocalSettings(), false)
  setDevice("hub")
  assert.equal(shouldRequestLive(state, now, true), false)
  assert.equal(canUseLocalControls(), true)
  assert.equal(canUseLocalSettings(), true)
  window.location = new URL("http://hub.test")
  applyDeviceCatalog(catalog, now)
  assert.equal(canUseLocalControls(), false)
  setDevice("all")
  assert.equal(canUseLocalSettings(), false)
  setDevice("mac")
  setRange("yesterday", undefined, now)
  assert.equal(shouldRequestLive(state, now, true), false)
  assert.throws(() => applyDeviceCatalog({ ...catalog, retentionDays: 0 }), /无法读取/)
})

test("未来、历史缺口和零流量分别处理，整日余量只计入合计", () => {
  const start = Date.UTC(2026, 1, 1)
  const current = {
    ...state, filters: { mode: "summary", start, endExclusive: start + hour },
    analysis: { dimension: "rule", focus: "MATCH" },
    data: { ...state.data, ranking: [{ label: "MATCH", total: 110 }], trend: [
      { timestamp: start, upload: 10, download: 90, archived: true, archivedDownload: 90 },
      { timestamp: start + minute, upload: 0, download: 0, archived: true },
      { timestamp: start + 2 * minute, upload: 0, download: 10 },
      { timestamp: start + 3 * minute, upload: 0, download: 0 },
    ] },
  }
  const m = computeDerivedMetrics(current, start + 2 * minute)
  assert.equal(m.total, 110)
  assert.equal(m.archivedBytes, 90)
  assert.equal(m.plotPoints[0].total, 10)
  assert.equal(m.plotPoints[1].archivedOnly, true)
  assert.equal(m.plotPoints[2].inProgress, true)
  assert.equal(m.plotPoints[3].future, true)
  assert.equal(m.averageBytesPerBucket, null)
  assert.equal(m.focusShare, "占已识别规则流量的 100.0%")
  assert.deepEqual(m.plotPoints.map(plottable), [true, false, true, false])
  assert.deepEqual(expandToFullUTCDays(start + minute, start + day), { start, endExclusive: start + day })
  const normal = computeDerivedMetrics({
    ...current, data: { ...current.data, trend: current.data.trend.slice(1).map(p => ({ ...p, archived: false, coverage: "observed" })) },
  }, start + 2 * minute)
  assert.equal(normal.averageBytesPerBucket, 0)
  assert.equal(normal.focusShare, null)
  assert.equal(formatPercent(0, 0), "—")
})

test("趋势聚焦按所选方向统计，进行中时段不参与峰值和均值", () => {
  const start = new Date(2026, 1, 6, 9, 10).getTime()
  const points = [[80, 0], [5, 150], [500, 300]].map(([upload, download], i) =>
    ({ timestamp: start + i * 5 * minute, upload, download, coverage: "observed" }))
  const { plotPoints, peakPoint, averageBytesPerBucket } = computeDerivedMetrics({
    ...state, filters: { start, endExclusive: start + day, trendBucket: 5 * minute }, data: { ...state.data, trend: points },
  }, start + 11 * minute)
  assert.equal(peakPoint, plotPoints[1])
  assert.equal(averageBytesPerBucket, 117.5)
  assert.equal(trendStats(plotPoints, "upload", 5 * minute).peakPoint, plotPoints[0])
  assert.equal(trendStats(plotPoints, "upload", 5 * minute).averageBytesPerBucket, 42.5)
  assert.equal(trendStats(plotPoints, "download", 5 * minute).peakPoint, plotPoints[1])
  assert.equal(trendStats([plotPoints[2]], "total", 5 * minute).peakPoint, null)
  assert.equal(bucketLabel(plotPoints[0], false), "2026-02-06 09:10–09:15")
  assert.equal(bucketLabel({timestamp: Date.UTC(2026, 1, 6), endExclusive: Date.UTC(2026, 1, 7)}, true), "2026-02-06 UTC")
  assert.equal(tickInterval(114, 5 * minute, 1020), hour)
  assert.equal(tickInterval(60, minute, 940), 5 * minute)
})

test("手选粒度受归档和跨度限制，缩放恢复时保留原设置", t => {
  setup(t)
  setRange("today", undefined, now)
  assert.equal(chartScale(state).bucket, hour)
  setTrendBucket(5 * minute)
  assert.equal(queryParams().trend.bucket, 5 * minute)
  zoomToWindow(now - hour, now)
  assert.equal(queryParams().trend.bucket, minute)
  restoreOriginalRange()
  assert.equal(queryParams().trend.bucket, 5 * minute)
  setTrendBucket(minute)
  assert.equal(queryParams().trend.bucket, minute)
  applyDeviceCatalog({ ...catalog, minuteStart: now - minute, hourStart: now - day }, now)
  assert.equal(queryParams().trend.bucket, hour)
  assert.ok(!chartScale(state).options.includes(minute))
  setRange("30d", undefined, now)
  assert.equal(queryParams().trend.bucket, day)
  assert.deepEqual(chartScale(state).options, [day, 7 * day])
})

test("放大峰值时不超出原始区间，日桶保留实际边界", () => {
  const bounds = { start: now - hour, endExclusive: now }
  assert.deepEqual(around({ timestamp: now - minute, endExclusive: now }, bounds, now),
    { start: now - 15 * minute, endExclusive: now })
  assert.deepEqual(around({ timestamp: now - day, endExclusive: now }, { start: now - day * 2, endExclusive: now }, now),
    { start: now - day, endExclusive: now })
})

test("后台更新仅暂存交互区域的最新结果，逐个释放不覆盖其他区域", t => {
  setup(t)
  applySnapshot({ trend: [], ranking: [] }, true)
  setInteractiveRegion("trend", true)
  setInteractiveRegion("ranking", true)
  applySnapshot({ trend: [{ timestamp: 1 }], ranking: [{ label: "a" }], secondary: [{ label: "b" }] })
  applySnapshot({ trend: [{ timestamp: 2 }] })
  assert.deepEqual(state.data.trend, [])
  assert.equal(state.data.secondary[0].label, "b")
  setInteractiveRegion("ranking", false)
  assert.equal(state.data.ranking[0].label, "a")
  assert.deepEqual(state.data.trend, [])
  setInteractiveRegion("trend", false)
  assert.equal(state.data.trend[0].timestamp, 2)
  assert.deepEqual(toRaw(state.runtime.deferred), {})
})

test("后发请求淘汰未响应取消的旧查询，写操作不受影响", async t => {
  setup(t)
  const api = createApiClient(() => "mac")
  let release
  const original = globalThis.fetch
  t.after(() => { globalThis.fetch = original })
  globalThis.fetch = async url => {
    if (url.pathname === "/api/settings") return Response.json({ ok: true })
    if (url.searchParams.get("start") === "1") return new Promise(resolve => { release = resolve })
    assert.equal(url.searchParams.get("device"), "mac")
    return Response.json([{ label: "new" }])
  }
  const stale = api.fetchAggregate({ start: 1 })
  const write = api.saveSettings({})
  assert.equal((await api.fetchAggregate({ start: 2 }))[0].label, "new")
  release(Response.json([{ label: "stale" }]))
  await assert.rejects(stale, { name: "AbortError" })
  assert.equal((await write).ok, true)
})


test("坐标轴使用统一单位，刻度覆盖最大值且小流量不显示小数字节", () => {
  for (const max of [0, 1, 2, 10, 1023, 1024, 1.08 * 1024 ** 3, 3.7 * 1024 ** 4]) {
    const scale = verticalScale(max)
    assert.ok(scale.interval > 0)
    assert.ok(scale.max >= max)
    assert.equal(scale.formatter(0), "0")
    if (max < 1024) assert.equal(scale.interval % 1, 0)
  }
  assert.equal(verticalScale(1.08 * 1024 ** 3).formatter(.4 * 1024 ** 3), "0.4 GB")
})

test("只补齐明确的本机端口，远端地址、Hub 留空与无效输入分开处理", () => {
  assert.equal(controllerAddress(" 9090 ", "", false), "http://127.0.0.1:9090")
  assert.equal(controllerAddress("[::1]:9090/", "", false), "http://[::1]:9090")
  assert.equal(controllerAddress("https://controller.test/subpath/", "", false), "https://controller.test/subpath")
  assert.equal(controllerAddress("", "", true), "")
  for (const address of ["", "0", "70000", "proxy.test:8080", "file:///etc", "https://a@b", "https://b?c", "http://b/connections"]) {
    assert.throws(() => controllerAddress(address, "", false), RangeError)
  }
  assert.throws(() => controllerAddress("", "nonempty", true), RangeError)
})

test("保留非整 MB 阈值、0 秒和非整分钟冷却，短区间可继续放大", () => {
  for (const bytes of [1, 850001, 500 * 1048576]) assert.equal(megabytesToBytes(bytesToMegabytes(bytes)), bytes)
  for (const sec of [0, 1, 35, 90]) assert.equal(Math.round(Number(secondsToMinutes(sec)) * 60), sec)
  const bounds = { start: now, endExclusive: now + 3 * minute }
  assert.deepEqual(around({ timestamp: now, endExclusive: now + minute }, bounds, now + 2 * minute),
    { start: now, endExclusive: now + minute })
})

test("清除请求丢失响应时不重试，不把未知结果视为失败或成功", async t => {
  setup(t)
  const original = globalThis.fetch
  t.after(() => { globalThis.fetch = original })
  const requests = []
  globalThis.fetch = async (url, init) => {
    requests.push([url.pathname + url.search, init.method])
    throw new TypeError("connection lost")
  }
  await assert.rejects(createApiClient(() => "mac").clearTraffic(), UnconfirmedWrite)
  assert.deepEqual(requests, [["/api/traffic/logs", "DELETE"]])
})

test("按服务器账期切换，跨入归档后使用可用粒度，取消套餐恢复今天", t => {
  setup(t)
  const cycles = { previous: now - 45 * day, current: now - 14 * day, next: now + 14 * day, zone: "Asia/Shanghai" }
  applyDeviceCatalog({ ...catalog, cycles, minuteStart: now - 7 * day, hourStart: now - 31 * day }, now)
  assert.equal(state.filters.range, "current")
  assert.deepEqual(presetRange("previous"), { start: cycles.previous, endExclusive: cycles.current })
  setRange("previous", undefined, now)
  assert.equal(queryParams().trend.utcOffset, 0)
  assert.equal(queryParams().trend.end, cycles.current - 1)
  assert.equal(shouldRequestLive(state, now, true), false)
  setRange("custom", { start: now - 20 * day, endExclusive: now - 20 * day + hour })
  assert.equal(queryParams().trend.bucket, hour)
  setRange("custom", { start: now - 36 * day, endExclusive: now - 35 * day })
  assert.equal(queryParams().trend.bucket, day)
  applyDeviceCatalog(catalog, now)
  assert.equal(state.filters.range, "today")
})

test("空白、过期和精度不足的桶没有零值，已采样的零流量可以绘制", () => {
  const points = ["unobserved", "expired", "observed", "observed"].map((coverage, i) => ({
    timestamp: now + minute * i, upload: 0, download: 0, coverage, archived: i === 2, inexact: i === 2,
  }))
  const metrics = computeDerivedMetrics({
    ...state, filters: { start: now, endExclusive: now + hour }, data: { ...state.data, trend: points },
  }, now + 4 * minute)
  assert.deepEqual(metrics.plotPoints.map(plottable), [false, false, false, true])
  assert.equal(metrics.inexact, true)
  assert.equal(metrics.expired, true)
  assert.equal(metrics.unavailable, false)
})

test("从连接明细切换到归档范围时返回关联分布并保留应用", t => {
  setup(t)
  applyDeviceCatalog({ ...catalog, minuteStart: now - 7 * day }, now)
  setDimension("process")
  setFocus("Browser")
  setSecondary("example.org")
  assert.equal(layer.value, "details")
  setRange("30d", undefined, now)
  assert.equal(layer.value, "secondary")
  assert.equal(queryParams().secondary.label, "Browser")
  assert.equal(queryParams().details, null)
})

test("日历范围自动分档，周按周一对齐，日归档采用 UTC，逐次放大可恢复", t => {
  setup(t)
  for (const [span, bucket] of [[hour, minute], [6 * hour, 5 * minute], [6 * hour + minute, hour],
    [day, hour], [3 * day, hour], [4 * day, day], [7 * day, day], [30 * day, day], [55 * day, day], [56 * day, 7 * day]]) {
    assert.equal(bucketSize(now - span, now), bucket)
  }
  setRange("7d", undefined, now)
  assert.equal(queryParams().trend.bucket, day)
  assert.equal(queryParams().trend.weekStart, undefined)
  setRange("summaryMax", undefined, now)
  applyDeviceCatalog({ ...catalog, hourStart: now - 31 * day, minuteStart: now - 7 * day }, now)
  const q = queryParams().trend
  assert.equal(q.bucket, 7 * day)
  assert.equal(q.weekStart, 1)
  assert.equal(q.utcOffset, 0)
  assert.equal(bucketLabel({ timestamp: Date.UTC(2026, 11, 7), endExclusive: Date.UTC(2026, 11, 14) }, true), "2026-12-07 至 2026-12-13 UTC")
  zoomToWindow(now - 7 * day, now)
  assert.equal(queryParams().trend.bucket, day)
  zoomToWindow(now - day, now)
  assert.equal(queryParams().trend.bucket, hour)
  zoomToWindow(now - hour, now)
  assert.equal(queryParams().trend.bucket, minute)
  restoreOriginalRange()
  assert.deepEqual(queryParams().trend, q)
})

test("概览与维度排行独立，最多五项对比，聚焦和切换时不串用分组", t => {
  setup(t)
  assert.equal(state.analysis.overview, true)
  groupTrend("host")
  assert.equal(queryParams().aggregate.dimension, "host")
  assert.equal(queryParams().trend.groupBy, "host")
  setDimension("host")
  assert.equal(state.analysis.overview, false)
  assert.equal(queryParams().trend.groupBy, undefined)
  const items = ["a,b", "d", "e", "f", "g"]
  for (const label of [...items, "h"]) compareLabel(label)
  assert.equal(queryParams().trend.labels, undefined)
  groupTrend("host")
  assert.deepEqual(JSON.parse(queryParams().trend.labels), items)
  setFocus("d")
  assert.equal(queryParams().trend.groupBy, undefined)
  assert.equal(queryParams().trend.label, "d")
  assert.equal(queryParams().trend.labels, undefined)
  setFocus(null)
  compareLabel("a,b")
  assert.deepEqual(JSON.parse(queryParams().trend.labels), items.slice(1))
  compareLabel()
  assert.equal(queryParams().trend.labels, undefined)
  assert.equal(queryParams().trend.groupBy, "host")
  setDimension("device")
  setFocus("mac")
  setDimension("process")
  assert.equal(state.filters.device, "mac")
  assert.ok(!visibleDimensions.value.includes("device"))
  setDimension("overview")
  groupTrend("device")
  assert.equal(queryParams().trend.groupBy, undefined)
  setDevice("all")
  assert.equal(state.analysis.dimension, "device")
})

test("分组数据与总量逐点校验、同步延迟和恢复，普通趋势清空分组", t => {
  setup(t)
  const points = [{ timestamp: now, upload: 1, download: 10 }]
  const group = { label: "mac", points }
  const result = { points, series: [group] }
  assert.deepEqual(readTrend(result, true), result)
  assert.deepEqual(readTrend(points, false), { points, series: [] })
  for (const invalid of [points, {}, { points, series: [{ ...group, points: [] }] },
    { points, series: [{ ...group, points: [{ ...points[0], timestamp: now - minute }] }] }]) {
    assert.throws(() => readTrend(invalid, true), /格式/)
  }
  applySnapshot({ trend: [] }, true)
  setInteractiveRegion("trend", true)
  applySnapshot({ trend: points, groups: [group] })
  assert.deepEqual(state.data.groups, [])
  setInteractiveRegion("trend", false)
  assert.deepEqual(state.data.groups, [group])
  assert.deepEqual(state.data.trend, points)
  applySnapshot({ trend: [] }, true)
  assert.deepEqual(state.data.groups, [])
})
