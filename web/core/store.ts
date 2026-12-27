import { computed, reactive, shallowReactive } from "vue"
import { formatPercent, localZone } from "./utils.ts"
import { trendStats } from "./trend.ts"
import type {
  Analysis, Bounds, Catalog, Cycles, Usage, Dimension, Device, Filters, Lists, ListState, Mode, Navigation,
  OriginalRange, PlotPoint, Preset, Range, Region, Settings, Snapshot,
} from "./models.ts"

const MINUTE = 60000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const WEEK = 7 * DAY
export const dimensions = { device: "设备", process: "应用", host: "主机", outbound: "代理", rule: "规则" }
const days: Record<string, number> = { "3d": 3, "7d": 7, "15d": 15, "30d": 30 }
const keys = {
  dimension: "traffic-monitor:selected-dimension",
  range: "traffic-monitor:selected-range",
  mode: "traffic-monitor:display-mode",
  device: "traffic-monitor:data-source",
  setup: "traffic-monitor:setup-deferred",
}

function preference(key: keyof typeof keys, value?: string) {
  if (typeof window === "undefined") return null
  try {
    if (value === undefined) return window.localStorage.getItem(keys[key])
    window.localStorage.setItem(keys[key], value)
  } catch {
    // 隐私模式禁用存储时，本次会话仍使用内存状态。
    return null
  }
}

/** 解析旧版毫秒预设。目录到达后以实际保留天数重新核对动态汇总选项。 */
export function normalizeRange(value: string | null | undefined, summaryDays = 63): Preset {
  if (!value) return "today"
  if (["1h", "today", "yesterday", "summaryMax"].includes(value)) return value as Preset
  if (value === "0") return "today"
  if (value === String(DAY)) return "yesterday"
  for (const [name, count] of Object.entries(days)) {
    if (value === name || value === String(count * DAY)) return name as Preset
  }
  return value === String(summaryDays * DAY) ? "summaryMax" : "today"
}

/** 计算本地日历预设的左闭右开区间。近一小时包括当前分钟。 */
export function presetRange(range: Preset, now = Date.now(), summaryDays = 63): Bounds {
  if (range === "current" || range === "previous") {
    const c = state.runtime.cycles
    if (!c) return presetRange("today", now, summaryDays)
    return range === "current" ? { start: c.current, endExclusive: c.next } : { start: c.previous, endExclusive: c.current }
  }
  if (range === "1h") {
    const endExclusive = (Math.floor(now / MINUTE) + 1) * MINUTE
    return { start: endExclusive - HOUR, endExclusive }
  }
  const count = range === "summaryMax" ? summaryDays
    : ["today", "yesterday"].includes(range) ? 1 : days[range]
  if (!Number.isInteger(count) || count < 1) throw new RangeError("时间预设无效")
  const date = new Date(now)
  const midnight = (offset: number) => new Date(date.getFullYear(), date.getMonth(), date.getDate() + offset).getTime()
  const end = range === "yesterday" ? 0 : 1
  return { start: midnight(end - count), endExclusive: midnight(end) }
}

function validateRange(start: number, endExclusive: number) {
  if (!Number.isSafeInteger(start) || !Number.isSafeInteger(endExclusive) || start <= 0 || endExclusive <= start) {
    throw new RangeError("请选择有效的起止时间，结束时间不能早于开始时间")
  }
  return { start, endExclusive }
}

/** 仅表单编辑时包含结束分钟。传入两个本地 datetime-local 字符串。 */
export function inputRange(start: string, end: string) {
  return validateRange(new Date(start).getTime(), new Date(end).getTime() + MINUTE)
}

/** 将内部区间转换为后端使用的闭区间毫秒参数。 */
export function toApiRange({ start, endExclusive }: Bounds) {
  return { start, end: endExclusive - 1 }
}

