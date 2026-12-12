import {
  state, canUseLocalControls, inputRange, isMultiDeviceMode, setDevice, setMode, setRange, summaryMaxDays,
} from "../core/store.js"
import {
  byId, escapeHTML, formatDateTime, formatInputDateTime, formatRelativeTime, patchHTML,
} from "../core/utils.js"

/** 设备 ID 用于查询，显示名称只用于界面。 */
export function deviceName(id) {
  if (id === "all") return "全部设备"
  const device = state.data.devices.find(item => item.deviceId === id)
  if (device?.displayName && device.displayName !== id) return device.displayName
  const names = { local: "本机", mac: "Mac", windows: "Windows" }
  return Object.hasOwn(names, id) ? names[id] : id
}

/** 显示聚焦对象时保留原始查询标签。 */
export function primaryName(label) {
  if (state.analysis.dimension === "device") return deviceName(label)
  return label === "Unknown" || !label ? "未知" : label
}

/** 顶栏、趋势与分析范围共用同一组本地时间标签。 */
export function rangeLabel(compact = false) {
  const { range, start, endExclusive } = state.filters
  if (range === "custom") return compact ? "自定义" : `${formatDateTime(start)} 至 ${formatDateTime(endExclusive - 1)}`
  if (range === "summaryMax") return `${summaryMaxDays()} 天`
  return ({ "1h": "近 1 小时", today: "今天", yesterday: "昨天" })[range] ?? range.replace("d", " 天")
}

function health(device) {
  if (device.isLocal) return state.runtime.hubMode ? "中心在线" : "服务在线"
  if (device.status === "online") return "在线"
  return device.status === "waiting" ? "等待上报" : "离线或休眠"
}

function renderStatus() {
  const { devices } = state.data
  const { lastUpdated, loading } = state.runtime
  const online = devices.filter(d => d.isLocal || d.status === "online").length
  const summary = byId("deviceStatusSummary")
  summary.textContent = devices.length === 1 ? health(devices[0]) : `${online} 台设备在线`
  summary.classList.toggle("warn", online < devices.length)
  summary.classList.toggle("ok", online > 0 && online === devices.length)
  const stamp = lastUpdated ? `更新于 ${new Date(lastUpdated).toTimeString().slice(0, 8)}`
    : loading ? "更新中…" : "等待更新"
  byId("lastRefresh").textContent = stamp
  byId("lastRefresh").title = lastUpdated ? formatDateTime(lastUpdated) : ""
  const time = ts => ts > 0 ? `<time title="${formatDateTime(ts)}">${formatRelativeTime(ts)}</time>` : "暂无"
  patchHTML(byId("deviceStatusList"), devices.map(d => `
    <article class="device-status">
      <div class="row spread"><strong>${escapeHTML(deviceName(d.deviceId))}</strong>
      <span class="${d.isLocal || d.status === "online" ? "ok" : "warn"}">${health(d)}</span></div>
      <div class="row muted">
        ${d.isLocal ? "" : `<span>最近联系 ${time(d.lastSeenAt)}</span><span>最近流量上报 ${time(d.lastUploadAt)}</span>`}
        <span>最近流量分钟 ${d.lastBucketEnd > 60000 ? formatDateTime(d.lastBucketEnd - 60000) : "暂无"}</span>
      </div>
    </article>`).join("") + `<p class="muted">页面${stamp}</p>`)
}

/** 绑定顶栏。自动刷新不覆盖正在编辑的自定义时间。 */
export function mountTopbar(refresh) {
  const source = byId("dataSource")
  const menu = byId("rangeMenu")
  const ranges = document.querySelectorAll("[data-range]")
  const modes = document.querySelectorAll("[data-mode]")
  source.addEventListener("change", () => setDevice(source.value))
  byId("refreshBtn").addEventListener("click", refresh)
  menu.addEventListener("beforetoggle", event => {
    if (event.newState !== "open") return
    byId("start").value = formatInputDateTime(state.filters.start)
    byId("end").value = formatInputDateTime(state.filters.endExclusive - 1)
    byId("rangeError").textContent = ""
  })
  byId("rangeForm").addEventListener("submit", event => {
    event.preventDefault()
    let bounds
    try {
      bounds = inputRange(byId("start").value, byId("end").value)
    } catch (error) {
      byId("rangeError").textContent = error.message
      return
    }
    menu.hidePopover()
    setRange("custom", bounds)
  })
  for (const button of ranges) {
    if (button.dataset.range === "custom") continue
    button.addEventListener("click", () => {
      if (menu.contains(button)) menu.hidePopover()
      setRange(button.dataset.range)
    })
  }
  for (const button of modes) button.addEventListener("click", () => setMode(button.dataset.mode))
  byId("deviceStatusPopover").addEventListener("beforetoggle", renderStatus)

  return function renderTopbar() {
    const { filters, settings, autoSwitch, runtime } = state
    const ids = isMultiDeviceMode() ? ["all", ...state.data.devices.map(d => d.deviceId)] : [runtime.localDeviceId]
    if (source.options.length !== ids.length || ids.some((id, i) =>
      source.options[i].value !== id || source.options[i].text !== deviceName(id))) {
      source.replaceChildren(...ids.map(id => new Option(deviceName(id), id)))
    }
    if (source.value !== filters.device) source.value = filters.device
    source.disabled = ids.length < 2
    for (const button of ranges) {
      const selected = button.dataset.range === filters.range
      button.setAttribute("aria-pressed", String(selected))
    }
    byId("summaryMaxDays").textContent = summaryMaxDays()
    byId("summaryMaxRange").hidden = filters.mode !== "summary"
    byId("mobileRangeLabel").textContent = rangeLabel(true)
    byId("rangeMenuBtn").title = rangeLabel()
    for (const button of modes) {
      button.disabled = button.dataset.mode === "summary" && state.analysis.dimension === "process"
      button.title = button.disabled ? "应用维度仅支持细节模式" : ""
      button.setAttribute("aria-pressed", String(filters.mode === button.dataset.mode))
    }
    byId("dashboardShell").dataset.displayMode = filters.mode
    byId("settingsBtn").hidden = !canUseLocalControls()
    byId("autoSwitchBtn").hidden = !canUseLocalControls() || !settings.mihomo?.url
    const badge = byId("autoSwitchBadge")
    badge.textContent = autoSwitch.enabled == null ? "未配置" : autoSwitch.enabled ? "已启用" : "未启用"
    badge.classList.toggle("ok", autoSwitch.enabled === true)
    renderStatus()
  }
}
