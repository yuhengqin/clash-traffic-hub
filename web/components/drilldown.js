import {
  state, setDevice, setDimension, setFocus, clearFilters, getDirectPolicySummary,
  clearSecondarySelection, isMultiDeviceMode, isSecondaryMissing, restoreNavigation,
  restoreOriginalRange, setInteractiveRegion, setMode, useArchiveSummary,
} from "../core/store.js"
import {
  byId, copyText, escapeHTML, formatBytes, formatPercent, highlightMatch, patchHTML, selectCopyTarget, toast,
} from "../core/utils.js"
import { deviceName, primaryName, rangeLabel } from "./topbar.js"

const PAGE_SIZE = 50
const dimensions = { device: "设备", process: "应用", host: "主机", outbound: "代理", rule: "规则" }
const { analysis, filters, data, runtime, settings, mobile } = state
const byDevice = () => analysis.dimension === "host" && !settings.domainGroupingEnabled
const secondaryName = label => byDevice() ? deviceName(label) : label
const latestSecondary = () => runtime.deferredSnapshot?.secondary ?? data.secondary
const parentLabel = () => analysis.focus ?? analysis.preview
const mobileLayout = matchMedia("(max-width: 767px)")

function renderKpis(metrics) {
  const { total, peakPoint, averageBytesPerBucket, countCard, focusShare } = metrics
  const loaded = metrics.plotPoints.length > 0
  const expired = filters.mode === "detail" && metrics.archivedOnly
  const annotate = note => filters.mode === "detail" && metrics.hasArchived
    ? [note, "仅含未过期明细"].filter(Boolean).join(" · ") : note
  const average = averageBytesPerBucket === null ? "" : ` · 均值 ${formatBytes(averageBytesPerBucket)}`
  const peak = peakPoint && !metrics.archivedOnly ? `单桶峰值 ${formatBytes(peakPoint.total)}${average}` : ""
  const totalNote = analysis.focus ? focusShare ?? "" : peak
  for (const name of ["upload", "download", "total"]) {
    byId(name + "Value").textContent = loaded && !expired ? formatBytes(metrics[name]) : "—"
    const note = name === "total" ? totalNote : total ? `占总量 ${formatPercent(metrics[name], total)}` : ""
    byId(name + "Note").textContent = expired ? "明细已过期，请切换到汇总查看" : annotate(note)
  }
  byId("countLabel").textContent = countCard.label
  const unavailable = expired || runtime.errors[analysis.focus ? "secondary" : "ranking"] ||
    (runtime.loading && !loaded)
  byId("countValue").textContent = unavailable || (!loaded && !data.ranking.length) ? "—" : countCard.value
  byId("countNote").textContent = expired ? "无未过期明细" : annotate(countCard.note)
}

function renderScope() {
  const locked = filters.device !== "all"
  for (const button of document.querySelectorAll("[data-dimension]")) {
    const dimension = button.dataset.dimension
    button.hidden = dimension === "device" && (locked || !isMultiDeviceMode())
    button.setAttribute("aria-pressed", String(analysis.dimension === dimension))
  }
  byId("allDevicesBtn").hidden = !locked || !isMultiDeviceMode()
  byId("scopeRange").textContent = rangeLabel()
  byId("scopeDevice").textContent = deviceName(filters.device)
  byId("scopeFocus").hidden = byId("clearFocusBtn").hidden = !analysis.focus
  byId("scopeFocus").textContent = analysis.focus ? `聚焦 ${primaryName(analysis.focus)}` : ""
  byId("scopeRestoreBtn").hidden = !runtime.originalRangeSnapshot
  byId("groupingPolicy").textContent = settings.domainGroupingEnabled ? "域名分组已开" : "域名分组已关"
  byId("directPolicy").textContent = getDirectPolicySummary()
  byId("drilldownSection").dataset.mobileStep = mobile.step
  byId("mobileBackBtn").textContent = mobile.step === 2 ? "返回分布" : "返回排行"
  byId("mobileBreadcrumb").textContent = [
    parentLabel() && primaryName(parentLabel()), mobile.step === 2 && secondaryName(analysis.secondary),
  ].filter(Boolean).join(" / ")
}