/** 短窗口用于定位尖峰。跨日概览按日历跨度分档，避免夏令时让同样的预设得到不同粒度。 */
export function bucketSize(start: number, endExclusive: number) {
  const span = endExclusive - start
  if (span <= HOUR) return MINUTE
  if (span <= 6 * HOUR) return 5 * MINUTE
  const calendarSpan = span + (new Date(start).getTimezoneOffset() - new Date(endExclusive).getTimezoneOffset()) * MINUTE
  if (calendarSpan <= 3 * DAY) return HOUR
  return calendarSpan < 8 * WEEK ? DAY : WEEK
}

/** 向外扩展到完整 UTC 日，已对齐的右边界保持不变。 */
export function expandToFullUTCDays(start: number, endExclusive: number) {
  return { start: Math.floor(start / DAY) * DAY, endExclusive: Math.ceil(endExclusive / DAY) * DAY }
}

function listDefaults(): ListState {
  return { search: "", sort: "total", order: "desc", page: 0 }
}

const savedRange = preference("range")
const initialRange = normalizeRange(savedRange)
const savedDimension = preference("dimension") ?? ""
const initialMode = preference("mode") === "summary" ? "summary" : "detail"

function freshLists(): Lists {
  return { primary: listDefaults(), secondary: listDefaults(), detail: { page: 0 } }
}

// 流量列表整批替换，避免为每条明细创建响应式代理。
export const state = reactive({
  filters: { device: "all", range: initialRange, ...presetRange(initialRange), mode: initialMode, trendBucket: undefined } as Filters,
  analysis: {
    overview: !Object.hasOwn(dimensions, savedDimension), groupBy: undefined,
    dimension: Object.hasOwn(dimensions, savedDimension) ? savedDimension : "device",
    focus: null, secondary: null,
  } as Analysis,
  lists: freshLists(),
  data: shallowReactive<Snapshot & { devices: Device[] }>({
    devices: [], trend: [], groups: [], ranking: [], secondary: [], details: [],
  }),
  runtime: {
    minuteStart: 0, hourStart: 0,
    cycles: undefined as Cycles | undefined, usage: null as Usage | null, usageError: false,
    ready: false, loading: false, hubMode: false, localControls: false, localDeviceId: "",
    refreshing: false, pending: new Set<Region>(),
    samplingStatus: undefined as Catalog["samplingStatus"],
    lastUpdated: 0, catalogError: "", errors: {} as Partial<Record<Region, Error>>,
    notice: "", originalRangeSnapshot: null as OriginalRange, revision: 0,
    interactiveRegions: new Set<Region>(), deferred: shallowReactive<Partial<Snapshot>>({}),
  },
  settings: {
    open: false, firstRun: false, mihomo: null as Settings["mihomo"] | null,
    domainGroupingEnabled: false, filterDirectTraffic: null as boolean | null, retentionDays: 7,
    hourlyDays: 31, dailyDays: 63, plan: null as Settings["plan"],
  },
  autoSwitch: { open: false, observeOnly: false, enabled: null as boolean | null },
})

function queryChanged() {
  const { runtime } = state
  runtime.notice = ""
  if (state.analysis.secondary && state.filters.start < runtime.minuteStart) {
    state.analysis.secondary = null
    runtime.notice = "所选时段的连接明细已过期，已返回关联分布。"
  }
  runtime.deferred = shallowReactive({})
  runtime.revision++
}

/** 当前可选的最长汇总天数。 */
export function summaryMaxDays(current = state) {
  return current.settings.dailyDays
}

/** 选择预设，或传入 setRange("custom", { start, endExclusive }) 设置精确区间。 */
export function setRange(range: Range, bounds?: Bounds, now = Date.now()) {
  if (range === "custom" && !bounds) throw new RangeError("请选择起止时间")
  const interval = range === "custom" ? validateRange(bounds!.start, bounds!.endExclusive)
    : presetRange(range, now, summaryMaxDays())
  if (range === state.filters.range && interval.start === state.filters.start &&
      interval.endExclusive === state.filters.endExclusive && !state.runtime.originalRangeSnapshot) return
  Object.assign(state.filters, { range, ...interval, trendBucket: undefined })
  state.runtime.originalRangeSnapshot = null
  if (range !== "custom") preference("range", range)
  queryChanged()
}

