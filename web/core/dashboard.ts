import { computed, onMounted, onUnmounted, ref, watch } from "vue"
import { createApiClient, isAbortError } from "./api.ts"
import {
  state, applyDeviceCatalog, applySnapshot, deviceMissing, isLoopbackHost, presetRange, promptForController, queryParams,
  refreshRange, setFocus, setSecondary, shouldRequestLive, summaryMaxDays,
} from "./store.ts"
import type { Region, Snapshot, SwitchSettings } from "./models.ts"
import { formatDateTime } from "./utils.ts"
import { readTrend } from "./trend.ts"

const { runtime, settings, filters, analysis, autoSwitch } = state
export const api = createApiClient(() => filters.device)
const regions = { ranking: "排行", trend: "趋势", secondary: "关联分布", details: "连接明细" }
const channels = Object.keys(regions) as Region[]
let generation = 0

export const status = computed(() => {
  if (deviceMissing.value) return "所选设备暂不可用。请切回全部设备，或选择其他设备。"
  if (runtime.catalogError) return runtime.catalogError
  const failed = channels.filter(key => runtime.errors[key]).map(key => regions[key])
  if (!failed.length) return ""
  const stamp = runtime.lastUpdated ? `，仍显示 ${formatDateTime(runtime.lastUpdated)} 的数据` : ""
  return `${failed.join("、")}读取失败${stamp}。`
})

export const message = ref("")
let toastTimer: number
export function toast(text: string) {
  message.value = text
  clearTimeout(toastTimer)
  toastTimer = window.setTimeout(() => { message.value = "" }, 2800)
}

export function applySwitchBadge(config: SwitchSettings) {
  if (typeof config?.enabled !== "boolean") throw new Error("未能读取自动切换状态")
  autoSwitch.enabled = config.enabled
  autoSwitch.observeOnly = config.observeOnly === true
}

async function loadBadge() {
  autoSwitch.enabled = null
  if (!settings.mihomo?.url) return
  try {
    applySwitchBadge(await api.fetchBadge())
  } catch (error) {
    if (!isAbortError(error)) toast("未能读取自动切换状态，请打开自动切换重试")
  }
}

function stopReading() {
  api.abort("usage")
  generation++
  for (const key of channels) api.abort(key)
}

// 查询变化时只清除范围已失效的区域。进入连接明细不应让上方的趋势图闪空。
const displayed = new Map<Region, string>()
async function loadTraffic(changed = false) {
  stopReading()
  const ticket = generation
  const bounds = !changed && filters.range !== "custom"
    ? presetRange(filters.range, Date.now(), summaryMaxDays()) : filters
  const rolling = bounds.start !== filters.start || bounds.endExclusive !== filters.endExclusive
  const params = queryParams({ ...state, filters: { ...filters, ...bounds } })
  const queries = { ...params, ranking: params.aggregate }
  const signature = (key: Region) => JSON.stringify([filters.device, settings.domainGroupingEnabled, queries[key]])
  const snapshot: Partial<Snapshot> = {}
  const errors: typeof runtime.errors = {}
  runtime.loading = true
  runtime.pending.clear()
  if (changed) {
    runtime.errors = {}
    runtime.lastUpdated = 0
    for (const key of channels) {
      if (displayed.get(key) === signature(key)) continue
      applySnapshot({ [key]: [] }, true)
      displayed.delete(key)
      if (queries[key]) runtime.pending.add(key)
    }
  }

  async function collect<K extends Exclude<Region, "trend">>(key: K, request: Promise<Snapshot[K]>) {
    try {
      const rows = await request
      if (!Array.isArray(rows) ||
          rows.some(row => !row || !Number.isFinite(row.upload) || !Number.isFinite(row.download) ||
            !Number.isFinite(row.total) || (key !== "details" && (!("label" in row) || typeof row.label !== "string")))) {
        throw new Error("流量数据格式有误")
      }
      snapshot[key] = rows
    } catch (error) {
      if (!isAbortError(error)) errors[key] = error instanceof Error ? error : new Error("读取失败")
    }
  }

  async function loadTrend() {
    try {
      const result = readTrend(await api.fetchTrend(params.trend), !!params.trend.groupBy)
      snapshot.trend = result.points
      snapshot.groups = result.series
    } catch (error) {
      if (!isAbortError(error)) errors.trend = error instanceof Error ? error : new Error("趋势读取失败")
    }
  }

  // 只有用户选中排行项才查关联分布，选中关联项后才查连接。所有标签已知，可并行读取。
  const period = filters.range === "previous" ? "previous" : "current"
  const target = runtime.cycles?.[period]
  if (runtime.usage?.start !== target) runtime.usage = null
  async function loadUsage() {
    if (!target) return
    try {
      const result = await api.fetchUsage(period)
      if (ticket !== generation) return
      if (result?.start !== target || !Number.isFinite(result.usedBytes) || !result.quotaBytes) throw new Error()
      runtime.usage = result
      runtime.usageError = false
    } catch (error) {
      if (ticket === generation && !isAbortError(error)) {
        runtime.usageError = true
        runtime.usage = null
      }
    }
  }
  await Promise.all([
    loadUsage(),
    collect("ranking", api.fetchAggregate(params.aggregate)),
    loadTrend(),
    params.secondary && collect("secondary", api.fetchSecondary(params.secondary)),
    params.details && collect("details", api.fetchDetails(params.details)),
  ])
  if (ticket !== generation) return
  runtime.loading = false
  runtime.pending.clear()
  runtime.errors = errors
  if (Object.keys(errors).length === 0) runtime.lastUpdated = Date.now()
  else if (rolling || runtime.lastUpdated) return
  if (rolling) Object.assign(filters, bounds)
  if (analysis.secondary && snapshot.secondary && !snapshot.secondary.some(row => row.label === analysis.secondary)) {
    snapshot.details = []
  }
  for (const key of channels) {
    if (snapshot[key]) displayed.set(key, signature(key))
  }
  applySnapshot(snapshot, changed)
}