function visibleRows(key, rows, name) {
  const list = state.lists[key]
  const term = list.search?.trim().toLowerCase()
  const matches = term ? rows.filter(row => [name(row.label), row.label].some(value =>
    value.toLowerCase().includes(term))) : rows
  if (list.sort) {
    const direction = list.order === "asc" ? 1 : -1
    // 复制后排序，不能改变后台刷新使用的预览顺序或总量。
    const sorted = matches.slice().sort((a, b) => direction * (a[list.sort] - b[list.sort]))
    return pageOf(key, sorted)
  }
  return pageOf(key, matches)
}

function pageOf(key, rows) {
  const list = state.lists[key]
  // 新选区加载期间的临时空数组不能覆盖浏览器返回时恢复的页码。
  if (!rows.length && runtime.loading) {
    patchHTML(byId(key + "Pager"), "")
    return []
  }
  const last = Math.max(0, Math.ceil(rows.length / PAGE_SIZE) - 1)
  list.page = Math.max(0, Math.min(last, list.page))
  const start = list.page * PAGE_SIZE
  const page = rows.slice(start, start + PAGE_SIZE)
  patchHTML(byId(key + "Pager"), last ? `
    <button data-step="-1" ${list.page === 0 ? "disabled" : ""}>上一页</button>
    <span>${start + 1}–${start + page.length} / ${rows.length}</span>
    <button data-step="1" ${list.page === last ? "disabled" : ""}>下一页</button>` : "")
  return page
}

function emptyText(key, fallback, metrics) {
  if (runtime.errors?.[key]) return "读取失败，请刷新重试"
  if (runtime.loading) return "正在读取…"
  if (filters.mode === "detail" && runtime.errors?.trend) return "趋势数据读取失败，无法确认明细是否已过期，请刷新重试"
  if (filters.mode === "detail" && metrics?.archivedOnly) return "所选时段的明细已过期，请切换到汇总查看"
  return fallback
}

function copyButton(label, key) {
  return `<button class="copy-btn" data-focus-key="${escapeHTML(key)}" aria-label="复制${label}">复制</button>`
}

function bar(part, total) {
  return `<span class="bar" aria-hidden="true"><i style="width:${total ? part / total * 100 : 0}%"></i></span>`
}

function renderPrimary(metrics) {
  const { dimension, focus, preview } = analysis
  const list = state.lists.primary
  const rule = dimension === "rule"
  const title = dimensions[dimension]
  byId("primaryTitle").textContent = title + "排行"
  byId("primarySearch").placeholder = "搜索" + title
  byId("ruleFootnote").hidden = !rule
  byId("primarySort").value = list.sort
  byId("primaryOrder").value = list.order
  const total = data.ranking.reduce((sum, row) => sum + row.total, 0)
  const rows = visibleRows("primary", data.ranking, primaryName)
  const markup = rows.map((row, index) => {
    const name = primaryName(row.label)
    const selected = focus === row.label
    const previewing = !focus && preview === row.label
    const copy = ["process", "host"].includes(dimension) && row.label !== "Unknown"
    const share = formatPercent(row.total, total)
    return `<div class="ranking-item${selected ? " active" : ""}${previewing ? " preview" : ""}">
      <div class="ranking-main">
        <button data-primary="${escapeHTML(row.label)}" aria-pressed="${selected}" title="${escapeHTML(name)}">
          <span class="rank">${list.page * PAGE_SIZE + index + 1}</span>
          <span class="truncate copy-value">${highlightMatch(name, list.search)}</span>
        </button>
        ${copy ? copyButton(title, "primary:" + row.label) : ""}
        <strong class="ranking-total">${formatBytes(row.total)}</strong><span class="mobile-only" aria-hidden="true">›</span>
      </div>
      ${bar(row.total, total)}
      <div class="ranking-metrics">
        ${selected || previewing ? `<span class="badge">${selected ? "聚焦" : "预览"}</span>` : ""}
        <span>上传 ${formatBytes(row.upload)}</span><span>下载 ${formatBytes(row.download)}</span>
        <span class="share">${rule ? "占已识别规则流量的 " : ""}${escapeHTML(share)}</span>
      </div></div>`
  }).join("")
  const message = data.ranking.length ? "没有匹配的排行，请修改搜索内容" : emptyText("ranking", "当前范围没有可用排行", metrics)
  patchHTML(byId("primaryList"), markup || `<p class="empty">${message}</p>`)
}