/** 轮询前滚动预设边界，手动和图表选区保持原值，不发起额外刷新。 */
export function refreshRange(now = Date.now()) {
  const { range } = state.filters
  if (range !== "custom") Object.assign(state.filters, presetRange(range, now, summaryMaxDays()))
  return toApiRange(state.filters)
}

/** 连续放大保留第一次操作之前的预设和精确边界。 */
export function zoomToWindow(start: number, endExclusive: number) {
  const interval = validateRange(start, endExclusive)
  const previous = state.filters
  if (start === previous.start && endExclusive === previous.endExclusive) return
  state.runtime.originalRangeSnapshot ??= {
    range: previous.range, start: previous.start, endExclusive: previous.endExclusive, trendBucket: previous.trendBucket,
  }
  Object.assign(state.filters, { range: "custom", ...interval, trendBucket: undefined })
  queryChanged()
}

/** 恢复原始区间，下一轮常规轮询再滚动预设。 */
export function restoreOriginalRange() {
  const snapshot = state.runtime.originalRangeSnapshot
  if (!snapshot) return
  Object.assign(state.filters, snapshot)
  state.runtime.originalRangeSnapshot = null
  queryChanged()
}

/** 沿用 Hub 的全部设备入口，即使尚未接入远端设备。 */
export function isMultiDeviceMode(current = state) {
  return current.runtime.hubMode || current.data.devices.length > 1
}

/** 洞察和联合筛选沿用看板当前聚焦的设备。 */
export function analysisDevice(current = state) {
  return current.analysis.dimension === "device" && current.analysis.focus || current.filters.device
}

/** 仅允许浏览器直接通过回环地址访问本机设置。 */
export function isLoopbackHost() {
  return typeof window !== "undefined" &&
    ["localhost", "127.0.0.1", "[::1]", "::1"].includes(window.location?.hostname)
}

/** 本机控制还要求设备目录授权，并且当前明确选中本机。 */
export function canUseLocalControls(current = state) {
  const { localControls, localDeviceId } = current.runtime
  return localControls && current.filters.device === localDeviceId
}

export function canUseLocalSettings(current = state) {
  return canUseLocalControls(current) ||
    (current.runtime.localControls && current.runtime.hubMode && current.filters.device === "all")
}

export function openSettings(firstRun = false) {
  state.settings.firstRun = firstRun
  state.settings.open = true
}

export function promptForController() {
  const { runtime, settings } = state
  if (runtime.localControls && !runtime.hubMode && !settings.mihomo?.url &&
      preference("setup") !== runtime.localDeviceId) openSettings(true)
}

export function closeSettings() {
  const { settings, runtime } = state
  if (settings.firstRun && !settings.mihomo?.url) preference("setup", runtime.localDeviceId)
  else if (settings.mihomo?.url) preference("setup", "")
  settings.open = settings.firstRun = false
}

export const deviceMissing = computed(() => state.runtime.hubMode && state.filters.device !== "all" &&
  !state.data.devices.some(device => device.deviceId === state.filters.device))

/** 返回当前设备范围能够确认的直连统计口径，未读取到设置时保持未知。 */
export function getDirectPolicySummary(current = state) {
  if (current.filters.device === "all" && isMultiDeviceMode(current)) return "各设备可分别设置是否统计直连流量"
  const enabled = current.settings.filterDirectTraffic
  if (!canUseLocalControls(current) || typeof enabled !== "boolean") return "此处无法查看该设备的直连过滤设置"
  return enabled ? "本机已过滤直连流量，历史记录不变" : "本机当前统计直连流量，历史记录不变"
}

