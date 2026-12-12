const drilldownConfig = {
  process: {
    countLabel: "应用",
    primaryTitle: "应用排行",
    secondaryColumn: "访问主机",
    buildSecondaryTitle: (primary) => (primary ? `${primary} 访问的主机` : "访问主机"),
    buildDetailTitle: (primary, secondary) =>
      primary && secondary ? `${primary} / ${secondary} 的连接明细` : "连接明细",
  },
  device: {
    countLabel: "设备",
    primaryTitle: "设备排行",
    secondaryColumn: "访问主机",
    buildSecondaryTitle: (primary) => (primary ? `${primary} 访问的主机` : "访问主机"),
    buildDetailTitle: (primary, secondary) =>
      primary && secondary ? `${primary} / ${secondary} 的连接明细` : "连接明细",
  },
  host: {
    countLabel: "主机",
    primaryTitle: "主机排行",
    secondaryColumn: "访问设备",
    buildSecondaryTitle: (primary) => (primary ? `${primary} 的访问设备` : "访问设备"),
    buildDetailTitle: (primary, secondary) =>
      primary && secondary ? `${primary} / ${secondary} 的连接明细` : "连接明细",
  },
  outbound: {
    countLabel: "代理",
    primaryTitle: "代理排行",
    secondaryColumn: "目标主机",
    buildSecondaryTitle: (primary) => (primary ? `${primary} 命中的目标主机` : "目标主机"),
    buildDetailTitle: (primary, secondary) =>
      primary && secondary ? `${primary} / ${secondary} 的连接明细` : "连接明细",
  },
  rule: {
    countLabel: "规则",
    primaryTitle: "规则排行",
    secondaryColumn: "目标主机",
    buildSecondaryTitle: (primary) => (primary ? `${primary} 命中的目标主机` : "目标主机"),
    buildDetailTitle: (primary, secondary) =>
      primary && secondary ? `${primary} / ${secondary} 的连接明细` : "连接明细",
  },
}

const DIMENSION_STORAGE_KEY = "traffic-monitor:selected-dimension"
const RANGE_STORAGE_KEY = "traffic-monitor:selected-range"
const MODE_STORAGE_KEY = "traffic-monitor:display-mode"
const SOURCE_STORAGE_KEY = "traffic-monitor:data-source"
const PAGE_SIZE = 50
const REFRESH_MS = 10000
const autoSwitchStatusLabels = {
  switched: "已切换目标节点",
  skipped: "无需切换",
  error: "切换失败",
  restored: "已恢复原节点",
  restore_skipped: "恢复已取消",
  restore_error: "恢复失败",
}

const elements = {
  dataSource: document.getElementById("dataSource"),
  dimension: document.getElementById("dimension"),
  dimensionTabs: Array.from(document.querySelectorAll(".dimension-tab")),
  range: document.getElementById("range"),
  start: document.getElementById("start"),
  end: document.getElementById("end"),
  modeTabs: Array.from(document.querySelectorAll(".mode-tab")),
  statusBanner: document.getElementById("statusBanner"),
  runtimeSummary: document.getElementById("runtimeSummary"),
  selectionPath: document.getElementById("selectionPath"),
  deviceStatus: document.getElementById("deviceStatus"),
  lastRefresh: document.getElementById("lastRefresh"),
  clearScope: document.getElementById("clearScope"),
  archiveNotice: document.getElementById("archiveNotice"),
  primarySearch: document.getElementById("primarySearch"),
  primaryPager: document.getElementById("primaryPager"),
  secondaryPager: document.getElementById("secondaryPager"),
  detailPager: document.getElementById("detailPager"),
  settingsModal: document.getElementById("settingsModal"),
  settingsPanel: document.getElementById("settingsPanel"),
  settingsTitle: document.getElementById("settingsTitle"),
  settingsDescription: document.getElementById("settingsDescription"),
  settingsForm: document.getElementById("settingsForm"),
  settingsError: document.getElementById("settingsError"),
  autoSwitchError: document.getElementById("autoSwitchError"),
  settingsUrl: document.getElementById("settingsUrl"),
  settingsSecret: document.getElementById("settingsSecret"),
  settingsSaveBtn: document.getElementById("settingsSaveBtn"),
  settingsCancelBtn: document.getElementById("settingsCancelBtn"),
  domainGroupingEnabled: document.getElementById("domainGroupingEnabled"),
  retentionDays: document.getElementById("retentionDays"),
  filterDirectTraffic: document.getElementById("filterDirectTraffic"),
  settingsCloseBtn: document.getElementById("settingsCloseBtn"),
  settingsBtn: document.getElementById("settingsBtn"),
  autoSwitchBtn: document.getElementById("autoSwitchBtn"),
  autoSwitchModal: document.getElementById("autoSwitchModal"),
  autoSwitchPanel: document.getElementById("autoSwitchPanel"),
  autoSwitchForm: document.getElementById("autoSwitchForm"),
  autoSwitchEnabled: document.getElementById("autoSwitchEnabled"),
  autoRestoreEnabled: document.getElementById("autoRestoreEnabled"),
  autoSwitchThreshold: document.getElementById("autoSwitchThreshold"),
  autoSwitchCooldown: document.getElementById("autoSwitchCooldown"),
  autoRestoreQuietMinutes: document.getElementById("autoRestoreQuietMinutes"),
  autoSwitchRefreshBtn: document.getElementById("autoSwitchRefreshBtn"),
  autoSwitchSaveBtn: document.getElementById("autoSwitchSaveBtn"),
  autoSwitchCancelBtn: document.getElementById("autoSwitchCancelBtn"),
  autoSwitchCloseBtn: document.getElementById("autoSwitchCloseBtn"),
  autoSwitchGroupsBody: document.getElementById("autoSwitchGroupsBody"),
  autoSwitchEventsBody: document.getElementById("autoSwitchEventsBody"),
  dashboardShell: document.getElementById("dashboardShell"),
  refreshBtn: document.getElementById("refreshBtn"),
  countLabel: document.getElementById("countLabel"),
  primaryTitle: document.getElementById("primaryTitle"),
  countValue: document.getElementById("countValue"),
  uploadValue: document.getElementById("uploadValue"),
  downloadValue: document.getElementById("downloadValue"),
  totalValue: document.getElementById("totalValue"),
  tableBody: document.getElementById("tableBody"),
  trendCanvas: document.getElementById("trendCanvas"),
  trendTooltip: document.getElementById("trendTooltip"),
  trendAxis: document.getElementById("trendAxis"),
  secondaryTitle: document.getElementById("secondaryTitle"),
  secondaryHeader: document.getElementById("secondaryHeader"),
  detailTitle: document.getElementById("detailTitle"),
  detailSearch: document.getElementById("detailSearch"),
  secondaryBody: document.getElementById("secondaryBody"),
  secondaryChart: document.getElementById("secondaryChart"),
  detailCards: document.getElementById("detailCards"),
}

const state = {
  source: "local",
  localDeviceId: "local",
  hubMode: false,
  localControls: false,
  devices: [],
  lastTrendPoints: [],
  trendPlotPoints: [],
  trendHoverIndex: -1,
  primaryRows: [],
  secondaryRows: [],
  detailRows: [],
  selectedPrimary: null,
  focus: null,
  chartFocus: null,
  pages: { primary: 0, secondary: 0, detail: 0 },
  pending: false,
  lastRefresh: null,
  secondarySeq: 0,
  selectedSecondary: null,
  loadSeq: 0,
  detailSeq: 0,
  mihomoSettings: {
    url: "",
    secret: "",
  },
  domainGroupingEnabled: false,
  filterDirectTraffic: false,
  retentionDays: 30,
  summaryRangeDays: 120,
  mode: "detail",
  settingsOpen: false,
  settingsRequired: false,
  autoSwitchOpen: false,
  autoSwitch: {
    seq: 0,
    groupsReady: false,
    draftTargets: null,
    editedFields: new Set(),
    enabled: false,
    thresholdBytesPerMinute: 0,
    cooldownSeconds: 0,
    restoreEnabled: false,
    restoreQuietMinutes: 0,
    groupTargets: [],
    groups: [],
    events: [],
  },
}

function isValidDimension(value) {
  return Object.prototype.hasOwnProperty.call(drilldownConfig, value)
}

function loadStoredDimension() {
  try {
    const value = window.localStorage.getItem(DIMENSION_STORAGE_KEY)
    return isValidDimension(value) ? value : null
  } catch (error) {
    console.warn("Failed to load stored dimension", error)
    return null
  }
}

function persistSelectedDimension(value) {
  if (!isValidDimension(value)) return

  try {
    window.localStorage.setItem(DIMENSION_STORAGE_KEY, value)
  } catch (error) {
    console.warn("Failed to persist selected dimension", error)
  }
}