function canRefresh() {
  return runtime.ready && !document.hidden && !settings.open && !autoSwitch.open
}

async function renewCatalog() {
  const { domainGroupingEnabled, dailyDays } = settings
  const cycles = JSON.stringify(runtime.cycles)
  try {
    applyDeviceCatalog(await api.fetchCatalog(shouldRequestLive()))
    runtime.catalogError = ""
  } catch (error) {
    if (!isAbortError(error)) runtime.catalogError = "无法更新设备状态，请检查连接后刷新重试。"
    return
  }
  if (analysis.secondary && filters.start < runtime.minuteStart) {
    setSecondary(null)
    return
  }
  if (domainGroupingEnabled !== settings.domainGroupingEnabled ||
      cycles !== JSON.stringify(runtime.cycles) || (filters.range === "summaryMax" && dailyDays !== settings.dailyDays)) {
    reloadScope(domainGroupingEnabled !== settings.domainGroupingEnabled)
  }
}

function reloadScope(groupingChanged: boolean) {
  refreshRange()
  if (groupingChanged && analysis.dimension === "host" && analysis.focus) setFocus(null)
  else if (groupingChanged && analysis.secondary) setSecondary(null)
  else loadTraffic(true)
}

export function afterSettings(reason: "cleared" | "saved", groupingChanged = false) {
  api.abort("catalog")
  if (reason === "saved") loadBadge()
  if (reason === "cleared") displayed.clear()
  renewCatalog()
  if (reason === "cleared" && analysis.focus) {
    setFocus(null)
    return
  }
  reloadScope(groupingChanged)
}

async function boot() {
  if (runtime.loading) return
  runtime.loading = true
  runtime.catalogError = ""
  try {
    const catalog = await api.fetchCatalog()
    if (isLoopbackHost() && catalog.localControls === true) {
      const local = await api.fetchSettings()
      if (typeof local?.mihomo?.url !== "string" || typeof local.filterDirectTraffic !== "boolean") {
        throw new Error("无法读取本机配置")
      }
      Object.assign(settings, local)
      loadBadge()
    }
    applyDeviceCatalog(catalog)
  } catch (error) {
    if (!isAbortError(error)) runtime.catalogError = "无法读取看板配置，请检查服务后点击刷新重试。"
    return
  } finally {
    runtime.loading = false
  }
  runtime.ready = true
  promptForController()
  if (shouldRequestLive()) renewCatalog()
  loadTraffic(true)
}

export async function refresh(manual = true) {
  if (!runtime.ready) {
    if (manual) boot()
    return
  }
  if (!canRefresh() || runtime.loading || runtime.refreshing) return
  runtime.refreshing = manual
  try {
    await Promise.all([renewCatalog(), loadTraffic()])
  } finally {
    runtime.refreshing = false
  }
}

export function useDashboard() {
  watch(() => runtime.revision, () => {
    if (!runtime.ready) return
    if (canRefresh()) renewCatalog()
    loadTraffic(true)
  }, { flush: "sync" })
  let timer: number
  const onVisible = () => { if (!document.hidden) refresh(false) }
  onMounted(() => {
    boot()
    timer = window.setInterval(() => refresh(false), 10000)
    document.addEventListener("visibilitychange", onVisible)
  })
  onUnmounted(() => {
    window.clearInterval(timer)
    window.clearTimeout(toastTimer)
    document.removeEventListener("visibilitychange", onVisible)
    stopReading()
    for (const channel of ["catalog", "settings", "autoSwitch"]) api.abort(channel)
  })
}