/** 判断设备目录是否需要 live=1。与交互锁独立，首次读取目录后才能判断角色。 */
export function shouldRequestLive(current = state, now = Date.now(), visible = !document.hidden) {
  const { filters, runtime } = current
  const { start, endExclusive } = filters.range === "custom" ? filters
    : presetRange(filters.range, now, summaryMaxDays(current))
  return visible && (!runtime.hubMode || filters.device !== runtime.localDeviceId)
    && start <= now && now < endExclusive
}

function allowedDimension(dimension: Dimension): Dimension {
  const { device } = state.filters
  if (dimension === "device" && (!isMultiDeviceMode() || device !== "all")) {
    return "process"
  }
  return dimension
}

/** 初次按 URL、偏好、运行角色选择设备。刷新目录时不静默切换失联的设备。 */
export function applyDeviceCatalog(catalog: Catalog, now = Date.now()) {
  if (!catalog?.localDeviceId || !Array.isArray(catalog.devices) ||
      !Number.isInteger(catalog.retentionDays) || catalog.retentionDays < 1 || catalog.retentionDays > 365) {
    throw new Error("无法读取设备列表，请刷新重试")
  }
  const initial = !state.runtime.localDeviceId
  const { devices, localDeviceId, localControls, hubMode, domainGroupingEnabled, retentionDays } = catalog
  Object.assign(state.runtime, {
    localDeviceId, localControls: isLoopbackHost() && localControls === true, hubMode: hubMode === true,
  })
  state.runtime.samplingStatus = state.runtime.localControls ? catalog.samplingStatus : undefined
  state.data.devices = devices
  Object.assign(state.settings, { domainGroupingEnabled, retentionDays, hourlyDays: catalog.hourlyDays ?? 31, dailyDays: catalog.dailyDays ?? 63 })
  const hadPlan = !!state.runtime.cycles
  state.runtime.minuteStart = catalog.minuteStart ?? 0
  state.runtime.hourStart = catalog.hourStart ?? 0
  state.runtime.cycles = catalog.cycles
  if (!catalog.cycles) state.runtime.usage = null
  if (!initial && hadPlan !== !!catalog.cycles) {
    state.filters.range = catalog.cycles ? "current" : "today"
    state.filters.trendBucket = undefined
    state.runtime.originalRangeSnapshot = null
    refreshRange(now)
  }
  const available = new Set(devices.map(item => item.deviceId))
  if (isMultiDeviceMode()) available.add("all")
  else available.add(localDeviceId)
  if (initial) {
    const requested = new URLSearchParams(window.location.search).get("device")
    state.filters.device = [requested, preference("device")].find(id => id && available.has(id))
      ?? (hubMode ? "all" : localDeviceId)
    state.filters.range = catalog.cycles ? "current" : normalizeRange(savedRange, summaryMaxDays())
    refreshRange(now)
  }
  if (!available.has(state.filters.device)) throw new Error("所选设备暂不可用，请重新选择设备")
  state.analysis.dimension = allowedDimension(state.analysis.dimension)
}

function updateSource(device: string) {
  const available = device === "all" ? isMultiDeviceMode()
    : device === state.runtime.localDeviceId || state.data.devices.some(item => item.deviceId === device)
  if (!available) throw new Error("所选设备暂不可用，请重新选择设备")
  state.filters.device = device
  preference("device", device)
  const url = new URL(window.location.href)
  if (url.searchParams.has("device")) {
    url.searchParams.set("device", device)
    window.history.replaceState(window.history.state, "", url)
  }
}

export function setSecondary(label: string | null) {
  if (state.filters.mode === "summary" || !state.analysis.focus || (label && state.filters.start < state.runtime.minuteStart)) return
  state.analysis.secondary = label
  state.lists.detail.page = 0
  queryChanged()
}

function resetAnalysis(dimension: Dimension, groupBy?: Dimension) {
  Object.assign(state.analysis, { dimension, groupBy, focus: null, secondary: null })
  state.lists = freshLists()
  queryChanged()
}

/** 锁定单台设备或切回全部。设备切换清除依赖原范围的所有选择。 */
export function setDevice(device: string) {
  if (device === state.filters.device) return
  updateSource(device)
  resetAnalysis(allowedDimension(state.analysis.overview ? "device" : state.analysis.dimension))
}

