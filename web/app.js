import {
  state, applyDeviceCatalog, applySnapshot, computeDerivedMetrics, queryParams, refreshRange,
  clearSecondarySelection, isLoopbackHost, isSecondaryMissing, presetRange,
  shouldRequestLive, subscribe, summaryMaxDays,
} from "./core/store.js"
import { createApiClient, isAbortError, isPartialArchiveError } from "./core/api.js"
import { byId, escapeHTML, formatDateTime, patchHTML, toast } from "./core/utils.js"
import { mountTopbar } from "./components/topbar.js"
import { mountTrendChart } from "./components/trend-chart.js"
import { mountDrilldown } from "./components/drilldown.js"
import { mountSettings } from "./features/settings.js"
import { mountAutoSwitch } from "./features/auto-switch.js"

const REFRESH_MS = 10000
const { runtime, filters, analysis, settings, data } = state
const api = createApiClient({ getDeviceSource: () => filters.device })
const renderTopbar = mountTopbar(() => ready ? refresh(true) : boot())
const renderTrend = mountTrendChart()
const renderDrilldown = mountDrilldown(selectSecondary)
const checkSetup = mountSettings(api, afterSettings)
const autoSwitch = mountAutoSwitch(api, renderTopbar)
const regions = { ranking: "排行", trend: "趋势", secondary: "关联分布", details: "连接明细" }
let ready = false
let generation = 0
let catalogError = null
let currentScope = null
let committedWindow = null
let lastNotice = null

function status(message = "") {
  const banner = byId("statusBanner")
  const failed = Object.keys(runtime.errors).map(key => regions[key])
  if (!message && failed.length) {
    const stale = runtime.lastUpdated ? `，上次完整更新于 ${formatDateTime(runtime.lastUpdated)}` : ""
    message = `${failed.join("、")}读取失败${stale}。请调整范围或刷新重试。`
  }
  const error = message || catalogError
  banner.classList.toggle("error", Boolean(error))
  const notice = !error && runtime.notice
  patchHTML(banner, notice
    ? `<span>${escapeHTML(notice)}</span><button type="button">知道了</button>` : escapeHTML(error))
  if (lastNotice !== runtime.notice) {
    if (runtime.notice) toast(runtime.notice)
    else if (byId("liveToast").textContent === lastNotice) toast("")
    lastNotice = runtime.notice
  }
}

byId("statusBanner").addEventListener("click", event => {
  if (!event.target.closest("button")) return
  runtime.notice = null
  status()
})

function render(force = false) {
  // 即使曲线处于交互锁中，其他区域也可以显示本轮最新结果。
  const latest = runtime.deferredSnapshot ? { ...state, data: { ...data, ...runtime.deferredSnapshot } } : state
  const metrics = computeDerivedMetrics(latest)
  renderTopbar()
  renderTrend(metrics, force)
  renderDrilldown(metrics, force)
  status()
}

function queryScope() {
  return JSON.stringify([filters.device, filters.range, filters.mode, analysis.dimension,
    settings.domainGroupingEnabled, filters.range === "custom" && filters.start,
    filters.range === "custom" && filters.endExclusive])
}

function startRequest() {
  generation++
  for (const name of ["aggregate", "trend", "secondary", "details"]) api.abort(name)
  runtime.loading = true
  return generation
}

// 每轮请求独立收集错误，避免单个区域的失败清空其余区域。
async function readRows(key, request, errors) {
  try {
    const rows = await request
    if (!Array.isArray(rows)) throw new Error("流量数据格式有误")
    return rows
  } catch (error) {
    if (!isAbortError(error)) errors[key] = error
    return null
  }
}

function finishRequest(snapshot, errors, immediate) {
  runtime.loading = false
  runtime.errors = errors
  const failures = Object.values(errors)
  runtime.error = failures.find(isPartialArchiveError) ?? failures[0] ?? null
  if (!snapshot) return status()
  if (!runtime.error && snapshot.trend) runtime.lastUpdated = Date.now()
  applySnapshot(snapshot, immediate)
}

