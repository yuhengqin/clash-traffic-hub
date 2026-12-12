import { computed, onMounted, onUnmounted, ref, watch } from "vue"
import { createApiClient, isAbortError } from "./api.ts"
import {
  state, applyDeviceCatalog, applySnapshot, isLoopbackHost, presetRange, queryParams,
  refreshRange, setFocus, setSecondary, shouldRequestLive, summaryMaxDays,
} from "./store.ts"
import type { Region, Snapshot, SwitchSettings } from "./models.ts"
import { formatDateTime } from "./utils.ts"

const { runtime, settings, filters, analysis, autoSwitch } = state
export const api = createApiClient(() => filters.device)
const regions = { ranking: "排行", trend: "趋势", secondary: "关联分布", details: "连接明细" }
const channels = Object.keys(regions) as Region[]
let generation = 0

export const status = computed(() => {
  if (runtime.catalogError) return runtime.catalogError
  const failed = channels.filter(key => runtime.errors[key]).map(key => regions[key])
  if (!failed.length) return ""
  const stamp = runtime.lastUpdated ? `，上次完整更新于 ${formatDateTime(runtime.lastUpdated)}` : ""
  return `${failed.join("、")}读取失败${stamp}。请调整范围或刷新重试。`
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
  generation++
  for (const key of channels) api.abort(key)
}

// 仅在所有请求完成后提交本轮结果。滚动窗口失败时保留整批旧数据与时间边界。
async function loadTraffic(changed = false) {
  stopReading()
  const ticket = generation
  const bounds = !changed && filters.range !== "custom"
    ? presetRange(filters.range, Date.now(), summaryMaxDays()) : filters
  const rolling = bounds.start !== filters.start || bounds.endExclusive !== filters.endExclusive
  const params = queryParams({ ...state, filters: { ...filters, ...bounds } })
  const snapshot: Partial<Snapshot> = {}
  const errors: typeof runtime.errors = {}
  runtime.loading = true
  if (changed) {
    runtime.errors = {}
    runtime.lastUpdated = 0
    applySnapshot({ ranking: [], trend: [], secondary: [], details: [] }, true)
  }

  async function collect<K extends Region>(key: K, request: Promise<Snapshot[K]>) {
    try {
      const rows = await request
      if (!Array.isArray(rows) || (key === "trend" && rows.length === 0) ||
          rows.some(row => !row || !Number.isFinite(row.upload) || !Number.isFinite(row.download) ||
            (key === "trend" ? !("timestamp" in row) || !Number.isFinite(row.timestamp)
              : !("total" in row) || !Number.isFinite(row.total) ||
                (key !== "details" && (!("label" in row) || typeof row.label !== "string"))))) {
        throw new Error("流量数据格式有误")
      }
      snapshot[key] = rows
    } catch (error) {
      if (!isAbortError(error)) errors[key] = error instanceof Error ? error : new Error("读取失败")
    }
  }

  // 只有用户选中排行项才查关联分布，选中关联项后才查连接。所有标签已知，可并行读取。
  await Promise.all([
    collect("ranking", api.fetchAggregate(params.aggregate)),
    collect("trend", api.fetchTrend(params.trend)),
    params.secondary && collect("secondary", api.fetchSecondary(params.secondary)),
    params.details && collect("details", api.fetchDetails(params.details)),
  ])
  if (ticket !== generation) return
  runtime.loading = false
  runtime.errors = errors
  if (Object.keys(errors).length === 0) runtime.lastUpdated = Date.now()
  else if (rolling) return
  if (rolling) Object.assign(filters, bounds)
  if (analysis.secondary && snapshot.secondary && !snapshot.secondary.some(row => row.label === analysis.secondary)) {
    snapshot.details = []
  }
  applySnapshot(snapshot, changed)
}

function canRefresh() {
  return runtime.ready && !document.hidden && !settings.open && !autoSwitch.open && !settings.required
}

async function renewCatalog() {
  const { domainGroupingEnabled, retentionDays } = settings
  try {
    applyDeviceCatalog(await api.fetchCatalog(shouldRequestLive()))
    runtime.catalogError = ""
  } catch (error) {
    if (!isAbortError(error)) runtime.catalogError = "无法更新设备状态，请检查连接后刷新重试。"
    return
  }
  if (domainGroupingEnabled !== settings.domainGroupingEnabled ||
      (filters.range === "summaryMax" && retentionDays !== settings.retentionDays)) {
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
  if (reason === "cleared" && analysis.focus) {
    setFocus(null)
    return
  }
  renewCatalog()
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
  settings.required = !runtime.hubMode && runtime.localControls && !settings.mihomo?.url
  if (settings.required) {
    settings.open = true
    return
  }
  if (shouldRequestLive()) renewCatalog()
  loadTraffic(true)
}

export function refresh(manual = true) {
  if (!runtime.ready) {
    if (manual) boot()
    return
  }
  if (!canRefresh()) return
  renewCatalog()
  if (manual || !runtime.loading) loadTraffic()
}

export function useDashboard() {
  watch(() => runtime.revision, () => {
    if (!runtime.ready || settings.required) return
    if (canRefresh()) renewCatalog()
    loadTraffic(true)
  }, { flush: "sync" })
  let timer: number
  const onVisible = () => { if (!document.hidden) refresh() }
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