/** 切换模式保留排行和聚焦，只退出连接明细。 */
export function setMode(mode: Mode) {
  if (!["summary", "detail"].includes(mode) || state.filters.mode === mode) return
  state.filters.mode = mode
  preference("mode", mode)
  const { analysis } = state
  const dimension = allowedDimension(analysis.dimension)
  if (dimension !== analysis.dimension) return resetAnalysis(dimension)
  state.analysis.secondary = null
  state.lists.detail.page = 0
  queryChanged()
}

/** 仅设备聚焦可以跨维度继承。一次变更只发出一次 query 通知。 */
export function setDimension(dimension: Dimension | "overview") {
  const { analysis } = state
  if (dimension === "overview") {
    if (analysis.overview) return
    analysis.overview = true
    preference("dimension", dimension)
    return resetAnalysis(allowedDimension("device"))
  }
  if (!Object.hasOwn(dimensions, dimension) || (!analysis.overview && dimension === analysis.dimension)) return
  if (dimension === "device" && allowedDimension(dimension) !== "device") return
  let removed
  if (analysis.focus !== null) {
    if (analysis.dimension === "device" && dimension !== "device") {
      updateSource(analysis.focus)
    } else {
      const { dimension: previous, focus } = analysis
      removed = {
        message: `已移除${dimensions[previous]}筛选`,
        detail: previous === "process" && (!focus || focus === "Unknown") ? "未知" : focus,
      }
    }
  }
  analysis.overview = false
  preference("dimension", dimension)
  resetAnalysis(dimension)
  return removed
}

export const visibleDimensions = computed(() => (Object.keys(dimensions) as Dimension[]).filter(
  key => allowedDimension(key) === key,
))

/** 概览的图和排行同步分组。维度页只展开本维度的对比，保留搜索、勾选和位置。 */
export function groupTrend(groupBy?: Dimension) {
  const { analysis } = state
  if (analysis.focus || groupBy === analysis.groupBy || (groupBy && !visibleDimensions.value.includes(groupBy))) return
  if (analysis.overview) return resetAnalysis(groupBy ?? allowedDimension("device"), groupBy)
  if (groupBy && groupBy !== analysis.dimension) return
  analysis.groupBy = groupBy
  queryChanged()
}

export const maxCompare = 5
export function compareLabel(label?: string) {
  if (state.analysis.overview || state.analysis.focus) return
  const list = state.lists.primary
  const selected = list.selected ?? []
  if (label && selected.length >= maxCompare && !selected.includes(label)) return
  list.selected = !label ? [] : selected.includes(label) ? selected.filter(x => x !== label) : [...selected, label]
  if (state.analysis.groupBy) queryChanged()
}

/** 主动聚焦或传 null 清除。保留一级排行的搜索、排序和分页。 */
export function setFocus(label: string | null) {
  if (label === state.analysis.focus) return
  Object.assign(state.analysis, { focus: label, secondary: null })
  state.lists.secondary = listDefaults()
  state.lists.detail.page = 0
  queryChanged()
}

/** 清除全部筛选，回到默认设备、默认时段和当前模式下的默认维度。 */
export function clearFilters() {
  updateSource(isMultiDeviceMode() ? "all" : state.runtime.localDeviceId)
  const range = state.runtime.cycles ? "current" : "today"
  Object.assign(state.filters, { range, ...presetRange(range), trendBucket: undefined })
  state.runtime.originalRangeSnapshot = null
  preference("range", range)
  preference("dimension", "overview")
  state.analysis.overview = true
  resetAnalysis(allowedDimension("device"))
}

