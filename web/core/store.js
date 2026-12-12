import { formatPercent } from "./utils.js"

const MINUTE = 60000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const dimensions = { device: "设备", process: "应用", host: "主机", outbound: "代理", rule: "规则" }
const days = { "3d": 3, "7d": 7, "15d": 15, "30d": 30 }
const keys = {
  dimension: "traffic-monitor:selected-dimension",
  range: "traffic-monitor:selected-range",
  mode: "traffic-monitor:display-mode",
  device: "traffic-monitor:data-source",
}

function preference(key, value) {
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
export function normalizeRange(value, summaryDays = 120) {
  if (["1h", "today", "yesterday", "summaryMax"].includes(value)) return value
  if (value === "0") return "today"
  if (value === String(DAY)) return "yesterday"
  for (const [name, count] of Object.entries(days)) {
    if (value === name || value === String(count * DAY)) return name
  }
  return value === String(summaryDays * DAY) ? "summaryMax" : "today"
}

/** 计算本地日历预设的左闭右开区间。近一小时包括当前分钟。 */
export function presetRange(range, now = Date.now(), summaryDays = 120) {
  if (range === "1h") {
    const endExclusive = (Math.floor(now / MINUTE) + 1) * MINUTE
    return { start: endExclusive - HOUR, endExclusive }
  }
  const count = range === "summaryMax" ? summaryDays
    : ["today", "yesterday"].includes(range) ? 1 : days[range]
  if (!Number.isInteger(count) || count < 1) throw new RangeError("时间预设无效")
  const date = new Date(now)
  const midnight = offset => new Date(date.getFullYear(), date.getMonth(), date.getDate() + offset).getTime()
  const end = range === "yesterday" ? 0 : 1
  return { start: midnight(end - count), endExclusive: midnight(end) }
}

function validateRange(start, endExclusive) {
  if (!Number.isSafeInteger(start) || !Number.isSafeInteger(endExclusive) || start <= 0 || endExclusive <= start) {
    throw new RangeError("请选择有效的起止时间，结束时间不能早于开始时间")
  }
  return { start, endExclusive }
}

/** 仅表单编辑时包含结束分钟。传入两个本地 datetime-local 字符串。 */
export function inputRange(start, end) {
  return validateRange(new Date(start).getTime(), new Date(end).getTime() + MINUTE)
}

/** 将内部区间转换为后端使用的闭区间毫秒参数。 */
export function toApiRange({ start, endExclusive }) {
  return { start, end: endExclusive - 1 }
}

/** 根据选区的精确跨度选择分钟、五分钟、小时或日桶。 */
export function bucketSize(start, endExclusive) {
  const span = endExclusive - start
  if (span <= HOUR) return MINUTE
  if (span <= DAY) return 5 * MINUTE
  return span <= 7 * DAY ? HOUR : DAY
}

/** 向外扩展到完整 UTC 日，已对齐的右边界保持不变。 */
export function expandToFullUTCDays(start, endExclusive) {
  return { start: Math.floor(start / DAY) * DAY, endExclusive: Math.ceil(endExclusive / DAY) * DAY }
}

function listDefaults() {
  return { search: "", sort: "total", order: "desc", page: 0 }
}

const savedRange = preference("range")
const initialRange = normalizeRange(savedRange)
const savedDimension = preference("dimension")
const initialMode = preference("mode") === "summary" ? "summary" : "detail"

/**
 * 全局看板状态。focus、preview、secondary 均保存后端原始 label。
 * data.secondary 为二级分布，settings 仅保存在内存，runtime 保存请求与交互状态。
 */
export const state = {
  filters: { device: "all", range: initialRange, ...presetRange(initialRange), mode: initialMode },
  analysis: {
    dimension: Object.hasOwn(dimensions, savedDimension) ? savedDimension : "device",
    focus: null, preview: null, secondary: null, secondarySelected: false,
  },
  lists: { primary: listDefaults(), secondary: listDefaults(), detail: { page: 0 } },
  data: { devices: [], trend: [], ranking: [], secondary: [], details: [] },
  runtime: {
    localDeviceId: null, localControls: false, hubMode: false,
    loading: false, lastUpdated: null, error: null, errors: {}, notice: null, originalRangeSnapshot: null,
    interactiveRegions: new Set(), deferredSnapshot: null,
    series: { total: true, upload: true, download: true },
  },
  settings: {
    open: false, required: false, mihomo: null, domainGroupingEnabled: null,
    filterDirectTraffic: null, retentionDays: 30,
  },
  autoSwitch: {
    open: false, enabled: null, groupsReady: false, draftTargets: null, editedFields: new Set(),
    groups: [], events: [], groupTargets: [], thresholdBytesPerMinute: 0,
    cooldownSeconds: 0, restoreEnabled: false, restoreQuietMinutes: 0,
  },
  mobile: { step: 0, selectedTimestamp: null },
}

const subscribers = new Set()

/** 订阅 (state, reason)。query 请求新数据，selection 主动切换，data 后台刷新。返回退订函数。 */
export function subscribe(listener) {
  subscribers.add(listener)
  return () => subscribers.delete(listener)
}

function notify(reason) {
  for (const listener of subscribers) listener(state, reason)
}

function queryChanged(notice = null) {
  state.runtime.notice = notice
  state.runtime.deferredSnapshot = null
  state.mobile.selectedTimestamp = null
  notify("query")
}

/** 当前可选的最长汇总天数，随本机明细保留期变化。 */
export function summaryMaxDays(current = state) {
  return Math.min(1460, current.settings.retentionDays * 4)
}

/** 选择预设，或传入 setRange("custom", { start, endExclusive }) 设置精确区间。 */
export function setRange(range, bounds, now = Date.now()) {
  const interval = range === "custom" ? validateRange(bounds?.start, bounds?.endExclusive)
    : presetRange(range, now, summaryMaxDays())
  Object.assign(state.filters, { range, ...interval })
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
export function zoomToWindow(start, endExclusive) {
  const interval = validateRange(start, endExclusive)
  const previous = state.filters
  state.runtime.originalRangeSnapshot ??= {
    range: previous.range, start: previous.start, endExclusive: previous.endExclusive,
  }
  Object.assign(state.filters, { range: "custom", ...interval })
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

/** 返回当前设备范围能够确认的直连统计口径，未读取到设置时保持未知。 */
export function getDirectPolicySummary(current = state) {
  if (current.filters.device === "all" && isMultiDeviceMode(current)) return "各设备直连统计设置可能不同"
  const enabled = current.settings.filterDirectTraffic
  if (!canUseLocalControls(current) || typeof enabled !== "boolean") return "直连流量统计口径未知"
  return enabled ? "本机 DIRECT 过滤已开启（仅影响开启后新采集数据）"
    : "本机 DIRECT 过滤已关闭（历史数据口径以采集当时为准）"
}

/** 判断设备目录是否需要 live=1。与交互锁独立，首次读取目录后才能判断角色。 */
export function shouldRequestLive(current = state, now = Date.now(), visible = !document.hidden) {
  const { filters, runtime } = current
  const { start, endExclusive } = filters.range === "custom" ? filters
    : presetRange(filters.range, now, summaryMaxDays(current))
  return visible && (!runtime.hubMode || filters.device !== runtime.localDeviceId)
    && start <= now && now < endExclusive
}

function allowedDimension(dimension) {
  const { mode, device } = state.filters
  if (dimension === "device" && (!isMultiDeviceMode() || device !== "all")) {
    return mode === "summary" ? "host" : "process"
  }
  return dimension === "process" && mode === "summary" ? "host" : dimension
}

/** 初次按 URL、偏好、运行角色选择设备。刷新目录时不静默切换失联的设备。 */
export function applyDeviceCatalog(catalog, now = Date.now()) {
  if (!catalog?.localDeviceId || !Array.isArray(catalog.devices) ||
      !Number.isInteger(catalog.retentionDays) || catalog.retentionDays < 1 || catalog.retentionDays > 365) {
    throw new Error("无法读取设备列表，请刷新重试")
  }
  const initial = state.runtime.localDeviceId === null
  const { devices, localDeviceId, localControls, hubMode, domainGroupingEnabled, retentionDays } = catalog
  Object.assign(state.runtime, {
    localDeviceId, localControls: isLoopbackHost() && localControls === true, hubMode: hubMode === true,
  })
  state.data.devices = devices
  Object.assign(state.settings, { domainGroupingEnabled, retentionDays })
  const available = new Set(devices.map(item => item.deviceId))
  if (isMultiDeviceMode()) available.add("all")
  else available.add(localDeviceId)
  if (initial) {
    const requested = new URLSearchParams(window.location.search).get("device")
    state.filters.device = [requested, preference("device")].find(id => available.has(id))
      ?? (hubMode ? "all" : localDeviceId)
    state.filters.range = normalizeRange(savedRange, summaryMaxDays())
    refreshRange(now)
  }
  if (!available.has(state.filters.device)) throw new Error("所选设备暂不可用，请重新选择设备")
  state.analysis.dimension = allowedDimension(state.analysis.dimension)
}

function updateSource(device) {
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

/** 取消二级点选，恢复首项预览。轮询时只修改待提交的分析快照。 */
export function clearSecondarySelection(previewFirstLabel = null, analysis = state.analysis) {
  analysis.secondary = previewFirstLabel
  analysis.secondarySelected = false
}

/** 只有用户点选过的二级项才需要在新时段缺失时保留。 */
export function isSecondaryMissing(analysis, rows) {
  return Boolean(analysis.secondarySelected && analysis.secondary &&
    !rows.some(row => row.label === analysis.secondary))
}

function focusLabel({ dimension, focus }) {
  return dimension === "process" && (!focus || focus === "Unknown") ? "未知" : focus
}

function resetAnalysis(dimension, notice = null) {
  Object.assign(state.analysis, { dimension, focus: null, preview: null })
  clearSecondarySelection()
  state.lists = { primary: listDefaults(), secondary: listDefaults(), detail: { page: 0 } }
  state.mobile.step = 0
  queryChanged(notice)
}

/** 锁定单台设备或切回全部。设备切换清除依赖原范围的所有选择。 */
export function setDevice(device) {
  if (device === state.filters.device) return
  updateSource(device)
  resetAnalysis(allowedDimension(state.analysis.dimension))
}

/** 应用分析仅提供细节。切到汇总时改用主机并清除应用条件。 */
export function setMode(mode) {
  if (!["summary", "detail"].includes(mode) || state.filters.mode === mode) return
  state.filters.mode = mode
  preference("mode", mode)
  const { analysis } = state
  const dimension = allowedDimension(analysis.dimension)
  if (mode === "summary" && analysis.dimension === "process") {
    const notice = analysis.focus !== null
      ? `汇总模式不支持应用维度，已切换为主机汇总并清除应用筛选「${focusLabel(analysis)}」。`
      : "汇总模式不支持应用维度，已切换为主机汇总。"
    return resetAnalysis(dimension, notice)
  }
  if (dimension !== analysis.dimension) return resetAnalysis(dimension)
  clearSecondarySelection()
  state.lists.detail.page = 0
  state.mobile.step = Math.min(1, state.mobile.step)
  queryChanged()
}

/** 仅设备聚焦可以跨维度继承。一次变更只发出一次 query 通知。 */
export function setDimension(dimension) {
  const { analysis, filters } = state
  if (!Object.hasOwn(dimensions, dimension) || dimension === analysis.dimension) return
  if (dimension === "device" && allowedDimension(dimension) !== "device") return
  let notice = null
  if (analysis.focus !== null) {
    if (analysis.dimension === "device") {
      updateSource(analysis.focus)
      notice = `已继承设备筛选，切换至${dimensions[dimension]}维度。`
    } else {
      notice = `已切换到${dimensions[dimension]}维度；原${dimensions[analysis.dimension]}筛选「${focusLabel(analysis)}」无法跨维度继承，已自动清除。`
    }
  }
  if (dimension === "process" && filters.mode === "summary") {
    filters.mode = "detail"
    preference("mode", "detail")
  }
  preference("dimension", dimension)
  resetAnalysis(dimension, notice)
}

/** 主动聚焦或传 null 清除。保留一级排行的搜索、排序和分页。 */
export function setFocus(label) {
  if (label === state.analysis.focus) return
  Object.assign(state.analysis, { focus: label, preview: null })
  clearSecondarySelection()
  if (label === null) state.mobile.step = 0
  state.lists.secondary = listDefaults()
  state.lists.detail.page = 0
  queryChanged()
}

/** 应用明细已过期时，原子切换汇总口径，避免发送应用汇总查询。 */
export function useArchiveSummary(dimension) {
  if (dimension === "device" && isMultiDeviceMode()) updateSource("all")
  state.filters.mode = "summary"
  preference("mode", "summary")
  preference("dimension", dimension)
  resetAnalysis(allowedDimension(dimension))
}

/** 清除全部筛选，回到默认设备、今天和当前模式下的默认维度。 */
export function clearFilters() {
  updateSource(isMultiDeviceMode() ? "all" : state.runtime.localDeviceId)
  Object.assign(state.filters, { range: "today", ...presetRange("today") })
  state.runtime.originalRangeSnapshot = null
  preference("range", "today")
  preference("dimension", "device")
  resetAnalysis(allowedDimension("device"))
}

/** 仅从本页的导航快照恢复分析上下文，不保存设置或请求数据。 */
export function restoreNavigation(snapshot) {
  const { filters, analysis, lists, mobileStep, originalRangeSnapshot } = snapshot
  updateSource(filters.device)
  Object.assign(state.filters, filters)
  Object.assign(state.analysis, { secondarySelected: false }, analysis)
  state.lists = lists
  state.mobile.step = mobileStep
  state.runtime.originalRangeSnapshot = originalRangeSnapshot
  preference("dimension", analysis.dimension)
  preference("mode", filters.mode)
  if (filters.range !== "custom") preference("range", filters.range)
  queryChanged()
}

/** 从同一份筛选状态生成各请求的参数。无可用父项时对应下级返回 null。 */
export function queryParams(current = state) {
  const { filters, analysis, settings } = current
  const { dimension, focus, preview, secondary } = analysis
  const primary = focus ?? preview
  const range = { ...toApiRange(filters), summary: filters.mode === "summary" ? 1 : undefined }
  const byDevice = dimension === "host" && !settings.domainGroupingEnabled
  return {
    aggregate: { ...range, dimension },
    trend: {
      ...range, bucket: bucketSize(filters.start, filters.endExclusive),
      utcOffset: -new Date(filters.start).getTimezoneOffset(),
      ...(focus ? { dimension, label: focus } : {}),
    },
    secondary: !primary ? null : byDevice ? { ...range, host: primary, group: "device" }
      : { ...range, dimension, label: primary },
    details: filters.mode === "summary" || !primary || !secondary ? null : byDevice
      ? { ...range, dimension: "device", primary: secondary, secondary: primary }
      : { ...range, dimension, primary, secondary },
  }
}

function itemCount({ data, analysis, settings }) {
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

/**
 * 从未筛选的完整排行与趋势生成 KPI 和 SVG 数据。plotPoints 保留时间轴位置，
 * future 或 archivedOnly 点不绘制。focusShare 为可直接显示的文案或 null。
 */
export function computeDerivedMetrics(current = state, now = Date.now()) {
  const { data, filters, analysis } = current
  const bucketMs = bucketSize(filters.start, filters.endExclusive)
  // 细节接口用首桶标记整个范围有过期明细，首个有流量的桶之前不能推断为零。
  const detailArchived = filters.mode === "detail" && data.trend.some(point => point.archived)
  const firstDetailDataIndex = detailArchived
    ? data.trend.findIndex(point => point.timestamp <= now && point.upload + point.download > 0) : 0
  // 日汇总余量只标在一个桶上，同一 UTC 日的其他空桶也无法确认是零流量。
  const archivedDays = new Set()
  if (filters.mode === "summary" && bucketMs < DAY) {
    for (const point of data.trend) {
      if ((point.archivedUpload ?? 0) > 0 || (point.archivedDownload ?? 0) > 0) {
        archivedDays.add(Math.floor(point.timestamp / DAY) * DAY)
      }
    }
  }
  let upload = 0, download = 0, archivedBytes = 0, plottedBytes = 0, samples = 0
  let peakPoint = null, hasArchived = archivedDays.size > 0, hasInProgress = false
  const plotPoints = data.trend.map((point, index) => {
    upload += point.upload
    download += point.download
    hasArchived ||= Boolean(point.archived)
    const up = point.upload - (point.archivedUpload ?? 0)
    const down = point.download - (point.archivedDownload ?? 0)
    const total = up + down
    archivedBytes += point.upload + point.download - total
    const future = point.timestamp > now
    const endExclusive = Math.min(data.trend[index + 1]?.timestamp ?? filters.endExclusive, point.timestamp + bucketMs)
    const inProgress = !future && now < endExclusive
    const archivedOnly = detailArchived
      ? !future && (firstDetailDataIndex === -1 || index < firstDetailDataIndex)
      : total === 0 && (point.archived || archivedDays.has(Math.floor(point.timestamp / DAY) * DAY))
    const plot = { ...point, upload: up, download: down, total, endExclusive, future, inProgress, archivedOnly }
    if (!future && !archivedOnly) {
      hasInProgress ||= inProgress
      plottedBytes += total
      samples++
      if (!peakPoint || total > peakPoint.total) peakPoint = plot
    }
    return plot
  })
  const total = upload + download
  const rankingTotal = data.ranking.reduce((sum, row) => sum + row.total, 0)
  let focusShare = null
  if (analysis.focus && rankingTotal > 0) {
    const row = data.ranking.find(item => item.label === analysis.focus)
    if (row?.total === total && total <= rankingTotal) {
      const basis = analysis.dimension === "rule" ? "已识别规则流量" : "当前范围总流量"
      focusShare = `占${basis}的 ${formatPercent(total, rankingTotal)}`
    }
  }
  return {
    total, upload, download, bucketMs, plotPoints, peakPoint, hasArchived, hasInProgress, archivedBytes,
    detailArchived, archivedOnly: hasArchived && plottedBytes === 0,
    averageBytesPerBucket: !hasArchived && samples ? plottedBytes / samples : null,
    rankingTotal, focusShare, countCard: itemCount(current),
  }
}

const regions = {
  trend: "trend", ranking: "primaryList", secondary: "secondaryList", details: "detailCards",
}

/**
 * 接收通过请求序号校验的局部 data 更新。交互中的区域仅保留最新结果，
 * 其他区域立即通知渲染，目录续期和请求调度不依赖此锁。
 */
export function applySnapshot(snapshot, immediate = false) {
  const { runtime, data } = state
  for (const [key, value] of Object.entries(snapshot)) {
    if (!immediate && runtime.interactiveRegions.has(regions[key])) {
      runtime.deferredSnapshot ??= {}
      runtime.deferredSnapshot[key] = value
    } else {
      data[key] = value
    }
  }
  // 空结果和全部区域被锁时，错误提示、KPI 与最后刷新时间仍需同步。
  notify(immediate ? "selection" : "data")
}

/** 设置交互锁。区域释放时立即交付其最新缓冲，最后一把锁释放后清空缓冲。 */
export function setInteractiveRegion(name, active) {
  const { runtime } = state
  if (active) {
    runtime.interactiveRegions.add(name)
    return
  }
  const released = runtime.interactiveRegions.delete(name)
  if (released && runtime.deferredSnapshot) {
    const pending = runtime.deferredSnapshot
    runtime.deferredSnapshot = null
    applySnapshot(pending)
  }
}
