import {
  state, expandToFullUTCDays, isMultiDeviceMode, setFocus, setInteractiveRegion, setMode, useArchiveSummary, zoomToWindow,
} from "../core/store.js"
import { isPartialArchiveError } from "../core/api.js"
import { byId, formatBytes, formatDateTime, formatShortTime, patchHTML } from "../core/utils.js"
import { deviceName, primaryName, rangeLabel } from "./topbar.js"

const series = { total: "总流量", upload: "上传", download: "下载" }
const intervals = { 60000: "1 分钟", 300000: "5 分钟", 3600000: "1 小时", 86400000: "1 天" }
const emptyMessage = "所选时间范围内没有可用记录。可能当时无流量、尚未开始采集，或历史数据已超过保留期限。"
const clamp = (value, min, max) => Math.min(max, Math.max(min, value))

function noticeHTML(metrics) {
  const { runtime, filters, analysis, data } = state
  if (isPartialArchiveError(runtime.error)) {
    return '部分早期记录只保留了整日汇总，无法精确拆分。 <button data-archive="utc">扩大至完整 UTC 日期</button>'
  }
  const missingFocus = !runtime.loading && !runtime.error && analysis.focus &&
    !data.ranking.some(row => row.label === analysis.focus)
  const clear = missingFocus ? ' <button data-archive="clear-focus">清除聚焦</button>' : ""
  if (filters.mode === "detail" && metrics.hasArchived) {
    const message = metrics.archivedOnly ? "所选时段的明细已过期，无法在细节模式统计用量。"
      : "部分早期明细已过期，当前总量可能不完整。"
    if (analysis.dimension !== "process") {
      return `${message} <button data-archive="summary">切换到汇总</button>${clear}`
    }
    const multi = isMultiDeviceMode()
    const reset = multi && filters.device !== "all" ? "改用设备汇总会切回全部设备。" : ""
    return `${message}应用维度不支持汇总，应用筛选将被移除。${reset}
      <button data-archive="host">改用主机汇总</button>
      <button data-archive="device" ${multi ? "" : 'disabled title="单机模式请使用主机汇总"'}>改用设备汇总</button>${clear}`
  }
  if (metrics.archivedBytes) return `另有 ${formatBytes(metrics.archivedBytes)} 仅保留日汇总，已计入合计，未绘入走势。${clear}`
  if (runtime.loading || runtime.error) return ""
  if (missingFocus) return `所选时段内没有该聚焦项的记录，请清除聚焦或调整时间范围。${clear}`
  if (!metrics.total && !data.ranking.length) return emptyMessage
  return ""
}

function tickLabel(point, bucketMs) {
  if (bucketMs < 3600000) return formatShortTime(point.timestamp)
  const date = formatDateTime(point.timestamp)
  return bucketMs === 3600000 ? date.slice(5) : date.slice(5, 10)
}