/** 仅从本页的导航快照恢复分析上下文，不保存设置或请求数据。 */
export function restoreNavigation(snapshot: Navigation) {
  const { filters, analysis, lists, originalRangeSnapshot } = snapshot
  updateSource(filters.device)
  Object.assign(state.filters, filters)
  Object.assign(state.analysis, analysis)
  state.lists = lists
  state.runtime.originalRangeSnapshot = originalRangeSnapshot
  preference("dimension", analysis.overview ? "overview" : analysis.dimension)
  preference("mode", filters.mode)
  if (filters.range !== "custom") preference("range", filters.range)
  queryChanged()
}

/** 跨入日归档后使用 UTC 日界线，避免把完整日桶强行拆成本地的两个日期。 */
export function chartScale({ filters, runtime }: typeof state) {
  const { start, endExclusive } = filters
  const utc = start < runtime.hourStart
  const floor = utc ? DAY : start < runtime.minuteStart ? HOUR : MINUTE
  const auto = Math.max(bucketSize(start, endExclusive), floor)
  const span = endExclusive - start
  // 手选粒度最多展开到一天的分钟数，原有自动粒度和长历史查询不受影响。
  const options = [MINUTE, 5 * MINUTE, HOUR, DAY, WEEK].filter(size =>
    size === auto || (size >= floor && size < span && span <= size * (DAY / MINUTE) && (size !== WEEK || span >= 2 * WEEK)))
  const manual = filters.trendBucket && options.includes(filters.trendBucket) ? filters.trendBucket : 0
  const bucket = manual || auto
  const offset = -new Date(start).getTimezoneOffset()
  return { bucket, auto, options, manual, utc, utcOffset: utc || (start < runtime.minuteStart && offset % 60) ? 0 : offset }
}

export function setTrendBucket(value: number) {
  const { manual, options } = chartScale(state)
  if (value === manual || (value !== 0 && !options.includes(value))) return
  state.filters.trendBucket = value || undefined
  queryChanged()
}

/** 从同一份筛选状态生成各请求的参数。无可用父项时对应下级返回 null。 */
export function queryParams(current = state) {
  const { filters, analysis, settings } = current
  const { dimension, focus, secondary } = analysis
  const groupBy = focus ? undefined : analysis.groupBy
  const selected = current.lists.primary.selected
  const primary = focus
  const { bucket, utcOffset, utc } = chartScale(current)
  const range = { ...toApiRange(filters), summary: filters.mode === "summary" ? 1 : undefined }
  const byDevice = dimension === "host" && !settings.domainGroupingEnabled
  return {
    aggregate: { ...range, dimension, ...(dimension === "outbound" ? { sources: 1 } : {}) },
    trend: {
      ...range, bucket, utcOffset, ...(bucket >= DAY && !utc ? { zone: localZone } : {}), weekStart: bucket === WEEK ? 1 : undefined,
      groupBy, labels: groupBy && selected?.length ? JSON.stringify(selected) : undefined,
      ...(focus ? { dimension, label: focus } : {}),
    },
    secondary: !primary ? null : byDevice ? { ...range, host: primary, group: "device" }
      : { ...range, dimension, label: primary },
    details: filters.mode === "summary" || filters.start < current.runtime.minuteStart || !primary || !secondary ? null : byDevice
      ? { ...range, dimension: "device", primary: secondary, secondary: primary }
      : { ...range, dimension, primary, secondary },
  }
}

function itemCount({ data, analysis, settings }: typeof state) {
  const { dimension, focus } = analysis
  const rows = focus ? data.secondary : data.ranking
  const count = rows.filter(row => row.total > 0).length
  if (focus) {
    const name = dimension !== "host" ? "主机" : settings.domainGroupingEnabled ? "子域名" : "设备"
    return { label: `关联${name}数`, value: count, note: "当前聚焦项有流量的关联对象" }
  }
  if (dimension === "device") {
    return { label: "活跃设备", value: `${count} / ${data.devices.length}`, note: "有流量 / 设备总数" }
  }
  return { label: `活跃${dimensions[dimension]}`, value: count,
    note: dimension === "rule" ? "有流量的已识别规则" : "当前范围内有流量的对象" }
}