async function loadTraffic({ changed = false, reset = false } = {}) {
  const scope = queryScope()
  const replace = reset || currentScope !== scope
  const immediate = replace || changed
  // 轮询使用独立的时间边界，查询期间的下钻和缩放仍基于屏幕上的数据。
  const { start, endExclusive } = !immediate && filters.range !== "custom"
    ? presetRange(filters.range, Date.now(), summaryMaxDays()) : filters
  const rolling = !immediate && committedWindow &&
    (start !== committedWindow.start || endExclusive !== committedWindow.endExclusive)
  const scoped = { ...state, filters: { ...filters, start, endExclusive } }
  const ticket = startRequest()
  const errors = {}
  if (immediate) {
    currentScope = scope
    committedWindow = null
    runtime.deferredSnapshot = null
    runtime.errors = {}
    runtime.error = runtime.lastUpdated = null
    if (replace) data.ranking = []
    data.trend = []
    data.secondary = []
    data.details = []
    render(true)
  }
  const params = queryParams(scoped)
  const [ranking, trend] = await Promise.all([
    readRows("ranking", api.fetchAggregate(params.aggregate), errors),
    readRows("trend", api.fetchTrend(params.trend), errors),
  ])
  if (ticket !== generation) return

  // 下级请求使用本轮自己的选择。全部完成后才一起提交，旧请求不得修改当前选中项。
  const next = { ...analysis }
  const snapshot = {}
  if (ranking) snapshot.ranking = ranking
  if (trend) snapshot.trend = trend
  const previous = next.focus ?? next.preview
  if (!next.focus && ranking) {
    const keepPreview = !changed && !replace && ["primaryList", "secondaryList", "detailCards"].some(
      region => runtime.interactiveRegions.has(region)) &&
      ranking.some(item => item.label === next.preview)
    if (!keepPreview) next.preview = ranking[0]?.label ?? null
  }
  const parent = next.focus ?? next.preview
  const parentChanged = previous !== parent
  scoped.analysis = next
  const secondaryParams = queryParams(scoped).secondary
  const rows = secondaryParams ? await readRows("secondary", api.fetchSecondary(secondaryParams), errors) : []
  if (ticket !== generation) return
  if (rows) {
    snapshot.secondary = rows
    if (filters.mode === "summary") clearSecondarySelection(null, next)
    else if (!next.secondarySelected || !next.secondary) clearSecondarySelection(rows[0]?.label, next)

    // 点选项缺失时保留选择，切回有记录的时段后再查明细。
    const details = isSecondaryMissing(next, rows) ? null : queryParams(scoped).details
    const records = details ? await readRows("details", api.fetchDetails(details), errors) : []
    if (ticket !== generation) return
    if (records) snapshot.details = records
  } else if (parentChanged) {
    snapshot.secondary = []
    if (!next.secondarySelected) clearSecondarySelection(null, next)
  }

  // 跨窗口时只能整批提交，失败时保留上一轮的选择、分页、数据和时间边界。
  if (rolling && Object.keys(errors).length) return finishRequest(null, errors, false)
  committedWindow = { start, endExclusive }
  Object.assign(filters, committedWindow)
  if (parentChanged) state.lists.secondary.page = 0
  if (parentChanged || next.secondary !== analysis.secondary) {
    snapshot.details ??= []
    state.lists.detail.page = 0
  }
  Object.assign(analysis, next)
  finishRequest(snapshot, errors, immediate)
}

async function selectSecondary(label, explicit = true) {
  if (filters.mode === "summary" || (explicit && !label)) return
  const ticket = startRequest()
  runtime.notice = null
  if (explicit) Object.assign(analysis, { secondary: label, secondarySelected: true })
  else clearSecondarySelection(label)
  state.lists.detail.page = 0
  data.details = []
  if (runtime.deferredSnapshot) delete runtime.deferredSnapshot.details
  const errors = { ...runtime.errors }
  delete errors.details
  runtime.errors = errors
  status()
  renderDrilldown(computeDerivedMetrics(), true)
  const details = queryParams().details
  const rows = details ? await readRows("details", api.fetchDetails(details), errors) : []
  if (ticket !== generation) return
  finishRequest({ details: rows ?? [] }, errors, false)
}

function canRefresh() {
  return ready && !document.hidden && !settings.open && !state.autoSwitch.open && !settings.required
}

// 续期独立运行。即使上一轮明细还在传输或用户持续框选，也照常刷新设备目录。
async function renewCatalog() {
  const grouping = settings.domainGroupingEnabled
  const retention = settings.retentionDays
  try {
    const catalog = await api.fetchCatalog(shouldRequestLive())
    applyDeviceCatalog(catalog)
    catalogError = null
  } catch (error) {
    if (isAbortError(error)) return
    catalogError = "无法更新设备状态，请检查连接后刷新重试。"
  }
  renderTopbar()
  status()
  if (grouping !== settings.domainGroupingEnabled ||
      (filters.range === "summaryMax" && retention !== settings.retentionDays)) {
    refreshRange()
    loadTraffic({ reset: true })
  }
}

function refresh(manual = false) {
  if (!canRefresh()) return
  renewCatalog()
  if (!runtime.loading || manual) loadTraffic()
}

function afterSettings(reason) {
  api.abort("catalog")
  if (reason === "settings") {
    refreshRange()
    autoSwitch.loadBadge().then(renderTopbar)
  } else {
    analysis.focus = analysis.preview = null
    clearSecondarySelection()
    runtime.notice = null
    state.mobile.step = 0
  }
  renewCatalog()
  loadTraffic({ reset: true })
}

subscribe((_, reason) => {
  if (!ready) return
  if (reason !== "query") return render(reason === "selection")
  if (checkSetup()) return
  if (canRefresh()) renewCatalog()
  loadTraffic({ changed: true })
})

async function boot() {
  const refreshBtn = byId("refreshBtn")
  refreshBtn.disabled = true
  byId("dataSource").closest(".toolbar").inert = true
  byId("dashboardShell").inert = true
  try {
    const catalog = await api.fetchCatalog()
    if (isLoopbackHost() && catalog.localControls === true) {
      const local = await api.fetchSettings()
      if (typeof local?.mihomo?.url !== "string") throw new Error("无法读取本机配置")
      Object.assign(settings, local)
      if (settings.mihomo.url) await autoSwitch.loadBadge()
    }
    applyDeviceCatalog(catalog)
  } catch (error) {
    if (!isAbortError(error)) status("无法读取看板配置，请检查服务后点击刷新重试。")
    return
  } finally {
    refreshBtn.disabled = false
  }
  ready = true
  byId("dataSource").closest(".toolbar").inert = false
  byId("dashboardShell").inert = false
  renderTopbar()
  if (checkSetup()) return
  if (shouldRequestLive()) renewCatalog()
  loadTraffic()
}

window.setInterval(() => refresh(), REFRESH_MS)
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) refresh(true)
})
boot()