function renderSecondary(metrics) {
  const list = state.lists.secondary
  const primary = parentLabel()
  const name = analysis.dimension === "host" ? byDevice() ? "访问设备" : "子域名" : "访问主机"
  byId("secondaryTitle").textContent = name
  byId("secondaryHeader").textContent = name
  byId("secondarySearch").placeholder = "搜索" + name
  byId("previewBadge").hidden = !primary
  byId("previewBadge").textContent = primary ? `${analysis.focus ? "聚焦" : "预览"} ${primaryName(primary)}` : ""
  byId("previewHint").hidden = !primary || Boolean(analysis.focus)
  for (const button of document.querySelectorAll("[data-sort]")) {
    const th = button.closest("th")
    if (button.dataset.sort === list.sort) th.setAttribute("aria-sort", list.order === "asc" ? "ascending" : "descending")
    else th.removeAttribute("aria-sort")
  }
  const rows = visibleRows("secondary", data.secondary, secondaryName)
  const total = data.secondary.reduce((sum, row) => sum + row.total, 0)
  const summary = filters.mode === "summary"
  const html = rows.map(row => {
    const label = secondaryName(row.label)
    const text = `<span class="copy-value" title="${escapeHTML(label)}">${highlightMatch(label, list.search)}</span>`
    const copy = byDevice() ? "" : copyButton(name, "secondary:" + row.label)
    if (summary) return `<div class="secondary-chart-row">
      <div class="ranking-main">${text}${copy}<strong class="ranking-total">${formatBytes(row.total)}</strong></div>
      ${bar(row.total, total)}
      <div class="ranking-metrics"><span>上传 ${formatBytes(row.upload)}</span><span>下载 ${formatBytes(row.download)}</span>
      <span class="share">${escapeHTML(formatPercent(row.total, total))}</span></div></div>`
    const selected = analysis.secondary === row.label
    return `<tr class="secondary-row${selected ? " active" : ""}">
      <td><div class="secondary-cell">
        <button data-secondary="${escapeHTML(row.label)}" aria-pressed="${selected}" title="${escapeHTML(label)}">${text}</button>
        ${copy}
      </div></td>
      <td>${formatBytes(row.upload)}</td><td>${formatBytes(row.download)}</td><td><strong>${formatBytes(row.total)}</strong></td></tr>`
  }).join("")
  const message = data.secondary.length ? "没有匹配结果，请修改搜索内容" : emptyText("secondary", "当前范围没有关联记录", metrics)
  if (summary) patchHTML(byId("secondaryChart"), html || `<p class="empty">${message}</p>`)
  else patchHTML(byId("secondaryBody"), html || `<tr><td class="empty" colspan="4">${message}</td></tr>`)
}