/** 趋势图只依赖时间范围和趋势数据。保留未来与归档缺口的位置，但不画成零流量。 */
export function computeTrend(current = state, now = Date.now(), trend = current.data.trend) {
  const { filters } = current
  const { bucket: bucketMs, utc } = chartScale(current)
  let upload = 0, download = 0, archivedBytes = 0, samples = 0
  let hasArchived = false, hasInProgress = false
  const plotPoints: PlotPoint[] = []
  for (const [index, point] of trend.entries()) {
    upload += point.upload
    download += point.download
    hasArchived ||= Boolean(point.archived)
    const up = point.upload - (point.archivedUpload ?? 0)
    const down = point.download - (point.archivedDownload ?? 0)
    const total = up + down
    archivedBytes += point.upload + point.download - total
    const future = point.timestamp > now || point.coverage === "future"
    const next = trend[index + 1]?.timestamp ?? filters.endExclusive
    const endExclusive = bucketMs >= DAY ? next : Math.min(next, point.timestamp + bucketMs)
    const inProgress = !future && now < endExclusive
    const archivedOnly = !future && total === 0 && (Boolean(point.archived) ||
      point.coverage === "expired" || point.coverage === "unobserved")
    const plot = { ...point, upload: up, download: down, total, endExclusive, future, inProgress, archivedOnly }
    hasInProgress ||= inProgress
    if (!future && !archivedOnly) samples++
    plotPoints.push(plot)
  }
  const total = upload + download
  return {
    total, upload, download, bucketMs, utc, plotPoints, hasArchived, hasInProgress, archivedBytes,
    archivedOnly: hasArchived && samples === 0,
    noDetails: trend.some(p => p.noDetails),
    inexact: trend.some(p => p.inexact),
    expired: trend.some(p => p.coverage === "expired"),
    partial: trend.some(p => p.coverage === "partial" || p.coverage === "unobserved"),
    unavailable: !samples && !total,
    ...trendStats(plotPoints, "total", bucketMs),
  }
}

export function computeDerivedMetrics(current = state, now = Date.now()) {
  const { data, analysis } = current
  const trend = computeTrend(current, now)
  const { total } = trend
  const rankingTotal = data.ranking.reduce((sum, row) => sum + row.total, 0)
  let focusShare = null
  if (analysis.focus && rankingTotal > 0) {
    const row = data.ranking.find(item => item.label === analysis.focus)
    if (row?.total === total && total <= rankingTotal) {
      const basis = analysis.dimension === "rule" ? "已识别规则流量" : "当前范围总流量"
      focusShare = `占${basis}的 ${formatPercent(total, rankingTotal)}`
    }
  }
  return { ...trend, rankingTotal, focusShare, countCard: itemCount(current) }
}

export const metrics = computed(() => computeDerivedMetrics({
  ...state, data: { ...state.data, ...state.runtime.deferred },
}))

export const layer = computed(() => state.analysis.secondary !== null ? "details"
  : state.analysis.focus !== null ? "secondary" : "ranking")

/** 交互中的区域暂存本轮结果，其他区域（包括指标）可立即更新。 */
export function applySnapshot(snapshot: Partial<Snapshot>, immediate = false) {
  const { runtime, data } = state
  for (const key of Object.keys(snapshot) as (keyof Snapshot)[]) {
    if (key === "groups") continue
    const target = !immediate && runtime.interactiveRegions.has(key) ? runtime.deferred : data
    Object.assign(target, { [key]: snapshot[key] })
    if (target === data) delete runtime.deferred[key]
    if (key === "trend") {
      target.groups = snapshot.groups ?? []
      if (target === data) delete runtime.deferred.groups
    }
  }
}

export function setInteractiveRegion(name: Region, active: boolean) {
  const { runtime } = state
  if (active) runtime.interactiveRegions.add(name)
  else if (runtime.interactiveRegions.delete(name) && runtime.deferred[name]) {
    applySnapshot({ [name]: runtime.deferred[name], groups: runtime.deferred.groups })
  }
}