/** SVG 的图层和交互层分开更新。尺寸变化只重算坐标，不触发查询。 */
export function mountTrendChart() {
  const svg = byId("trendSvg")
  const axis = byId("trendAxis")
  const tooltip = byId("trendTooltip")
  const notice = byId("trendNotice")
  const zoomPoint = byId("zoomPointBtn")
  const zoomPeak = byId("zoomPeakBtn")
  const { runtime, mobile } = state
  const touchLayout = matchMedia("(max-width: 767px), (pointer: coarse)")
  const left = 80, top = 20
  let right, bottom, points = [], metrics, maximum
  let active = -1, anchor = -1, press = null, keyboard = false
  const x = i => left + (right - left) * (points.length === 1 ? .5 : i / Math.max(1, points.length - 1))
  const y = n => bottom - (bottom - top) * n / maximum
  const valid = point => point && !point.future && !point.archivedOnly
  const visible = () => Object.keys(series).filter(key => runtime.series[key])

  function nearest(event) {
    const offset = event.clientX - svg.getBoundingClientRect().left
    return clamp(Math.round((offset - left) / (right - left) * (points.length - 1)), 0, points.length - 1)
  }

  function paths(keys) {
    // 每段独立闭合填充，避免跨归档缺口连线或把未来时段画成零流量。
    const segments = []
    let segment = []
    points.forEach((point, i) => {
      if (!valid(point)) {
        if (segment.length) segments.push(segment)
        segment = []
      } else segment.push(i)
    })
    if (segment.length) segments.push(segment)
    return segments.map(indices => keys.map(key => {
      const line = "M" + indices.map(i => `${x(i).toFixed(2)},${y(points[i][key]).toFixed(2)}`).join(" L")
      const first = x(indices[0]), last = x(indices.at(-1))
      const fill = key === "total"
        ? `<path d="${line} L${last},${bottom} H${first} Z" fill="url(#trendFill)"/>` : ""
      const dot = indices.length === 1 ? `<circle class="${key}" cx="${first}" cy="${y(points[indices[0]][key])}" r="3" fill="var(--series)"/>` : ""
      return `${fill}<path class="series ${key}" d="${line}"/>${dot}`
    }).join("")).join("")
  }

  function draw() {
    if (!metrics) return
    const width = Math.max(120, svg.clientWidth), height = Math.max(80, svg.clientHeight)
    right = width - 12
    bottom = height - 8
    svg.setAttribute("viewBox", `0 0 ${width} ${height}`)
    const keys = visible()
    maximum = 1
    for (const point of points) {
      if (valid(point)) for (const key of keys) maximum = Math.max(maximum, point[key])
    }
    const grid = Array.from({ length: 5 }, (_, i) => {
      const value = maximum * i / 4
      const label = maximum < 4 && i > 0 && i < 4 ? "" : formatBytes(value)
      return `<line class="grid-line" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>
        <text x="${left - 8}" y="${y(value) + 4}" text-anchor="end">${label}</text>`
    }).join("")
    const current = points.findIndex(p => p.inProgress)
    const currentX = x(current)
    const nowLabel = current < 0 ? "" : `<line x1="${currentX}" x2="${currentX}" y1="${top}" y2="${bottom}"
      stroke="var(--color-text-muted)" stroke-dasharray="3 4"/>
      <text x="${clamp(currentX, left + 22, right - 22)}" y="13" text-anchor="middle">进行中</text>`
    const peak = metrics.peakPoint
    const marker = peak?.total && runtime.series.total
      ? `<circle class="peak-marker" cx="${x(points.indexOf(peak))}" cy="${y(peak.total)}" r="5"
        fill="var(--color-primary)" stroke="white" stroke-width="2"><title>峰值 ${formatBytes(peak.total)}，点击放大</title></circle>` : ""
    patchHTML(svg, `<defs><linearGradient id="trendFill" x1="0" y1="0" x2="0" y2="1">
      <stop stop-color="var(--color-primary)" stop-opacity=".18"/>
      <stop offset="1" stop-color="var(--color-primary)" stop-opacity=".01"/></linearGradient></defs>
      ${grid}${paths(keys)}${nowLabel}${marker}<g class="cursor-layer" pointer-events="none"></g>`)
    const spacing = metrics.bucketMs === 3600000 ? 102 : 60
    const tickCount = Math.min(points.length, 8, Math.max(2, Math.floor((right - left) / spacing)))
    axis.style.marginInline = `${left}px 12px`
    patchHTML(axis, Array.from({ length: tickCount }, (_, i) => {
      const index = Math.round(i * (points.length - 1) / Math.max(1, tickCount - 1))
      return `<span>${tickLabel(points[index], metrics.bucketMs)}</span>`
    }).join(""))
    zoomPeak.disabled = !peak?.total
    showCursor()
  }

  function showCursor() {
    const layer = svg.querySelector(".cursor-layer")
    const point = points[active]
    tooltip.hidden = true
    zoomPoint.disabled = !valid(point)
    if (!layer) return
    if (!point) {
      layer.replaceChildren()
      return
    }
    const cx = x(active)
    const startX = Math.min(x(anchor), cx)
    const band = anchor >= 0 ? `<rect class="selection" x="${startX}" y="${top}"
      width="${Math.max(2, Math.abs(x(anchor) - cx))}" height="${bottom - top}"/>` : ""
    const dots = valid(point) ? visible().map(key => `<circle class="${key}" cx="${cx}" cy="${y(point[key])}"
      r="4" fill="var(--series)" stroke="white" stroke-width="1.5"/>`).join("") : ""
    layer.innerHTML = `${band}<line x1="${cx}" x2="${cx}" y1="${top}" y2="${bottom}" stroke="var(--color-primary)" stroke-dasharray="4 3"/>${dots}`
    const detail = state.filters.mode === "detail"
    let note = ""
    if (point.future) note = "尚未开始"
    else if (point.archivedOnly) note = detail ? "明细已过期，请切换到汇总查看" : "仅保留日汇总，无法拆分"
    else if (point.archived) note = detail ? "仅含未过期明细" : "仅显示可定位的流量"
    else if (point.inProgress) note = "进行中"
    const rows = valid(point) ? Object.entries(series).map(([key, name]) =>
      `<div class="row spread"><span>${name}</span><strong>${formatBytes(point[key])}</strong></div>`).join("") : ""
    tooltip.innerHTML = `<time>${formatDateTime(point.timestamp)}</time>${rows}${note ? `<div>${note}</div>` : ""}`
    tooltip.hidden = false
    const rect = svg.getBoundingClientRect()
    const w = tooltip.offsetWidth, h = tooltip.offsetHeight
    const pos = rect.left + cx
    tooltip.style.left = `${clamp(pos + 12 + w < innerWidth ? pos + 12 : pos - w - 12, 8, innerWidth - w - 8)}px`
    tooltip.style.top = `${clamp(rect.top + top, 8, innerHeight - h - 8)}px`
  }

  function finish() {
    press = null
    active = anchor = -1
    keyboard = false
    mobile.selectedTimestamp = null
    showCursor()
    setInteractiveRegion("trend", false)
  }

  function zoom(start, end) {
    finish()
    zoomToWindow(start, end)
  }

  function zoomAround(point) {
    if (!valid(point)) return
    const { start, endExclusive } = state.filters
    const bucketSpan = point.endExclusive - point.timestamp
    if (bucketSpan > 3600000) {
      return zoom(Math.max(start, point.timestamp), Math.min(endExclusive, point.endExclusive))
    }
    const span = endExclusive - start
    const duration = Math.min(span, span > 3600000 ? 3600000 : 900000)
    const center = (point.timestamp + Math.min(Date.now(), point.endExclusive)) / 2
    const from = clamp(Math.floor((center - duration / 2) / 60000) * 60000, start, endExclusive - duration)
    zoom(from, from + duration)
  }

  function zoomSelection() {
    const first = points[Math.min(anchor, active)], last = points[Math.max(anchor, active)]
    if (first && last) zoom(first.timestamp, last.endExclusive)
  }

  function isMouse(event) {
    return event.pointerType === "mouse" && !touchLayout.matches
  }

  svg.addEventListener("pointerenter", event => {
    if (isMouse(event) && points.length) setInteractiveRegion("trend", true)
  })
  svg.addEventListener("pointerdown", event => {
    if (!event.isPrimary || event.button !== 0 || !points.length) return
    keyboard = false
    active = nearest(event)
    anchor = -1
    press = { id: event.pointerId, x: event.clientX, y: event.clientY, index: active, mouse: isMouse(event) }
    setInteractiveRegion("trend", true)
    if (press.mouse) {
      svg.setPointerCapture(event.pointerId)
      showCursor()
    }
  })
  svg.addEventListener("pointermove", event => {
    if (!isMouse(event) || !points.length || (press && event.pointerId !== press.id)) return
    setInteractiveRegion("trend", true)
    keyboard = false
    const index = nearest(event)
    if (press && Math.abs(event.clientX - press.x) >= 4) anchor = press.index
    if (active === index && anchor < 0) return
    active = index
    showCursor()
  })
  svg.addEventListener("pointerup", event => {
    if (press?.id !== event.pointerId) return
    const down = press
    press = null
    active = nearest(event)
    if (down.mouse && Math.abs(event.clientX - down.x) >= 4) {
      anchor = down.index
      zoomSelection()
    } else if (down.mouse && runtime.series.total && points[active] === metrics.peakPoint && metrics.peakPoint?.total) {
      zoomAround(metrics.peakPoint)
    } else if (!down.mouse && Math.hypot(event.clientX - down.x, event.clientY - down.y) <= 10) {
      mobile.selectedTimestamp = points[active].timestamp
      showCursor()
      setInteractiveRegion("trend", false)
    } else finish()
  })
  svg.addEventListener("pointercancel", finish)
  svg.addEventListener("pointerleave", event => {
    if (!press && !keyboard && isMouse(event)) finish()
  })
  svg.addEventListener("focus", () => {
    if (!press && points.length && svg.matches(":focus-visible")) {
      keyboard = true
      setInteractiveRegion("trend", true)
    }
  })
  svg.addEventListener("blur", () => {
    if (keyboard) finish()
  })
  svg.addEventListener("keydown", event => {
    if (!points.length || !["ArrowLeft", "ArrowRight", "Enter", "Escape"].includes(event.key)) return
    event.preventDefault()
    if (event.key === "Escape") return finish()
    keyboard = true
    setInteractiveRegion("trend", true)
    if (active < 0) active = Math.max(0, points.indexOf(metrics.peakPoint))
    if (event.key === "Enter") {
      if (anchor >= 0) zoomSelection()
      else zoomAround(points[active])
      return
    }
    anchor = event.shiftKey ? (anchor < 0 ? active : anchor) : -1
    active = clamp(active + (event.key === "ArrowLeft" ? -1 : 1), 0, points.length - 1)
    showCursor()
  })
  zoomPoint.addEventListener("click", () => zoomAround(points[active]))
  zoomPeak.addEventListener("click", () => zoomAround(metrics?.peakPoint))
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && active >= 0) finish()
  })
  document.addEventListener("pointerdown", event => {
    if (mobile.selectedTimestamp != null && !byId("trendPanel").contains(event.target)) finish()
  })
  window.addEventListener("scroll", () => {
    if (mobile.selectedTimestamp != null) tooltip.hidden = true
  }, { passive: true })
  window.addEventListener("blur", finish)
  for (const button of document.querySelectorAll("[data-series]")) {
    button.addEventListener("click", () => {
      const key = button.dataset.series
      runtime.series[key] = !runtime.series[key]
      button.setAttribute("aria-pressed", String(runtime.series[key]))
      draw()
    })
  }
  notice.addEventListener("click", event => {
    const action = event.target.closest("[data-archive]")?.dataset.archive
    if (action === "utc") {
      const { start, endExclusive } = expandToFullUTCDays(state.filters.start, state.filters.endExclusive)
      zoom(start, endExclusive)
    } else if (action === "summary") setMode("summary")
    else if (action === "clear-focus") setFocus(null)
    else if (action === "device" || action === "host") useArchiveSummary(action)
  })
  new ResizeObserver(draw).observe(svg)

  return function renderTrend(next, force = false) {
    if (!force && metrics && runtime.interactiveRegions.has("trend")) return
    if (force) {
      press = null
      active = anchor = -1
      mobile.selectedTimestamp = null
    }
    metrics = next
    points = metrics.plotPoints
    if (mobile.selectedTimestamp != null) active = points.findIndex(p => p.timestamp === mobile.selectedTimestamp)
    const focus = state.analysis.focus
    byId("trendScope").textContent = [rangeLabel(), deviceName(state.filters.device), focus && primaryName(focus)].filter(Boolean).join(" · ")
    byId("trendGranularity").textContent = `每 ${intervals[metrics.bucketMs]}`
    byId("restoreRangeBtn").hidden = !runtime.originalRangeSnapshot
    patchHTML(notice, noticeHTML(metrics))
    draw()
  }
}