function renderDetails(metrics) {
  if (filters.mode === "summary") return
  const { dimension, secondary, secondarySelected } = analysis
  const host = byDevice() ? parentLabel() : secondary
  const badge = byId("detailBadge")
  const ready = !runtime.loading && !runtime.errors.details && !runtime.errors.secondary
  const trendError = Boolean(runtime.errors.trend)
  const summary = '<button data-detail-action="summary">切换到汇总</button>'
  const clear = '<button data-detail-action="clear">清除当前选择</button>'
  function showEmpty(title, message, actions) {
    badge.hidden = false
    badge.textContent = title
    pageOf("detail", [])
    patchHTML(byId("detailCards"), `<div class="empty stack">
      <p role="status">${message}</p>
      ${actions}
    </div>`)
  }
  if (ready && !trendError && metrics.archivedOnly) {
    if (dimension === "process") {
      return showEmpty("明细已过期", "连接明细已过期。应用维度不支持汇总，可改用主机或设备汇总查看。",
        '<button data-detail-action="summary-host">改用主机汇总</button>')
    }
    return showEmpty("明细已过期", "连接明细已过期，请切换到汇总查看。", summary + (secondarySelected ? clear : ""))
  }
  const distribution = latestSecondary()
  const missing = isSecondaryMissing(analysis, distribution)
  if (ready && (missing || (trendError && !data.details.length))) {
    const first = distribution[0]
    const showFirst = first
      ? `<button data-detail-action="first" data-label="${escapeHTML(first.label)}">改看首项（${escapeHTML(secondaryName(first.label))}）</button>` : ""
    if (trendError) {
      return showEmpty("归档状态未知", "趋势数据读取失败，无法确认当前时段是无记录还是明细已过期，请刷新重试。",
        missing ? clear + showFirst : "")
    }
    const name = escapeHTML(secondaryName(secondary))
    const message = metrics.hasArchived
      ? `所选时间范围内未找到「${name}」的未过期连接明细，部分早期记录可能已过期，可切换到汇总查看。`
      : `所选时间范围内「${name}」没有连接记录。`
    const switchMode = metrics.hasArchived && dimension !== "process" ? summary : ""
    return showEmpty(metrics.hasArchived ? "未找到未过期明细" : "当前时段无记录", message, switchMode + clear + showFirst)
  }
  badge.hidden = !secondary
  badge.textContent = secondarySelected ? secondaryName(secondary) : "预览"
  const rows = pageOf("detail", data.details)
  const html = rows.map(row => {
    const process = !row.process || row.process === "Unknown" ? "未知" : row.process
    const chain = row.chains?.length ? row.chains.join(" → ") : row.outbound
    const key = JSON.stringify([row.deviceId, row.process, row.sourceIP, row.destinationIP, row.outbound, row.chains])
    const field = (label, value, fallback) => `<dt>${label}</dt><dd>
      <span class="copy-value">${escapeHTML(value || fallback)}</span>
      ${value ? copyButton(label, key + label) : ""}</dd>`
    return `<article class="detail-card">
      <div class="detail-card-head"><strong class="copy-value">${escapeHTML(process)}</strong>
        ${process === "未知" ? "" : copyButton("进程", key + "process")}
        <strong class="detail-card-total">${formatBytes(row.total)}</strong></div>
      <dl>
        ${field(dimension === "host" && !byDevice() ? "子域名" : "主机", host, "未知")}
        <dt>所属设备</dt><dd>${escapeHTML(row.deviceId ? deviceName(row.deviceId) : "未知")}</dd>
        ${field("来源地址", row.sourceIP, "内部连接")}
        ${field("目标地址", row.destinationIP, "未知")}
        <dt>上传流量</dt><dd>${formatBytes(row.upload)}</dd>
        <dt>下载流量</dt><dd>${formatBytes(row.download)}</dd>
        ${field("代理链路", chain, "未知")}
      </dl></article>`
  }).join("")
  const message = emptyText(runtime.errors.secondary ? "secondary" : "details",
    secondary ? "当前选择没有连接明细" : "选择关联项查看连接明细")
  patchHTML(byId("detailCards"), html || `<p class="empty">${message}</p>`)
}

function watchInteraction(panel, region) {
  let hovering = false
  function sync() {
    const active = document.activeElement
    const focused = panel.contains(active) && active.matches("input,select,:focus-visible,.copy-btn")
    setInteractiveRegion(region, hovering || focused)
  }
  panel.addEventListener("focusin", sync)
  panel.addEventListener("focusout", () => queueMicrotask(sync))
  panel.addEventListener("pointerover", event => {
    if (event.pointerType === "mouse" && event.target.closest(".copy-btn")) {
      hovering = true
      sync()
    }
  })
  panel.addEventListener("pointerout", event => {
    if (hovering && event.target.closest(".copy-btn")) {
      hovering = false
      sync()
    }
  })
}