function loadStoredRange() {
  try {
    return window.localStorage.getItem(RANGE_STORAGE_KEY)
  } catch (error) {
    console.warn("Failed to load stored range", error)
    return null
  }
}

function persistSelectedRange(value) {
  try {
    window.localStorage.setItem(RANGE_STORAGE_KEY, value)
  } catch (error) {
    console.warn("Failed to persist selected range", error)
  }
}

function loadStoredMode() {
  try {
    const value = window.localStorage.getItem(MODE_STORAGE_KEY)
    return value === "summary" || value === "detail" ? value : null
  } catch (error) {
    console.warn("Failed to load stored mode", error)
    return null
  }
}

function persistSelectedMode(value) {
  if (value !== "summary" && value !== "detail") return

  try {
    window.localStorage.setItem(MODE_STORAGE_KEY, value)
  } catch (error) {
    console.warn("Failed to persist selected mode", error)
  }
}

function formatDateTime(timestamp) {
  if (!Number.isFinite(timestamp)) return "--"
  const date = new Date(timestamp)
  const pad = (value) => String(value).padStart(2, "0")
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function formatTrendAxisTick(timestamp, spanMs) {
  if (!Number.isFinite(timestamp)) return "--"
  const date = new Date(timestamp)
  const pad = (value) => String(value).padStart(2, "0")
  const monthDay = `${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
  const hourMinute = `${pad(date.getHours())}:${pad(date.getMinutes())}`

  if (spanMs === 0) return `${monthDay} ${hourMinute}`
  if (spanMs < 86400000) return hourMinute
  if (spanMs < 604800000) return `${monthDay} ${hourMinute}`
  return monthDay
}

function getTrendTickIndexes(pointCount, targetCount = 5) {
  if (pointCount <= 0) return []
  if (pointCount === 1) return [0]

  const ticks = Math.min(pointCount, targetCount)
  return Array.from(
    new Set(
      Array.from({ length: ticks }, (_, index) =>
        Math.round(((pointCount - 1) * index) / Math.max(ticks - 1, 1)),
      ),
    ),
  )
}

function updateTrendAxisLabels(points) {
  if (!points.length) {
    elements.trendAxis.innerHTML = '<span>--</span><span>--</span><span>--</span><span>--</span><span>--</span>'
    return
  }

  const startPoint = points[0]
  const endPoint = points[points.length - 1]
  const spanMs = Math.max(endPoint.timestamp - startPoint.timestamp, 0)
  const tickCount = Math.max(2, Math.min(5, Math.floor(elements.trendAxis.clientWidth / 76)))
  const tickMarkup = getTrendTickIndexes(points.length, tickCount)
    .map((index) => `<span>${escapeHTML(formatTrendAxisTick(points[index].timestamp, spanMs))}</span>`)
    .join("")

  elements.trendAxis.innerHTML = tickMarkup
}

function updateCustomInputs() {
  const range = Number(elements.range.value)
  if (range === -1) return
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const days = range === 0 ? 1 : range / 86400000
  const last = new Date(today)
  if (range === 86400000) last.setDate(last.getDate() - 1)
  const first = new Date(last)
  first.setDate(first.getDate() - days + 1)
  last.setHours(23, 59)
  elements.start.value = formatDateTime(first.getTime()).replace(" ", "T")
  elements.end.value = formatDateTime(last.getTime()).replace(" ", "T")
}

function getTimeRange() {
  return {
    start: new Date(elements.start.value).getTime(),
    end: new Date(elements.end.value).getTime() + 59999,
  }
}

function syncModeUI() {
  if (elements.dimension.value === "process" && state.mode === "summary") state.mode = "detail"
  document.body.classList.toggle("summary-mode", state.mode === "summary")
  elements.modeTabs.forEach((tab) => {
    tab.disabled = tab.dataset.mode === "summary" && elements.dimension.value === "process"
    tab.title = tab.disabled ? "应用维度仅支持细节模式" : ""
    tab.classList.toggle("active", tab.dataset.mode === state.mode)
    tab.setAttribute("aria-pressed", String(tab.dataset.mode === state.mode))
  })
  if (elements.secondaryChart) {
    elements.secondaryChart.classList.toggle("hidden", state.mode !== "summary")
  }
  syncRangeOptions()
}

function syncRangeOptions() {
  state.summaryRangeDays = Math.max(1, Math.min(1460, Math.round(state.retentionDays * 4)))
  let summaryOption = elements.range.querySelector("option[data-summary-range]")
  if (!summaryOption) {
    summaryOption = document.createElement("option")
    summaryOption.dataset.summaryRange = "1"
    elements.range.add(summaryOption)
  }
  const value = String(state.summaryRangeDays * 86400000)
  const duplicate = Array.from(elements.range.options).some((option) => option !== summaryOption && option.value === value)
  summaryOption.value = value
  summaryOption.textContent = `${state.summaryRangeDays} 天`
  summaryOption.hidden = duplicate || (state.mode !== "summary" && !summaryOption.selected)
  updateCustomInputs()
}

function applyMode(mode) {
  if (mode !== "detail" && mode !== "summary") return
  state.mode = mode
  syncModeUI()
}

function bucketSize(start, end) {
  const range = end - start
  let size = 60000
  if (range <= 3600000) size = 60000
  else if (range <= 86400000) size = 300000
  else if (range <= 604800000) size = 3600000
  else size = 86400000
  return size
}

function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B"
  const units = ["B", "KB", "MB", "GB", "TB"]
  let value = bytes
  let idx = 0
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024
    idx += 1
  }
  return `${value.toFixed(value >= 10 || idx === 0 ? 0 : 1)} ${units[idx]}`
}

function bytesToMegabytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return ""
  return String(Math.round(bytes / (1024 * 1024)))
}

function megabytesToBytes(value) {
  const parsed = Number(value)
  if (!Number.isFinite(parsed) || parsed <= 0) return 0
  return Math.round(parsed * 1024 * 1024)
}

function secondsToMinutes(value) {
  if (!Number.isFinite(value) || value <= 0) return ""
  return String(Math.round(value / 60))
}

function escapeHTML(text) {
  return String(text ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;")
}

function renderTruncatedText(text, className = "", fallback = "Unknown") {
  const value = String(text || fallback)
  const safe = escapeHTML(value)
  const cls = className ? `truncate ${className}` : "truncate"
  return `<span class="${cls}" title="${safe}">${safe}</span>`
}

function setStatus(text, isError = false) {
  if (!text) {
    elements.statusBanner.textContent = ""
    elements.statusBanner.classList.add("hidden")
    elements.statusBanner.classList.remove("error")
    return
  }

  elements.statusBanner.textContent = text
  elements.statusBanner.classList.toggle("error", Boolean(isError))
  elements.statusBanner.classList.remove("hidden")
}

function syncDimensionTabs() {
  elements.dimensionTabs.forEach((button) => {
    button.classList.toggle("active", button.dataset.dimension === elements.dimension.value)
    button.setAttribute("aria-pressed", String(button.dataset.dimension === elements.dimension.value))
  })
}

function isLoopbackHost() {
  return ["localhost", "127.0.0.1", "[::1]", "::1"].includes(window.location.hostname)
}

function isMultiDeviceMode() {
  return state.hubMode || state.devices.length > 1
}

function canUseLocalControls() {
  return state.localControls && state.source === state.localDeviceId
}

function requiresMihomoSetup() {
  return !state.hubMode && canUseLocalControls() && !state.mihomoSettings.url
}

function deviceName(id) {
  const device = state.devices.find((item) => item.deviceId === id)
  const name = device?.displayName || id
  if (name !== id) return name
  const names = { mac: "Mac", windows: "Windows", local: "本机" }
  return Object.hasOwn(names, id) ? names[id] : id
}

function primaryName(label) {
  return elements.dimension.value === "device" ? deviceName(label) : label
}

function secondaryName(label) {
  return elements.dimension.value === "host" && !state.domainGroupingEnabled ? deviceName(label) : label
}

function syncSourceControls() {
  for (const button of [elements.settingsBtn, elements.autoSwitchBtn]) {
    const disabled = !canUseLocalControls() || (button === elements.autoSwitchBtn && !state.mihomoSettings.url)
    button.disabled = disabled
    button.classList.toggle("hidden", disabled)
  }
}

function loadCatalog() {
  const { start, end } = getTimeRange()
  const now = Date.now()
  const live = !document.hidden && start <= now && now <= end && (!state.hubMode || state.source !== state.localDeviceId)
  return fetchJSON("/api/devices", { live: live ? 1 : undefined })
}

function applyDeviceCatalog(catalog, initial = false) {
  if (!catalog?.localDeviceId || !Array.isArray(catalog.devices)) throw new Error("无法读取设备列表，请刷新重试")
  state.devices = catalog.devices
  state.localControls = isLoopbackHost() && Boolean(catalog.localControls)
  state.domainGroupingEnabled = Boolean(catalog.domainGroupingEnabled)
  if (catalog.retentionDays !== state.retentionDays) {
    state.retentionDays = catalog.retentionDays
    syncRangeOptions()
  }
  state.hubMode = Boolean(catalog.hubMode)
  state.localDeviceId = catalog.localDeviceId
  const options = isMultiDeviceMode()
    ? [new Option("全部设备", "all"), ...state.devices.map((device) =>
        new Option(deviceName(device.deviceId), device.deviceId))]
    : [new Option("本机", state.localDeviceId)]
  const available = options.map((option) => option.value)
  if (initial) {
    let savedSource
    try {
      savedSource = window.localStorage.getItem(SOURCE_STORAGE_KEY)
    } catch (error) {
      console.warn("无法读取上次选择的设备", error)
    }
    const requested = new URLSearchParams(window.location.search).get("device")
    state.source = [requested, savedSource].find((id) => available.includes(id)) ||
      (state.hubMode ? "all" : state.localDeviceId)
  }
  if (!available.includes(state.source)) throw new Error("所选设备暂不可用，请重新选择设备")
  const previous = elements.dataSource.options
  if (previous.length !== options.length || options.some((o, i) => previous[i].value !== o.value || previous[i].text !== o.text)) {
    elements.dataSource.replaceChildren(...options)
  }
  elements.dataSource.value = state.source
  syncSourceControls()
  syncContextSummary()
}

function shortTime(timestamp) {
  return formatDateTime(timestamp).slice(5)
}

function syncContextSummary() {
  elements.deviceStatus.innerHTML = state.devices.filter((d) =>
    state.source === "all" || state.source === d.deviceId).map((d) => {
    const stale = d.status !== "online"
    const text = d.isLocal ? (state.hubMode ? "中心在线" : "服务在线")
      : d.status === "waiting" ? "等待上报" : stale ? "离线或休眠" : "在线"
    const time = d.isLocal ? d.lastBucketEnd - 60000 : d.lastSeenAt
    const stamp = time > 0 ? shortTime(time) : ""
    const title = d.isLocal ? "最近流量分钟" : "最近联系"
    const upload = !d.isLocal && d.lastUploadAt ? ` · 最近上传流量 ${formatDateTime(d.lastUploadAt)}` : ""
    return `<span class="device-item${stale ? " stale" : ""}" title="${title} ${stamp || "暂无"}${upload}">
      <b>${escapeHTML(deviceName(d.deviceId))}</b> ${text} ${stamp ? `<time>${d.isLocal ? "流量" : "联系"} ${stamp}</time>` : ""}
    </span>`
  }).join("")
  if (canUseLocalControls()) elements.autoSwitchBtn.title = buildAutoSwitchSummary()
  const config = drilldownConfig[elements.dimension.value]
  const scope = state.focus ? primaryName(state.focus) : `全部${config.countLabel}`
  const source = state.source === "all" ? "全部设备" : deviceName(state.source)
  elements.selectionPath.textContent = elements.dimension.value === "device"
    ? (state.focus ? primaryName(state.focus) : source) : `${source} · ${scope}`
  elements.selectionPath.title = elements.selectionPath.textContent
  elements.clearScope.classList.toggle("hidden", !state.focus)
}

function buildAutoSwitchSummary() {
  if (!state.mihomoSettings.url) return "连接 Mihomo 后可配置自动切换预案"
  if (!state.autoSwitch.enabled) return "尚未启用自动切换预案"

  const enabledGroups = state.autoSwitch.groupTargets.filter((group) => group.enabled).length
  const threshold = formatBytes(state.autoSwitch.thresholdBytesPerMinute || 0)
  const cooldownMinutes = Math.max(0, Math.round(Number(state.autoSwitch.cooldownSeconds || 0) / 60))
  const parts = [
    `阈值 ${threshold}/分钟`,
    `冷却 ${cooldownMinutes} 分钟`,
    `策略组 ${enabledGroups} 个`,
  ]

  if (state.autoSwitch.restoreEnabled) {
    parts.push(`自动恢复 ${Number(state.autoSwitch.restoreQuietMinutes || 0)} 分钟`)
  }

  return parts.join(" · ")
}

function updateViewHints() {
  const config = drilldownConfig[elements.dimension.value] || drilldownConfig.device
  const groupedHostMode = elements.dimension.value === "host" && state.domainGroupingEnabled

  const primary = state.selectedPrimary ? primaryName(state.selectedPrimary) : null
  const secondary = state.selectedSecondary ? secondaryName(state.selectedSecondary) : null
  const secondaryColumn = groupedHostMode ? "子域名" : config.secondaryColumn
  const secondaryTitle = groupedHostMode
    ? (primary ? `${primary} 的子域名` : "子域名")
    : config.buildSecondaryTitle(primary)
  const detailTitle = config.buildDetailTitle(primary, secondary)
  elements.primarySearch.placeholder = `搜索${config.countLabel}`
  elements.detailSearch.placeholder = `搜索${secondaryColumn}`

  elements.countLabel.textContent = state.focus ? `全部${config.countLabel}` : config.countLabel
  elements.primaryTitle.textContent = config.primaryTitle
  elements.secondaryHeader.textContent = secondaryColumn
  elements.secondaryTitle.textContent = secondaryTitle
  elements.secondaryTitle.title = secondaryTitle
  elements.detailTitle.textContent = detailTitle
  elements.detailTitle.title = detailTitle

  syncDimensionTabs()
  syncContextSummary()
}

async function fetchJSON(path, params) {
  const url = new URL(path, window.location.origin)
  Object.entries(params || {}).forEach(([key, value]) => {
    if (value !== undefined && value !== null) {
      url.searchParams.set(key, String(value))
    }
  })

  if (path.startsWith("/api/traffic/")) url.searchParams.set("device", state.source)
  const response = await fetch(url)
  if (!response.ok) {
    const payload = await response.json().catch(() => ({}))
    throw new Error(payload.error || `Request failed: ${response.status}`)
  }
  return response.json()
}

async function sendJSON(path, method, payload) {
  const response = await fetch(path, {
    method,
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify(payload || {}),
  })
  if (!response.ok) {
    const errorPayload = await response.json().catch(() => ({}))
    throw new Error(errorPayload.error || `Request failed: ${response.status}`)
  }
  return response.json()
}

function syncSettingsForm() {
  elements.settingsUrl.required = !state.hubMode
  elements.settingsError.textContent = ""
  elements.settingsUrl.value = state.mihomoSettings.url || ""
  elements.settingsSecret.value = state.mihomoSettings.secret || ""
  elements.domainGroupingEnabled.checked = Boolean(state.domainGroupingEnabled)
  elements.filterDirectTraffic.checked = Boolean(state.filterDirectTraffic)
  elements.retentionDays.value = state.retentionDays
}

function syncSettingsUI() {
  syncSourceControls()
  const panelVisible = state.settingsOpen || state.settingsRequired
  elements.settingsModal.classList.toggle("hidden", !panelVisible)
  elements.settingsModal.setAttribute("aria-hidden", String(!panelVisible))
  elements.dashboardShell.classList.toggle("hidden", state.settingsRequired)
  elements.runtimeSummary.classList.toggle("hidden", state.settingsRequired)
  elements.settingsCancelBtn.classList.toggle("hidden", state.settingsRequired)
  elements.settingsCloseBtn.classList.toggle("hidden", state.settingsRequired)

  if (state.settingsRequired) {
    elements.settingsTitle.textContent = "连接 Mihomo"
    elements.settingsDescription.textContent =
      "当前还没有可用的 Mihomo 连接设置。先填写 Mihomo Controller 地址和 Secret，保存后再开始采集。"
    elements.settingsSaveBtn.textContent = "保存并连接"
  } else {
    elements.settingsTitle.textContent = "更新设置"
    elements.settingsDescription.textContent =
      state.hubMode ? "仅接收其他设备的流量时，控制器地址和密钥都可留空。" : "保存后会立即用于后续采集。"
    elements.settingsSaveBtn.textContent = "保存修改"
  }

  syncContextSummary()
}

function syncAutoSwitchUI() {
  elements.autoSwitchModal.classList.toggle("hidden", !state.autoSwitchOpen)
  elements.autoSwitchModal.setAttribute("aria-hidden", String(!state.autoSwitchOpen))
}

function mergeAutoSwitchGroups(groups, groupTargets) {
  const savedTargets = new Map(
    (groupTargets || []).map((item) => [
      item.groupName,
      {
        enabled: Boolean(item.enabled),
        targetProxy: item.targetProxy || "",
      },
    ]),
  )

  return (groups || []).map((group) => {
    const all = group.all || []
    const saved = savedTargets.get(group.name) || {}
    return {
      ...group,
      all,
      enabled: Boolean(saved.enabled),
      targetProxy: saved.targetProxy || group.now || all[0] || "",
    }
  })
}

function syncAutoSwitchForm(editedFields) {
  function fill(field, value) {
    if (editedFields?.has(field)) return
    if (field.type === "checkbox") field.checked = Boolean(value)
    else field.value = value
  }

  fill(elements.autoSwitchEnabled, state.autoSwitch.enabled)
  fill(elements.autoRestoreEnabled, state.autoSwitch.restoreEnabled)
  fill(elements.autoSwitchThreshold, bytesToMegabytes(state.autoSwitch.thresholdBytesPerMinute))
  fill(elements.autoSwitchCooldown, secondsToMinutes(state.autoSwitch.cooldownSeconds))
  fill(elements.autoRestoreQuietMinutes, Number(state.autoSwitch.restoreQuietMinutes || 0))
  renderAutoSwitchGroups()
  renderAutoSwitchEvents()
}

function applyAutoSwitchDefaults() {
  if (!elements.autoSwitchEnabled.checked) return

  const currentThreshold = Number(elements.autoSwitchThreshold.value || 0)
  if (currentThreshold <= 0 || currentThreshold === 500) {
    elements.autoSwitchThreshold.value = "100"
  }
  if (Number(elements.autoSwitchCooldown.value || 0) <= 0) {
    elements.autoSwitchCooldown.value = "10"
  }
}

function applyAutoRestoreDefaults() {
  if (!elements.autoRestoreEnabled.checked) return

  if (Number(elements.autoRestoreQuietMinutes.value || 0) <= 0) {
    elements.autoRestoreQuietMinutes.value = "5"
  }
}

function formatAutoSwitchStatus(status) {
  return autoSwitchStatusLabels[status] || status || "--"
}

function renderAutoSwitchGroups() {
  if (!state.mihomoSettings.url) {
    elements.autoSwitchGroupsBody.innerHTML =
      '<tr><td colspan="5" class="empty">连接 Mihomo 后加载可控策略组</td></tr>'
    return
  }

  if (!state.autoSwitch.groups.length) {
    elements.autoSwitchGroupsBody.innerHTML =
      '<tr><td colspan="5" class="empty">当前没有可控策略组，仅展示 select 和 fallback</td></tr>'
    return
  }

  elements.autoSwitchGroupsBody.innerHTML = state.autoSwitch.groups
    .map((group) => {
      const missing = group.targetProxy && !group.all.includes(group.targetProxy)
      const options = (missing ? [group.targetProxy, ...group.all] : group.all)
        .map((proxy) => {
          const selected = proxy === group.targetProxy ? " selected" : ""
          return `<option value="${escapeHTML(proxy)}"${selected}>${escapeHTML(proxy)}${missing && selected ? "（暂不可用）" : ""}</option>`
        })
        .join("")

      return `
        <tr data-group-name="${escapeHTML(group.name)}">
          <td>
            <input class="auto-switch-group-enabled" type="checkbox" ${group.enabled ? "checked" : ""} />
          </td>
          <td><div class="mono">${renderTruncatedText(group.name, "host", "-")}</div></td>
          <td><span class="chip route">${escapeHTML(group.type)}</span></td>
          <td><div class="mono">${renderTruncatedText(group.now || "-", "host", "-")}</div></td>
          <td>
            <select class="auto-switch-target-select">
              ${options}
            </select>
          </td>
        </tr>
      `
    })
    .join("")
}

function renderAutoSwitchEvents() {
  if (!state.autoSwitch.events.length) {
    elements.autoSwitchEventsBody.innerHTML =
      '<div class="detail-empty">当前还没有自动切换记录</div>'
    return
  }

  elements.autoSwitchEventsBody.innerHTML = state.autoSwitch.events
    .slice(0, 50)
    .map((event) => {
      const isRestoreEvent = !event.host && Number(event.totalBytes || 0) === 0
      const results = (event.results || [])
        .map((result) => {
          const extra = result.message ? ` · ${escapeHTML(result.message)}` : ""
          return `<div class="auto-switch-result">${escapeHTML(result.groupName)} -> ${escapeHTML(result.targetProxy)} · ${escapeHTML(formatAutoSwitchStatus(result.status))}${extra}</div>`
        })
        .join("")

      const errorLine = event.error
        ? `<div class="auto-switch-event-error">${escapeHTML(event.error)}</div>`
        : ""
      const title = isRestoreEvent ? "自动恢复检查" : event.host || "Unknown"
      const trafficLine = isRestoreEvent
        ? `<span>静默窗口到期后检查恢复条件</span>`
        : `<span>分钟累计 ${escapeHTML(formatBytes(event.totalBytes || 0))}</span>`

      return `
        <article class="auto-switch-event-card">
          <div class="auto-switch-event-top">
            <strong>${escapeHTML(title)}</strong>
            <span>${escapeHTML(formatDateTime(event.triggeredAt))}</span>
          </div>
          <div class="auto-switch-event-meta">
            ${trafficLine}
            <span>窗口 ${escapeHTML(formatDateTime(event.windowStart))} - ${escapeHTML(formatDateTime(event.windowEnd))}</span>
          </div>
          <div class="auto-switch-result-list">${results || '<div class="auto-switch-result">没有执行记录</div>'}</div>
          ${errorLine}
        </article>
      `
    })
    .join("")
}

function applySwitchSettings(settings) {
  state.autoSwitch.enabled = Boolean(settings.enabled)
  state.autoSwitch.thresholdBytesPerMinute = Number(settings.thresholdBytesPerMinute || 0)
  state.autoSwitch.cooldownSeconds = Number(settings.cooldownSeconds || 0)
  state.autoSwitch.restoreEnabled = Boolean(settings.restoreEnabled)
  state.autoSwitch.restoreQuietMinutes = Number(settings.restoreQuietMinutes || 0)
  state.autoSwitch.groupTargets = Array.isArray(settings.groupTargets) ? settings.groupTargets : []
  syncContextSummary()
}

async function refreshAutoSwitchData() {
  const seq = ++state.autoSwitch.seq
  const initialLoad = state.autoSwitch.draftTargets === null
  if (!initialLoad && state.autoSwitch.groupsReady) {
    state.autoSwitch.draftTargets = collectAutoSwitchGroupTargets()
  }
  state.autoSwitch.groupsReady = false
  elements.autoSwitchSaveBtn.disabled = true
  elements.autoSwitchRefreshBtn.disabled = true
  elements.autoSwitchError.textContent = ""
  elements.autoSwitchGroupsBody.innerHTML = '<tr><td colspan="5" class="empty">正在读取策略组…</td></tr>'
  try {
    const [settings, groups, events] = await Promise.all([
      fetchJSON("/api/auto-switch/settings"),
      fetchJSON("/api/auto-switch/groups"),
      fetchJSON("/api/auto-switch/events"),
    ])
    if (seq !== state.autoSwitch.seq) return
    if (initialLoad) {
      applySwitchSettings(settings)
      state.autoSwitch.draftTargets = state.autoSwitch.groupTargets
    }
    state.autoSwitch.events = Array.isArray(events) ? events : []
    state.autoSwitch.groups = mergeAutoSwitchGroups(groups, state.autoSwitch.draftTargets)
    if (initialLoad) {
      syncAutoSwitchForm(state.autoSwitch.editedFields)
    } else {
      renderAutoSwitchGroups()
      renderAutoSwitchEvents()
    }
    state.autoSwitch.groupsReady = state.autoSwitch.groups.length > 0
    elements.autoSwitchSaveBtn.disabled = !state.autoSwitch.groupsReady
  } catch {
    if (seq !== state.autoSwitch.seq) return
    elements.autoSwitchGroupsBody.innerHTML = '<tr><td colspan="5" class="empty">策略组暂不可用</td></tr>'
    elements.autoSwitchError.textContent = "未能完整读取配置，已暂停保存。请检查控制器连接后刷新策略组。"
  } finally {
    if (seq === state.autoSwitch.seq) elements.autoSwitchRefreshBtn.disabled = false
  }
}

function collectAutoSwitchGroupTargets() {
  const rows = Array.from(elements.autoSwitchGroupsBody.querySelectorAll("tr[data-group-name]"))
  const targets = rows.map((row) => {
    const groupName = row.dataset.groupName || ""
    const enabled = row.querySelector(".auto-switch-group-enabled")?.checked || false
    const targetProxy = row.querySelector(".auto-switch-target-select")?.value || ""
    return { groupName, enabled, targetProxy }
  })
  const seen = new Set(targets.map((target) => target.groupName))
  const previous = state.autoSwitch.draftTargets ?? state.autoSwitch.groupTargets
  return targets.concat(previous.filter((target) => !seen.has(target.groupName)))
}

async function loadSettings() {
  if (state.localControls) {
    const settings = await fetchJSON("/api/settings")
    state.mihomoSettings = settings.mihomo
    state.domainGroupingEnabled = settings.domainGroupingEnabled
    state.filterDirectTraffic = settings.filterDirectTraffic
    state.retentionDays = settings.retentionDays
  }
  syncModeUI()
  state.settingsRequired = requiresMihomoSetup()
  state.settingsOpen = state.settingsRequired
  syncSettingsForm()
  syncSettingsUI()
}

function openSettingsPanel() {
  if (!canUseLocalControls()) return
  state.settingsOpen = true
  state.autoSwitchOpen = false
  syncSettingsForm()
  syncSettingsUI()
  syncAutoSwitchUI()
  elements.settingsUrl.focus()
}

function closeSettingsPanel() {
  if (state.settingsRequired) return
  state.settingsOpen = false
  syncSettingsForm()
  syncSettingsUI()
}

function openAutoSwitchPanel() {
  if (!canUseLocalControls()) return
  state.autoSwitchOpen = true
  state.autoSwitch.draftTargets = null
  state.autoSwitch.editedFields.clear()
  state.settingsOpen = false
  syncAutoSwitchForm()
  syncSettingsUI()
  syncAutoSwitchUI()
  refreshAutoSwitchData()
  elements.autoSwitchThreshold.focus()
}

function closeAutoSwitchPanel() {
  state.autoSwitch.seq++
  state.autoSwitchOpen = false
  syncAutoSwitchForm()
  syncAutoSwitchUI()
}

function handleModalClose(event) {
  const type = event.target?.dataset?.modalClose
  if (type === "settings" && !state.settingsRequired) closeSettingsPanel()
  if (type === "auto-switch") closeAutoSwitchPanel()
}

async function saveSettings(event) {
  event.preventDefault()

  const payload = {
    mihomo: { url: elements.settingsUrl.value.trim(), secret: elements.settingsSecret.value.trim() },
    domainGroupingEnabled: elements.domainGroupingEnabled.checked,
    filterDirectTraffic: elements.filterDirectTraffic.checked,
    retentionDays: Number(elements.retentionDays.value),
  }
  elements.settingsSaveBtn.disabled = true
  elements.settingsError.textContent = ""
  try {
    const saved = await sendJSON("/api/settings", "PUT", payload)
    state.mihomoSettings = { ...payload.mihomo, url: saved.url }
    state.domainGroupingEnabled = payload.domainGroupingEnabled
    state.filterDirectTraffic = payload.filterDirectTraffic
    state.retentionDays = payload.retentionDays
    state.autoSwitch.seq++
    state.autoSwitch.groupsReady = false
    state.autoSwitch.groups = []
    state.autoSwitch.events = []
    syncRangeOptions()
    state.settingsRequired = requiresMihomoSetup()
    state.settingsOpen = false
    syncSettingsForm()
    syncSettingsUI()
  } catch (error) {
    elements.settingsError.textContent = error.message || "保存设置失败，请重试。"
    return
  } finally {
    elements.settingsSaveBtn.disabled = false
  }
  await loadData()
}

async function saveAutoSwitchSettings(event) {
  event.preventDefault()
  if (!state.autoSwitch.groupsReady || elements.autoSwitchSaveBtn.disabled) return

  const payload = {
    enabled: elements.autoSwitchEnabled.checked,
    thresholdBytesPerMinute: megabytesToBytes(elements.autoSwitchThreshold.value),
    cooldownSeconds: Math.max(0, Number(elements.autoSwitchCooldown.value || 0)) * 60,
    restoreEnabled: elements.autoRestoreEnabled.checked,
    restoreQuietMinutes: Math.max(0, Number(elements.autoRestoreQuietMinutes.value || 0)),
    groupTargets: collectAutoSwitchGroupTargets(),
  }

  elements.autoSwitchSaveBtn.disabled = true
  elements.autoSwitchRefreshBtn.disabled = true
  elements.autoSwitchError.textContent = ""

  try {
    const saved = await sendJSON("/api/auto-switch/settings", "PUT", payload)
    applySwitchSettings(saved)
    state.autoSwitch.groups = mergeAutoSwitchGroups(state.autoSwitch.groups, state.autoSwitch.groupTargets)
    state.autoSwitchOpen = false
    syncAutoSwitchForm()
    syncAutoSwitchUI()
    syncContextSummary()
    setStatus("自动切换配置已保存")
  } catch (error) {
    console.error(error)
    elements.autoSwitchError.textContent = error.message || "保存自动切换配置失败"
  } finally {
    elements.autoSwitchRefreshBtn.disabled = false
    elements.autoSwitchSaveBtn.disabled = !state.autoSwitch.groupsReady
  }
}

function renderCards(points) {
  elements.countValue.textContent = points.length || state.primaryRows.length ? state.primaryRows.length : "—"
  const upload = points.reduce((sum, point) => sum + point.upload, 0)
  const download = points.reduce((sum, point) => sum + point.download, 0)
  elements.uploadValue.textContent = points.length ? formatBytes(upload) : "—"
  elements.downloadValue.textContent = points.length ? formatBytes(download) : "—"
  elements.totalValue.textContent = points.length ? formatBytes(upload + download) : "—"
  const archived = points.filter((p) => p.archived)
  elements.archiveNotice.classList.toggle("hidden", !archived.length)
  if (archived.length) {
    const bytes = archived.reduce((sum, p) => sum + (p.archivedUpload ?? 0) + (p.archivedDownload ?? 0), 0)
    elements.archiveNotice.textContent = bytes
      ? `另有 ${formatBytes(bytes)} 仅保留日汇总，已计入合计，未绘入走势`
      : "部分早期明细已过期，完整总量请看汇总"
  }
}

// Refreshing a visible list should not interrupt keyboard navigation.
function replaceList(container, html, key) {
  const active = document.activeElement
  const value = container.contains(active) ? active.dataset[key] : undefined
  container.innerHTML = html
  if (value !== undefined) {
    const item = Array.from(container.children).find((child) => child.dataset[key] === value)
    item?.focus({ preventScroll: true })
  }
}

function pageOf(key, rows) {
  const pager = elements[`${key}Pager`]
  const last = Math.max(0, Math.ceil(rows.length / PAGE_SIZE) - 1)
  const page = state.pages[key] = Math.min(last, Math.max(0, state.pages[key]))
  const start = page * PAGE_SIZE
  const end = Math.min(start + PAGE_SIZE, rows.length)
  pager.classList.toggle("hidden", !last)
  replaceList(pager, last ? `
    <button type="button" data-step="-1" ${page === 0 ? "disabled" : ""}>上一页</button>
    <span>${start + 1}–${end} / ${rows.length}</span>
    <button type="button" data-step="1" ${page === last ? "disabled" : ""}>下一页</button>` : "", "step")
  return rows.slice(start, end)
}

function matchingRows(rows, query, name) {
  const text = query.trim().toLowerCase()
  if (!text) return rows
  return rows.filter((row) => name(row.label).toLowerCase().includes(text) || row.label.toLowerCase().includes(text))
}

function rankMetrics(row, total) {
  const fraction = total ? row.total / total * 100 : 0
  const share = fraction > 0 && fraction < 0.1 ? "&lt;0.1" : fraction.toFixed(1)
  return `<span>↑ ${formatBytes(row.upload)}</span><span>↓ ${formatBytes(row.download)}</span><span>${share}%</span>`
}

function renderPrimaryTable() {
  const rows = matchingRows(state.primaryRows, elements.primarySearch.value, primaryName)
  const visible = pageOf("primary", rows)
  const total = state.primaryRows.reduce((sum, row) => sum + row.total, 0)
  const base = state.pages.primary * PAGE_SIZE
  if (!visible.length) {
    const message = state.primaryRows.length ? "没有匹配的排行，请修改搜索内容" : "当前时间范围内没有数据"
    elements.tableBody.innerHTML = `<div class="empty">${message}</div>`
  } else if (state.mode === "summary") {
    renderPrimaryChart(visible, base, total)
  } else {
    replaceList(elements.tableBody, visible.map((row, i) => `
      <button type="button" aria-pressed="${state.focus === row.label}" class="ranking-item primary-row${state.focus === row.label ? " active" : ""}" data-primary="${escapeHTML(row.label)}">
        <span class="ranking-main">
          <span class="ranking-title">
            <span class="rank">${base + i + 1}</span>
            <span class="mono">${renderTruncatedText(primaryName(row.label), "host")}</span>
          </span>
          <span class="ranking-total mono">${formatBytes(row.total)}</span>
        </span>
        <span class="ranking-metrics">${rankMetrics(row, total)}</span>
      </button>`).join(""), "primary")
  }
  return visible
}

function chartRow(row, rank, total, primary) {
  const selected = primary && state.focus === row.label
  const tag = primary ? "button" : "div"
  const attrs = primary ? `type="button" aria-pressed="${selected}" data-primary="${escapeHTML(row.label)}"` : ""
  const label = primary ? primaryName(row.label) : secondaryName(row.label)
  const width = total ? row.total / total * 100 : 0
  return `<${tag} class="secondary-chart-row${primary ? " primary-chart-row" : ""}${selected ? " active" : ""}" ${attrs}>
    <span class="secondary-chart-rank">${rank}</span>
    <span class="secondary-chart-label mono">${renderTruncatedText(label, "host")}</span>
    <span class="secondary-chart-bar" aria-hidden="true"><i style="width:${width}%"></i></span>
    <span class="secondary-chart-value mono">${formatBytes(row.total)}</span>
    <span class="secondary-chart-meta">${rankMetrics(row, total)}</span>
  </${tag}>`
}

function renderPrimaryChart(rows, base, total) {
  replaceList(elements.tableBody, rows.map((row, i) => chartRow(row, base + i + 1, total, true)).join(""), "primary")
}

function renderSecondaryTable() {
  const rows = matchingRows(state.secondaryRows, elements.detailSearch.value, secondaryName)
  const visible = pageOf("secondary", rows)
  const base = state.pages.secondary * PAGE_SIZE
  const message = state.secondaryRows.length ? "没有匹配结果，请修改搜索内容"
    : state.selectedPrimary ? "该分组没有数据" : "请先选择排行中的一项"
  if (state.mode === "summary") {
    renderSecondaryChart(visible, base, message)
  } else {
    replaceList(elements.secondaryBody, visible.length ? visible.map((row, i) => `
      <tr class="secondary-row${state.selectedSecondary === row.label ? " active" : ""}" tabindex="0" data-secondary="${escapeHTML(row.label)}">
        <td><span class="rank">${base + i + 1}</span></td>
        <td><div class="mono">${renderTruncatedText(secondaryName(row.label), "host")}</div></td>
        <td>${formatBytes(row.upload)}</td>
        <td>${formatBytes(row.download)}</td>
        <td class="mono">${formatBytes(row.total)}</td>
      </tr>`).join("") : `<tr><td colspan="5" class="empty">${message}</td></tr>`, "secondary")
  }
  return visible
}

function renderSecondaryChart(rows, base, message) {
  const total = state.secondaryRows.reduce((sum, row) => sum + row.total, 0)
  elements.secondaryChart.innerHTML = rows.length
    ? rows.map((row, i) => chartRow(row, base + i + 1, total, false)).join("")
    : `<div class="detail-empty">${message}</div>`
}

function renderDetails(message) {
  const rows = pageOf("detail", state.detailRows)
  if (!rows.length) {
    const empty = state.selectedSecondary ? "该选择没有连接明细" : "选择中间列表中的一项查看连接明细"
    elements.detailCards.innerHTML = `<div class="detail-empty">${message || empty}</div>`
    return
  }
  const cards = rows.map((row) => {
    const chips = (row.chains || []).map((item) => `<span class="chip route">${escapeHTML(item)}</span>`).join("")
    return `<article class="detail-card">
      <div class="detail-card-head">
        <div class="detail-card-title mono">${renderTruncatedText(row.destinationIP || row.outbound, "card-title", "未知地址")}</div>
        <div class="detail-card-total">${formatBytes(row.total)}</div>
      </div>
      <div class="detail-card-meta">
        <b>${escapeHTML(row.deviceId ? deviceName(row.deviceId) : "设备未知")}</b>
        <span>${escapeHTML(row.sourceIP || "内部连接")}</span>
        <span>${escapeHTML(row.process || "应用未知")}</span>
      </div>
      <div class="detail-card-meta">
        <span>↑ ${formatBytes(row.upload)}</span><span>↓ ${formatBytes(row.download)}</span>
      </div>
      <div class="chips">${chips || `<span class="chip route">${escapeHTML(row.outbound || "出口未知")}</span>`}</div>
    </article>`
  }).join("")
  elements.detailCards.innerHTML = `<div class="detail-card-grid">${cards}</div>`
}

function hideTrendTooltip() {
  elements.trendTooltip.classList.add("hidden")
  elements.trendTooltip.setAttribute("aria-hidden", "true")
  elements.trendTooltip.innerHTML = ""

  if (state.trendHoverIndex === -1 || !state.lastTrendPoints.length) return

  state.trendHoverIndex = -1
  renderTrend(state.lastTrendPoints)
}

function showTrendTooltip(event) {
  if (!state.trendPlotPoints.length) return

  const rect = elements.trendCanvas.getBoundingClientRect()
  const pointerX = event.clientX - rect.left
  let nearestIndex = 0
  let nearestDistance = Number.POSITIVE_INFINITY

  state.trendPlotPoints.forEach((plotPoint, index) => {
    const distance = Math.abs(plotPoint.x - pointerX)
    if (distance < nearestDistance) {
      nearestDistance = distance
      nearestIndex = index
    }
  })

  if (nearestIndex !== state.trendHoverIndex) {
    state.trendHoverIndex = nearestIndex
    renderTrend(state.lastTrendPoints)
  }

  const activePoint = state.trendPlotPoints[nearestIndex]
  const total = activePoint.point.upload + activePoint.point.download
  elements.trendTooltip.innerHTML = `
    <div class="trend-tooltip-time">${escapeHTML(formatDateTime(activePoint.point.timestamp))}</div>
    <div class="trend-tooltip-metric total"><span>总流量</span><strong>${formatBytes(total)}</strong></div>
    <div class="trend-tooltip-metric upload"><span>上传</span><strong>${formatBytes(activePoint.point.upload)}</strong></div>
    <div class="trend-tooltip-metric download"><span>下载</span><strong>${formatBytes(activePoint.point.download)}</strong></div>
  `
  elements.trendTooltip.classList.remove("hidden")
  elements.trendTooltip.setAttribute("aria-hidden", "false")

  const tooltipWidth = elements.trendTooltip.offsetWidth
  const tooltipHeight = elements.trendTooltip.offsetHeight
  const anchorX = rect.left + activePoint.x
  const anchorY = rect.top + activePoint.totalY
  let left = anchorX + 14
  let top = anchorY - tooltipHeight - 14

  if (left + tooltipWidth > window.innerWidth - 12) {
    left = window.innerWidth - tooltipWidth - 12
  }
  if (left < 12) {
    left = 12
  }
  if (top < 12) {
    top = Math.min(anchorY + 18, window.innerHeight - tooltipHeight - 12)
  }

  elements.trendTooltip.style.left = `${left}px`
  elements.trendTooltip.style.top = `${top}px`
}

function drawTrendSeries(ctx, points, color, lineWidth) {
  if (!points.length) return

  ctx.beginPath()
  points.forEach(([x, y], index) => {
    if (index === 0) ctx.moveTo(x, y)
    else ctx.lineTo(x, y)
  })
  ctx.strokeStyle = color
  ctx.lineWidth = lineWidth
  ctx.stroke()
}

function renderTrend(points) {
  if (state.lastTrendPoints !== points) {
    state.trendHoverIndex = -1
    elements.trendTooltip.classList.add("hidden")
    elements.trendTooltip.setAttribute("aria-hidden", "true")
  }
  state.lastTrendPoints = points
  const canvas = elements.trendCanvas
  const dpr = window.devicePixelRatio || 1
  const rect = canvas.getBoundingClientRect()
  const width = Math.max(160, Math.floor(rect.width || 860))
  const height = Math.max(80, Math.floor(rect.height || 260))
  canvas.width = width * dpr
  canvas.height = height * dpr

  const ctx = canvas.getContext("2d")
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, width, height)

  updateTrendAxisLabels(points)

  const values = points.map((point) => point.upload + point.download)
  const max = Math.max(...values, 1)
  const left = 56
  const right = width - 18
  const top = 18
  const bottom = height - 18

  ctx.strokeStyle = "rgba(167, 181, 198, 0.45)"
  ctx.lineWidth = 1
  for (let i = 0; i <= 4; i += 1) {
    const y = top + ((bottom - top) / 4) * i
    ctx.beginPath()
    ctx.moveTo(left, y)
    ctx.lineTo(right, y)
    ctx.stroke()
  }

  ctx.fillStyle = "#748399"
  ctx.font = '12px "Segoe UI", sans-serif'
  ctx.fillText(formatBytes(max), 8, top + 4)
  ctx.fillText("0 B", 18, bottom)

  state.trendPlotPoints = []
  if (!points.length) {
    state.trendHoverIndex = -1
    elements.trendTooltip.classList.add("hidden")
    elements.trendTooltip.setAttribute("aria-hidden", "true")
    elements.trendTooltip.innerHTML = ""
    return
  }

  const tickIndexes = getTrendTickIndexes(points.length)
  ctx.save()
  ctx.setLineDash([4, 6])
  ctx.strokeStyle = "rgba(167, 181, 198, 0.28)"
  tickIndexes.forEach((index) => {
    const x = points.length === 1 ? (left + right) / 2 : left + ((right - left) * index) / (points.length - 1)
    ctx.beginPath()
    ctx.moveTo(x, top)
    ctx.lineTo(x, bottom)
    ctx.stroke()
  })
  ctx.restore()

  const totalLinePoints = points.map((point, index) => {
    const x = points.length === 1 ? (left + right) / 2 : left + ((right - left) * index) / (points.length - 1)
    const totalY = bottom - ((bottom - top) * (point.upload + point.download)) / max
    const uploadY = bottom - ((bottom - top) * point.upload) / max
    const downloadY = bottom - ((bottom - top) * point.download) / max
    state.trendPlotPoints.push({
      x,
      totalY,
      uploadY,
      downloadY,
      point,
    })
    return [x, totalY]
  })
  const uploadLinePoints = state.trendPlotPoints.map(({ x, uploadY }) => [x, uploadY])
  const downloadLinePoints = state.trendPlotPoints.map(({ x, downloadY }) => [x, downloadY])

  if (points.length === 1) {
    const [x, y] = totalLinePoints[0]
    ctx.fillStyle = "#5f46ff"
    ctx.beginPath()
    ctx.arc(x, y, 4, 0, Math.PI * 2)
    ctx.fill()
    return
  }

  const areaGradient = ctx.createLinearGradient(0, top, 0, bottom)
  areaGradient.addColorStop(0, "rgba(95, 70, 255, 0.18)")
  areaGradient.addColorStop(1, "rgba(95, 70, 255, 0.02)")

  ctx.beginPath()
  totalLinePoints.forEach(([x, y], index) => {
    if (index === 0) ctx.moveTo(x, y)
    else ctx.lineTo(x, y)
  })
  ctx.lineTo(right, bottom)
  ctx.lineTo(left, bottom)
  ctx.closePath()
  ctx.fillStyle = areaGradient
  ctx.fill()

  drawTrendSeries(ctx, totalLinePoints, "#5f46ff", 2.5)
  drawTrendSeries(ctx, uploadLinePoints, "#3db8ff", 2)
  drawTrendSeries(ctx, downloadLinePoints, "#31d184", 2)

  if (state.trendHoverIndex >= 0 && state.trendHoverIndex < state.trendPlotPoints.length) {
    const activePoint = state.trendPlotPoints[state.trendHoverIndex]
    ctx.save()
    ctx.setLineDash([4, 4])
    ctx.strokeStyle = "rgba(95, 70, 255, 0.42)"
    ctx.beginPath()
    ctx.moveTo(activePoint.x, top)
    ctx.lineTo(activePoint.x, bottom)
    ctx.stroke()
    ctx.restore()

    ;[
      { y: activePoint.totalY, color: "#5f46ff" },
      { y: activePoint.uploadY, color: "#3db8ff" },
      { y: activePoint.downloadY, color: "#31d184" },
    ].forEach(({ y, color }) => {
      ctx.beginPath()
      ctx.arc(activePoint.x, y, 4, 0, Math.PI * 2)
      ctx.fillStyle = "#fff"
      ctx.fill()
      ctx.beginPath()
      ctx.arc(activePoint.x, y, 2.5, 0, Math.PI * 2)
      ctx.fillStyle = color
      ctx.fill()
    })
  }
}

function resetDetails() {
  state.detailSeq++
  state.selectedSecondary = null
  state.detailRows = []
  state.pages.detail = 0
  elements.detailCards.scrollTop = 0
  renderDetails()
}

function resetChildren() {
  state.secondarySeq++
  state.selectedPrimary = null
  state.secondaryRows = []
  state.pages.secondary = 0
  elements.detailSearch.value = ""
  elements.secondaryBody.closest(".detail-table-wrap").scrollTop = 0
  elements.secondaryChart.scrollTop = 0
  resetDetails()
  renderSecondaryTable()
  updateViewHints()
}

function resetSelection() {
  state.focus = null
  elements.primarySearch.value = ""
  elements.tableBody.scrollTop = 0
  state.pages.primary = 0
  resetChildren()
}

async function selectSecondary(label, refresh = false) {
  if (!refresh || state.selectedSecondary !== label) resetDetails()
  state.selectedSecondary = label
  renderSecondaryTable()
  updateViewHints()
  if (!label || state.mode === "summary") return
  const seq = ++state.detailSeq
  const dimension = elements.dimension.value
  const byDevice = dimension === "host" && !state.domainGroupingEnabled
  if (!state.detailRows.length) renderDetails("正在读取连接明细…")
  try {
    const rows = await fetchJSON("/api/traffic/details", {
      ...getTimeRange(),
      dimension: byDevice ? "device" : dimension,
      primary: byDevice ? label : state.selectedPrimary,
      secondary: byDevice ? state.selectedPrimary : label,
    })
    if (seq !== state.detailSeq) return
    state.detailRows = rows
    renderDetails()
  } catch (error) {
    if (seq !== state.detailSeq) return
    state.detailRows = []
    renderDetails("连接明细读取失败，请刷新重试")
    throw error
  }
}

async function syncSecondary(refresh = false) {
  const visible = renderSecondaryTable()
  const previous = visible.find((row) => row.label === state.selectedSecondary)
  const label = state.mode === "summary" ? null : (previous || visible[0])?.label || null
  if (!refresh && previous && label) return
  await selectSecondary(label, refresh)
}

function getChildren(label, range) {
  if (!label) return []
  const dimension = elements.dimension.value
  if (dimension === "host" && !state.domainGroupingEnabled) {
    return fetchJSON("/api/traffic/devices-by-host", { ...range, host: label, group: "device" })
  }
  return fetchJSON("/api/traffic/substats", { ...range, dimension, label })
}

async function showPrimary(refresh = false) {
  if (refresh && state.focus) {
    const matches = matchingRows(state.primaryRows, elements.primarySearch.value, primaryName)
    const index = matches.findIndex((row) => row.label === state.focus)
    if (index >= 0) state.pages.primary = Math.floor(index / PAGE_SIZE)
  }
  const visible = renderPrimaryTable()
  if (state.focus && !visible.some((row) => row.label === state.focus)) {
    state.focus = null
    renderPrimaryTable()
  }
  // Preview the first result while the chart is still showing all groups.
  const primary = state.focus || visible[0]?.label || null
  const changed = state.selectedPrimary !== primary
  if (changed) resetChildren()
  state.selectedPrimary = primary
  updateViewHints()
  const seq = ++state.secondarySeq
  const { start, end } = getTimeRange()
  const summary = state.mode === "summary" ? "1" : ""
  const range = { start, end, summary }
  const focus = state.focus
  const scope = focus ? { dimension: elements.dimension.value, label: focus } : {}
  const reload = refresh || state.pending
  const updateTrend = reload || state.chartFocus !== focus || !state.lastTrendPoints.length
  if (updateTrend && state.chartFocus !== focus) {
    renderCards([])
    renderTrend([])
  }
  if (changed && primary) {
    elements.secondaryBody.innerHTML = '<tr><td colspan="5" class="empty">正在读取…</td></tr>'
    elements.secondaryChart.textContent = "正在读取…"
  }
  try {
    const [points, rows] = await Promise.all([
      updateTrend ? fetchJSON("/api/traffic/trend", {
        ...range, ...scope, bucket: bucketSize(start, end), utcOffset: -new Date(start).getTimezoneOffset(),
      }) : state.lastTrendPoints,
      changed || reload || !state.secondaryRows.length ? getChildren(primary, range) : state.secondaryRows,
    ])
    if (seq !== state.secondarySeq) return
    state.chartFocus = focus
    state.secondaryRows = rows
    if (updateTrend) {
      renderCards(points)
      renderTrend(points.map((point) => point.archived ? {
        ...point,
        upload: point.upload - (point.archivedUpload ?? 0),
        download: point.download - (point.archivedDownload ?? 0),
      } : point))
    }
  } catch (error) {
    if (seq !== state.secondarySeq) return
    resetChildren()
    throw error
  }
  await syncSecondary(reload && !changed)
}

function showLoadError(error) {
  const message = error.message?.includes("早期记录") ? error.message : "数据更新失败，请检查连接后刷新"
  setStatus(message, true)
}

async function loadData({ silent = false, initial = false } = {}) {
  if (requiresMihomoSetup()) {
    state.settingsRequired = true
    state.settingsOpen = true
    syncSettingsUI()
    setStatus("请先填写 Mihomo URL 和 Secret", true)
    return
  }
  const seq = ++state.loadSeq
  state.secondarySeq++
  state.detailSeq++
  const previous = getTimeRange()
  updateCustomInputs()
  const { start, end } = getTimeRange()
  if (previous.start !== start || previous.end !== end) silent = false
  if (!silent) {
    state.primaryRows = []
    renderCards([])
    renderTrend([])
    elements.tableBody.innerHTML = '<div class="empty">正在读取…</div>'
    elements.primaryPager.classList.add("hidden")
    state.secondaryRows = []
    state.detailRows = []
    renderSecondaryTable()
    renderDetails("正在读取…")
    elements.lastRefresh.textContent = "更新中…"
  }
  state.pending = true
  elements.refreshBtn.disabled = true
  try {
    if (!Number.isFinite(start) || !Number.isFinite(end) || start <= 0 || end < start) {
      setStatus("请选择有效的起止时间，结束时间不能早于开始时间", true)
      elements.tableBody.innerHTML = '<div class="empty">时间范围无效</div>'
      elements.lastRefresh.textContent = "等待选择时间"
      resetChildren()
      return
    }
    const summary = state.mode === "summary" ? "1" : ""
    const [rows, catalog] = await Promise.all([
      fetchJSON("/api/traffic/aggregate", { dimension: elements.dimension.value, start, end, summary }),
      initial ? null : loadCatalog(),
    ])
    if (seq !== state.loadSeq) return
    if (catalog) applyDeviceCatalog(catalog)
    state.primaryRows = rows
    await showPrimary(true)
    if (seq !== state.loadSeq) return
    state.lastRefresh = Date.now()
    elements.lastRefresh.textContent = `更新于 ${new Date(state.lastRefresh).toTimeString().slice(0, 8)}`
    elements.lastRefresh.title = "页面可见时每 10 秒刷新"
    setStatus("")
  } catch (error) {
    if (seq !== state.loadSeq) return
    if (!silent) {
      elements.tableBody.innerHTML = '<div class="empty">数据读取失败</div>'
      resetChildren()
    }
    elements.lastRefresh.textContent = state.lastRefresh && silent
      ? `更新失败 · 上次 ${shortTime(state.lastRefresh)}` : "更新失败"
    showLoadError(error)
  } finally {
    if (seq === state.loadSeq) {
      state.pending = false
      elements.refreshBtn.disabled = false
    }
  }
}

function refreshVisible() {
  if (document.hidden || state.pending || state.settingsOpen || state.autoSwitchOpen) return
  if (document.activeElement?.matches("input[type=datetime-local]") && elements.range.value !== "-1") return
  loadData({ silent: true })
}

elements.dataSource.addEventListener("change", () => {
  state.source = elements.dataSource.value
  try {
    window.localStorage.setItem(SOURCE_STORAGE_KEY, state.source)
  } catch {
    // A storage error does not affect the current selection.
  }
  const url = new URL(window.location.href)
  if (url.searchParams.has("device")) {
    url.searchParams.set("device", state.source)
    window.history.replaceState(null, "", url)
  }
  resetSelection()
  syncSourceControls()
  state.settingsRequired = requiresMihomoSetup()
  state.settingsOpen = state.settingsRequired
  state.autoSwitchOpen = false
  syncSettingsUI()
  syncAutoSwitchUI()
  elements.refreshBtn.disabled = false
  loadData()
})

elements.modeTabs.forEach((tab) => {
  tab.addEventListener("click", () => {
    const mode = tab.dataset.mode
    if (mode === state.mode) return
    resetDetails()
    applyMode(mode)
    persistSelectedMode(mode)
    loadData()
  })
})

elements.range.addEventListener("change", () => {
  if (Number(elements.range.value) !== -1) updateCustomInputs()
  if (elements.range.value !== "-1") persistSelectedRange(elements.range.value)
  syncContextSummary()
  loadData()
})

elements.start.addEventListener("change", () => {
  elements.range.value = "-1"
  syncContextSummary()
  loadData()
})

elements.end.addEventListener("change", () => {
  elements.range.value = "-1"
  syncContextSummary()
  loadData()
})

elements.dimensionTabs.forEach((button) => {
  button.addEventListener("click", () => {
    const nextDimension = button.dataset.dimension
    if (!nextDimension || nextDimension === elements.dimension.value) return
    resetSelection()
    elements.dimension.value = nextDimension
    syncModeUI()
    persistSelectedDimension(nextDimension)
    updateViewHints()
    loadData()
  })
})

elements.settingsBtn.addEventListener("click", openSettingsPanel)
elements.settingsForm.addEventListener("submit", saveSettings)
elements.settingsCancelBtn.addEventListener("click", closeSettingsPanel)
elements.settingsCloseBtn.addEventListener("click", closeSettingsPanel)
elements.settingsModal.addEventListener("click", handleModalClose)
elements.autoSwitchBtn.addEventListener("click", openAutoSwitchPanel)
elements.autoSwitchForm.addEventListener("submit", saveAutoSwitchSettings)
// 首次读取和失败重试期间仍可编辑。响应只填入本次打开后未修改的字段。
elements.autoSwitchForm.addEventListener("input", (event) => {
  if (state.autoSwitch.draftTargets === null) state.autoSwitch.editedFields.add(event.target)
})
elements.autoSwitchEnabled.addEventListener("change", () => {
  applyAutoSwitchDefaults()
})
elements.autoRestoreEnabled.addEventListener("change", () => {
  applyAutoRestoreDefaults()
})
elements.autoSwitchCancelBtn.addEventListener("click", closeAutoSwitchPanel)
elements.autoSwitchCloseBtn.addEventListener("click", closeAutoSwitchPanel)
elements.autoSwitchModal.addEventListener("click", handleModalClose)
elements.autoSwitchRefreshBtn.addEventListener("click", refreshAutoSwitchData)
elements.refreshBtn.addEventListener("click", loadData)
elements.clearScope.addEventListener("click", () => {
  state.focus = null
  showPrimary().catch(showLoadError)
})

function changeList(key, page) {
  state.pages[key] = page
  if (key === "primary") {
    elements.tableBody.scrollTop = 0
    showPrimary().catch(showLoadError)
  } else if (key === "secondary") {
    elements.secondaryBody.closest(".detail-table-wrap").scrollTop = 0
    elements.secondaryChart.scrollTop = 0
    syncSecondary().catch(showLoadError)
  } else {
    elements.detailCards.scrollTop = 0
    renderDetails()
  }
}

elements.primarySearch.addEventListener("input", () => changeList("primary", 0))
elements.detailSearch.addEventListener("input", () => changeList("secondary", 0))
for (const key of Object.keys(state.pages)) {
  elements[`${key}Pager`].addEventListener("click", (event) => {
    const button = event.target.closest("[data-step]")
    if (button) changeList(key, state.pages[key] + Number(button.dataset.step))
  })
}
elements.trendCanvas.addEventListener("mousemove", showTrendTooltip)
elements.trendCanvas.addEventListener("mouseleave", hideTrendTooltip)
document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return
  if (state.autoSwitchOpen) {
    closeAutoSwitchPanel()
    return
  }
  if (state.settingsOpen && !state.settingsRequired) {
    closeSettingsPanel()
  }
})

elements.tableBody.addEventListener("click", (event) => {
  const row = event.target.closest("[data-primary]")
  if (!row) return
  state.focus = row.dataset.primary
  showPrimary().catch(showLoadError)
})

elements.secondaryBody.addEventListener("click", (event) => {
  const row = event.target.closest("[data-secondary]")
  if (!row || !state.selectedPrimary) return
  selectSecondary(row.dataset.secondary).catch(showLoadError)
})

elements.secondaryBody.addEventListener("keydown", (event) => {
  if (event.key !== "Enter" && event.key !== " ") return
  const row = event.target.closest("[data-secondary]")
  if (!row) return
  event.preventDefault()
  row.click()
})

window.addEventListener("resize", () => {
  elements.trendTooltip.classList.add("hidden")
  state.trendHoverIndex = -1
  renderTrend(state.lastTrendPoints)
})

async function initializeApp() {
  const dimension = loadStoredDimension()
  if (dimension) elements.dimension.value = dimension
  state.mode = loadStoredMode() || "detail"
  syncModeUI()
  updateViewHints()
  renderCards([])
  renderTrend([])
  syncAutoSwitchUI()

  try {
    const stored = loadStoredRange()
    if (stored === "86400000") elements.range.value = stored
    updateCustomInputs()
    applyDeviceCatalog(await loadCatalog(), true)
    await loadSettings()
    if (stored && stored !== "-1" && Array.from(elements.range.options).some((option) => option.value === stored && !option.hidden)) {
      elements.range.value = stored
    }
    updateCustomInputs()
    if (state.localControls && state.mihomoSettings.url) {
      const seq = state.autoSwitch.seq
      fetchJSON("/api/auto-switch/settings").then((settings) => {
        if (seq === state.autoSwitch.seq) applySwitchSettings(settings)
      }).catch(console.warn)
    }
    await loadData({ initial: true })
    window.setInterval(refreshVisible, REFRESH_MS)
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) refreshVisible()
    })
  } catch (error) {
    elements.lastRefresh.textContent = "加载失败"
    setStatus("无法读取看板设置，请检查连接并重新加载页面", true)
  } finally {
    elements.dataSource.disabled = false
  }
}

initializeApp()