function bindList(key, region, render, scrollContainer) {
  const panel = byId(key + "Panel")
  watchInteraction(panel, region)
  function update(page) {
    state.lists[key].page = page
    scrollContainer().scrollTop = 0
    render()
  }
  byId(key + "Pager").addEventListener("click", event => {
    const button = event.target.closest("[data-step]")
    if (button) update(state.lists[key].page + Number(button.dataset.step))
  })
  if (key === "detail") return
  const search = byId(key + "Search")
  search.addEventListener("input", () => {
    state.lists[key].search = search.value
    update(0)
  })
  byId(key + "SearchClear").addEventListener("click", () => {
    search.value = state.lists[key].search = ""
    search.focus()
    update(0)
  })
  if (key === "primary") {
    for (const property of ["sort", "order"]) {
      const select = byId(property === "sort" ? "primarySort" : "primaryOrder")
      select.addEventListener("change", () => {
        state.lists.primary[property] = select.value
        update(0)
      })
    }
  } else {
    for (const button of panel.querySelectorAll("[data-sort]")) {
      button.addEventListener("click", () => {
        const list = state.lists.secondary
        list.order = list.sort === button.dataset.sort && list.order === "desc" ? "asc" : "desc"
        list.sort = button.dataset.sort
        update(0)
      })
    }
  }
  panel.addEventListener("keydown", event => {
    if (!["ArrowUp", "ArrowDown"].includes(event.key)) return
    const buttons = [...panel.querySelectorAll(`button[data-${key}]`)]
    const index = buttons.indexOf(event.target)
    if (index < 0) return
    event.preventDefault()
    const delta = event.key === "ArrowDown" ? 1 : -1
    const next = buttons[index + delta]
    if (next) next.focus()
    else if (byId(key + "Pager").querySelector(`[data-step="${delta}"]:enabled`)) {
      update(state.lists[key].page + delta)
      const page = panel.querySelectorAll(`button[data-${key}]`)
      page[delta === 1 ? 0 : page.length - 1]?.focus()
    }
  })
}

// 记录当前层的视图和键盘锚点。浏览器历史中不存放请求结果或本机设置。
function navigationState(button) {
  return {
    mobileStep: mobile.step, filters: { ...filters }, analysis: { ...analysis },
    lists: structuredClone(state.lists), originalRangeSnapshot: runtime.originalRangeSnapshot,
    scrollY: window.scrollY, scrollTop: button?.closest(".scroll")?.scrollTop ?? 0,
    focus: button?.dataset.primary ?? button?.dataset.secondary ?? null,
  }
}

/** 绑定分析视图和移动端历史。在数据到达后再恢复被替换行的焦点及滚动位置。 */
export function mountDrilldown(selectSecondary) {
  let latestMetrics
  let pendingNavigation = null
  let historyDepth = 0
  let pendingReset = null
  const section = byId("drilldownSection")
  const primary = byId("primaryList")
  const secondary = byId("secondaryTableWrap")
  bindList("primary", "primaryList", () => renderPrimary(latestMetrics), () => primary)
  bindList("secondary", "secondaryList", () => renderSecondary(latestMetrics), () =>
    filters.mode === "summary" ? byId("secondaryChart") : secondary)
  bindList("detail", "detailCards", () => renderDetails(latestMetrics), () => byId("detailCards"))

  for (const button of document.querySelectorAll("[data-dimension]")) {
    button.addEventListener("click", () => setDimension(button.dataset.dimension))
  }
  for (const button of document.querySelectorAll('[data-action="restore-range"]')) {
    button.addEventListener("click", restoreOriginalRange)
  }
  byId("allDevicesBtn").addEventListener("click", () => setDevice("all"))
  byId("clearFiltersBtn").addEventListener("click", clearFilters)
  byId("clearFocusBtn").addEventListener("click", () => setFocus(null))
  byId("searchBtn").addEventListener("click", () => byId("primarySearch").focus())
  section.addEventListener("click", async event => {
    const action = event.target.closest("[data-detail-action]")
    if (action) {
      const kind = action.dataset.detailAction
      if (kind === "summary") setMode("summary")
      else if (kind === "summary-host") useArchiveSummary("host")
      else if (kind === "clear") selectSecondary(latestSecondary()[0]?.label, false)
      else if (kind === "first") selectSecondary(action.dataset.label)
      return
    }
    const copy = event.target.closest(".copy-btn")
    if (copy) {
      const target = copy.parentElement.querySelector(".copy-value")
      const result = await copyText(target.textContent)
      if (result.ok) toast("已复制")
      else selectCopyTarget(target, toast)
      return
    }
    const first = event.target.closest(".ranking-item")?.querySelector("[data-primary]")
    const second = event.target.closest(".secondary-row")?.querySelector("[data-secondary]")
    if (first) advance(1, first, () => setFocus(first.dataset.primary))
    if (second && filters.mode === "detail") advance(2, second, () => selectSecondary(second.dataset.secondary))
  })

  function advance(step, button, change) {
    if (!mobileLayout.matches) return change()
    if (step !== mobile.step + 1) return
    history.scrollRestoration = "manual"
    history.replaceState(navigationState(button), "")
    mobile.step = step
    change()
    renderScope()
    history.pushState(navigationState(), "")
    historyDepth = step
    byId("mobileBackBtn").focus({ preventScroll: true })
    byId("mobileDrilldownNav").scrollIntoView({ block: "start" })
  }

  // 切换模式或重置分析时先退到本次下钻的排行，再按当前层级重建历史。
  function syncNavigation() {
    if (!mobileLayout.matches) return
    if (pendingReset) {
      pendingReset.url = window.location.href
      return
    }
    if (mobile.step > historyDepth) return
    if (!historyDepth || (mobile.step === historyDepth && history.state.filters.mode === filters.mode)) {
      if (!pendingNavigation) history.replaceState(navigationState(), "")
      return
    }
    pendingNavigation = null
    pendingReset = { url: window.location.href, back: false }
    history.go(-historyDepth)
  }

  byId("mobileBackBtn").addEventListener("click", () => {
    if (pendingReset) pendingReset.back = true
    else history.back()
  })
  window.addEventListener("popstate", event => {
    const snapshot = event.state
    if (!snapshot?.filters || ![0, 1, 2].includes(snapshot.mobileStep)) return
    historyDepth = snapshot.mobileStep
    if (pendingReset) {
      const { url, back } = pendingReset
      pendingReset = null
      if (!mobile.step) {
        history.replaceState(navigationState(), "", url)
        return
      }
      // 保留排行原来的搜索、分页、焦点和滚动位置，返回时沿用刚选择的模式。
      snapshot.filters.mode = filters.mode
      clearSecondarySelection(null, snapshot.analysis)
      history.replaceState(snapshot, "", url)
      if (!back) {
        history.pushState(navigationState(), "")
        historyDepth = mobile.step
        return
      }
    }
    pendingNavigation = snapshot
    restoreNavigation(structuredClone(snapshot))
  })

  return function renderDrilldown(metrics, force = false) {
    latestMetrics = metrics
    if (force) syncNavigation()
    renderKpis(metrics)
    renderScope()
    for (const key of ["primary", "secondary"]) {
      const input = byId(key + "Search")
      if (input.value !== state.lists[key].search) input.value = state.lists[key].search
    }
    if (force || !runtime.interactiveRegions.has("primaryList")) renderPrimary(metrics)
    if (force || !runtime.interactiveRegions.has("secondaryList")) renderSecondary(metrics)
    if (force || !runtime.interactiveRegions.has("detailCards")) renderDetails(metrics)
    if (!pendingNavigation || runtime.loading) return
    const snapshot = pendingNavigation
    pendingNavigation = null
    const list = mobile.step ? secondary : primary
    const key = mobile.step ? "secondary" : "primary"
    const target = [...list.querySelectorAll(`button[data-${key}]`)].find(b => b.dataset[key] === snapshot.focus)
    requestAnimationFrame(() => {
      list.scrollTop = snapshot.scrollTop
      target?.focus({ preventScroll: true })
      if (target || !mobile.step) window.scrollTo(0, snapshot.scrollY)
      else byId("mobileDrilldownNav").scrollIntoView({ block: "start" })
    })
  }
}
