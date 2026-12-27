<script setup lang="ts">
import { computed, nextTick, onMounted, onBeforeUnmount, ref, shallowRef, watch } from "vue"
import { IconArrowsMaximize, IconChevronDown, IconX, IconZoomIn } from "@tabler/icons-vue"
import { init, use, graphic, type ECharts } from "echarts/core"
import { LineChart, type LineSeriesOption } from "echarts/charts"
import { GridComponent } from "echarts/components"
import { SVGRenderer } from "echarts/renderers"
import type { Bounds, PlotPoint, Series } from "../core/models.ts"
import { chartScale, computeTrend, restoreOriginalRange, setInteractiveRegion, setRange, setTrendBucket, state, zoomToWindow } from "../core/store.ts"
import { around, bucketLabel, intervals, plottable, tick, tickInterval, trendStats, verticalScale } from "../core/trend.ts"
import { groupRows, groupSeries, weekLabel, type TrendGroup } from "../core/trendSeries.ts"
import { formatBytes, formatPercent, formatShortTime } from "../core/utils.ts"
import { deviceName, primaryName, rangeLabel } from "../core/labels.ts"
import { changeWithUndo } from "../core/navigation.ts"
import Modal from "./Modal.vue"

use([LineChart, GridComponent, SVGRenderer])
const props = defineProps<{ dark: boolean; groups?: TrendGroup[]; groupTitle?: string }>()
const { runtime, filters, data, analysis } = state
const panel = ref<HTMLElement>()
const modal = ref<InstanceType<typeof Modal>>()
const opener = ref<HTMLButtonElement>()
const chartElement = ref<HTMLDivElement>()
const box = ref<HTMLDivElement>()
const series = { total: "总量", upload: "上传", download: "下载" }
const keys = Object.keys(series) as Series[]
const stacked = ref(false), expanded = ref(false)
const large = ref<HTMLElement>()
defineExpose({ large })
const grouped = computed(() => !!props.groupTitle)
const title = computed(() => props.groupTitle || (stacked.value ? "流量构成" : "流量趋势"))
const solo = ref<Series | null>("total")
const part = ref<Series | null>(null)
const focus = computed(() => stacked.value ? part.value : solo.value)
const groupMeasure = ref<Series>("total")
const groupFocus = ref<string | null>(null)
const measure = computed(() => grouped.value ? groupMeasure.value : focus.value ?? "total")
const enabled = computed(() => focus.value ? [focus.value] : keys)
const scale = computed(() => chartScale(state))
const metrics = computed(() => computeTrend())
const weekly = computed(() => metrics.value.bucketMs === 604800000)
const timeline = computed(() => metrics.value.plotPoints.filter(p => !p.future))
const groups = computed(() => groupSeries(props.groups ?? [], metrics.value.plotPoints))
const focusedGroup = computed(() => groups.value.find(g => g.id === groupFocus.value))
const visible = computed(() => focusedGroup.value ? [focusedGroup.value] : groups.value)
const points = computed(() => grouped.value ? groupRows(visible.value, measure.value, stacked.value) : timeline.value)
const stats = computed(() => !grouped.value && measure.value === "total" ? metrics.value
  : trendStats(points.value, measure.value, metrics.value.bucketMs))
const multiple = computed(() => grouped.value && visible.value.length > 1)
const peak = computed(() => stats.value.peakPoint)
const peakGroup = computed(() => {
  const p = peak.value
  if (!grouped.value || !p || (multiple.value && stacked.value)) return
  const index = points.value.indexOf(p)
  return visible.value.find(g => plottable(g.points[index]) && g.points[index][measure.value] === p[measure.value])
})
const peakName = computed(() => grouped.value ? peakGroup.value?.name ?? "图中合计" : "")
const active = ref(-1), anchor = ref(-1)
const selected = computed(() => points.value[active.value])
const cursor = ref(0), startX = ref(0), width = ref(0), divisions = ref(3)
const future = computed(() => !!data.trend.length && !timeline.value.length)
const zoomable = computed(() => metrics.value.plotPoints.length > 1)
const marker = shallowRef<{ left: number; top: number }>()
// 分组峰值还要显示对象名。只在接近图表边缘时移动文字，圆点仍标在真实峰值处。
const peakStyle = computed(() => {
  if (!marker.value) return
  const half = Math.min(grouped.value ? 174 : 118, width.value / 2)
  return {
    left: Math.max(half, Math.min(marker.value.left, width.value - half)) + "px",
    top: marker.value.top + "px", maxWidth: 2 * half + "px",
  }
})
const pinned = ref(false)
const peakLabel = computed(() => {
  const point = peak.value
  if (!point) return ""
  if (weekly.value || metrics.value.utc || metrics.value.bucketMs === 86400000) return axisTick(point)
  const day = filters.endExclusive - filters.start > 86400000 ? tick(point.timestamp, 86400000) + " " : ""
  return day + formatShortTime(point.timestamp) + "–" + formatShortTime(point.endExclusive)
})
let chart: ECharts
let resize: ResizeObserver
let keyboard = false
let inspected: Bounds | undefined
let press: { id: number; index: number; x: number; y: number; mouse: boolean } | null = null

function sampleNote(p: PlotPoint) {
  if (p.coverage === "expired") return "已超出保留期"
  if (p.coverage === "unobserved") return "未采集"
  if (p.archivedOnly) return "汇总精度不足，无法拆分"
  return [p.inProgress && "进行中", p.coverage === "partial" && "部分采样", p.archived && "仅显示可定位的流量"].filter(Boolean).join(" · ")
}
const note = computed(() => selected.value ? sampleNote(selected.value) : "")
const readings = computed(() => visible.value.map(g => {
  const point = g.points[active.value]
  const status = !plottable(point) ? sampleNote(point)
    : point.archived ? "部分可定位" : point.coverage === "partial" ? "部分采样" : ""
  return { id: g.id, name: g.name, color: g.color, point, status }
}))
const tipWidth = computed(() => Math.min(width.value, grouped.value ? 266 : 206))
const tipLeft = computed(() => {
  const space = tipWidth.value + 12
  return Math.max(0, Math.min(width.value - tipWidth.value, cursor.value + (cursor.value + space > width.value ? -space : 12)))
})
const empty = computed(() => {
  if (runtime.pending.has("trend")) return "正在读取趋势…"
  if (!data.trend.length && runtime.errors.trend) return "趋势读取失败，请重试"
  if (future.value) return "所选时段尚未开始"
  if (metrics.value.archivedOnly) return "该时段没有可精确绘制的流量"
  if (grouped.value) {
    if (!groups.value.length) return "所选时段没有可对比的分组。"
    if (!points.value.some(plottable)) return "当前分组没有可绘制的采样记录。"
    return ""
  }
  if (!metrics.value.total && !data.ranking.length && !runtime.errors.ranking) {
    if (runtime.hubMode && filters.device === "all" && data.devices.length === 1 && !data.devices[0].lastBucketEnd) {
      return "还没有收到流量。请在采集设备上设置此中心的上报地址。"
    }
    return metrics.value.unavailable ? "所选时段没有可用的采样记录。" : "已采样时段没有流量。"
  }
  if (!points.value.length) return "该时段尚未开始"
  return ""
})

function toggle(key: Series | null) {
  const current = stacked.value ? part : solo
  current.value = key === current.value ? null : key
}
function expand() {
  panel.value!.style.minHeight = panel.value!.offsetHeight + "px"
  expanded.value = true
}
async function collapse() {
  expanded.value = false
  panel.value!.style.minHeight = ""
  await nextTick()
  opener.value?.focus({ preventScroll: true })
}
function axisTick(point: PlotPoint) {
  if (weekly.value) return weekLabel(point, metrics.value.utc)
  const at = point.timestamp
  if (metrics.value.utc) return new Date(at).toISOString().slice(5, 10)
  if (metrics.value.bucketMs === 86400000) return tick(at, 86400000)
  return filters.endExclusive - filters.start > 86400000 ? tick(at, 3600000) : formatShortTime(at)
}
const left = computed(() => width.value < 560 ? 54 : 65)
const right = computed(() => weekly.value ? 34 : 20)
const plotWidth = computed(() => width.value - left.value - right.value)
const step = computed(() => weekly.value ? Math.max(1, Math.ceil(points.value.length * 84 / Math.max(1, plotWidth.value)))
  : tickInterval(points.value.length, metrics.value.bucketMs, plotWidth.value))
const axis = computed(() => verticalScale(points.value.reduce((max, p) => Math.max(max, p[measure.value]), 0), divisions.value))
const slotWidth = computed(() => plotWidth.value / points.value.length)

function updateCursor() {
  if (active.value < 0 || empty.value) return
  cursor.value = chart.convertToPixel({ xAxisIndex: 0 }, active.value) as number
  startX.value = anchor.value < 0 ? cursor.value : chart.convertToPixel({ xAxisIndex: 0 }, anchor.value) as number
}
function positionOverlay() {
  marker.value = undefined
  if (empty.value) return
  if (peak.value) {
    const [x, y] = chart.convertToPixel({ gridIndex: 0 }, [points.value.indexOf(peak.value), peak.value[measure.value]]) as number[]
    marker.value = { left: x, top: y }
  }
  updateCursor()
}

// 折线、构成柱和采样状态共用等宽的时间刻度，切换时保持同一时间的位置。
function draw() {
  if (!chart || !chartElement.value?.clientWidth) return
  width.value = chartElement.value.clientWidth
  if (empty.value) {
    chart.clear()
    return
  }
  const styles = getComputedStyle(chartElement.value)
  const color = (key: string) => styles.getPropertyValue("--" + key).trim()
  const rows = points.value
  const font = { color: color("muted"), fontFamily: "system-ui", fontSize: width.value < 560 ? 10 : 11, hideOverlap: true }
  function line(name: string, samples: PlotPoint[], key: Series, stroke: string, single: boolean): LineSeriesOption {
    const total = !grouped.value && key === "total"
    const isolated = (i: number) => !plottable(samples[i - 1]) && !plottable(samples[i + 1])
    return {
      type: "line", name, silent: true, animation: false,
      data: samples.map((p, i) => {
        if (!plottable(p)) return null
        return isolated(i) ? { value: p[key], symbolSize: 6 } : p[key]
      }),
      showSymbol: samples.some((p, i) => plottable(p) && isolated(i)),
      showAllSymbol: true, symbol: "circle", symbolSize: 0, connectNulls: false,
      lineStyle: { color: stroke, width: single ? 2 : 1.65, type: !single && total ? "dashed" : "solid" },
      itemStyle: { color: stroke }, z: total ? 4 : 3,
      areaStyle: single ? { color: new graphic.LinearGradient(0, 0, 0, 1,
        [{ offset: 0, color: stroke + "49" }, { offset: 1, color: stroke + "04" }]) } : undefined,
    }
  }
  const lines = stacked.value ? [] : grouped.value
    ? visible.value.map(g => line(g.id, g.points, measure.value, color(g.color), !multiple.value))
    : enabled.value.map(key => line(key, rows, key, color(key), !!focus.value))
  const { interval, max, formatter } = axis.value
  const { bucketMs, utc } = metrics.value
  const first = rows[0].timestamp
  chart.setOption({
    animation: false,
    grid: { left: left.value, top: 33, right: right.value, bottom: 27, outerBoundsMode: "none" },
    xAxis: {
      type: "category", data: rows.map(p => String(p.timestamp)), boundaryGap: true,
      axisLine: { show: false }, axisTick: { show: false },
      axisLabel: { ...font, interval: (index: number, ts: string) => {
        if (weekly.value) return index % step.value === 0
        if (bucketMs === 86400000) return index % (step.value / bucketMs) === 0
        const offset = utc ? 0 : new Date(+ts).getTimezoneOffset() * 60000
        return (+ts - offset) % step.value === 0 || (+ts === first && rows.length < 3)
      }, formatter: (_ts: string, index: number) => axisTick(rows[index]) },
    },
    yAxis: {
      type: "value", min: 0, max, interval,
      axisLabel: { ...font, formatter },
      splitLine: { lineStyle: { type: "dashed", color: color("line") } },
    },
    series: lines,
  }, { notMerge: true })
  positionOverlay()
}

function inspect() {
  if (inspected) return
  inspected = { start: filters.start, endExclusive: filters.endExclusive }
  setInteractiveRegion("trend", true)
}
function reset() {
  if (press && box.value?.hasPointerCapture(press.id)) box.value.releasePointerCapture(press.id)
  active.value = anchor.value = -1
  press = null
  inspected = undefined
  pinned.value = keyboard = false
  setInteractiveRegion("trend", false)
}
function nearest(event: PointerEvent) {
  const offset = event.clientX - chartElement.value!.getBoundingClientRect().left
  const index = chart.convertFromPixel({ xAxisIndex: 0 }, offset) as number
  return Math.max(0, Math.min(points.value.length - 1, Math.round(index)))
}
function hitPeak(event: PointerEvent) {
  if (!marker.value || !mouse(event) || !zoomable.value) return false
  const { x, y } = box.value!.getBoundingClientRect()
  return Math.hypot(event.clientX - x - marker.value.left, event.clientY - y - marker.value.top) <= 6
}
// 在折线段上命中最近的曲线。几条线完全重合时仍可用图例单独选择。
function hitLine(event: PointerEvent) {
  if (grouped.value || stacked.value || solo.value || !plottable(selected.value)) return
  const rect = box.value!.getBoundingClientRect()
  const pos = (event.clientX - rect.left - left.value) / slotWidth.value - .5
  const next = active.value + (pos >= active.value ? 1 : -1)
  const p = selected.value, q = points.value[next]
  const delta = Math.abs(pos - active.value)
  let distance = mouse(event) ? 6 : 10, hit: Series | undefined
  for (const key of keys) {
    const value = plottable(q) ? p[key] + (q[key] - p[key]) * delta : p[key]
    const y = chart.convertToPixel({ yAxisIndex: 0 }, value) as number
    const d = Math.hypot(event.clientY - rect.top - y, plottable(q) ? 0 : delta * slotWidth.value)
    if (d < distance) { distance = d; hit = key }
  }
  return hit
}
function zoom(point: PlotPoint | null, nearby = false) {
  if (!point || !plottable(point) || !zoomable.value) return
  const bounds = inspected ?? filters
  const { start, endExclusive } = nearby && !weekly.value ? around(point, bounds)
    : { start: Math.max(bounds.start, point.timestamp), endExclusive: Math.min(bounds.endExclusive, point.endExclusive) }
  reset()
  zoomToWindow(start, endExclusive)
  if (!nearby) modal.value?.dismiss()
}
function select() {
  const first = points.value[Math.min(active.value, anchor.value)]
  const last = points.value[Math.max(active.value, anchor.value)]
  if (!first || !last) return reset()
  const { start, endExclusive } = inspected ?? filters
  reset()
  zoomToWindow(Math.max(start, first.timestamp), Math.min(endExclusive, last.endExclusive))
}
function mouse(event: PointerEvent) {
  return event.pointerType === "mouse"
}
function down(event: PointerEvent) {
  if (!event.isPrimary || event.button !== 0 || empty.value) return
  keyboard = false
  const index = nearest(event)
  press = { id: event.pointerId, x: event.clientX, y: event.clientY, index, mouse: mouse(event) }
  anchor.value = -1
  inspect()
  if (press.mouse) box.value!.setPointerCapture(event.pointerId)
}
function move(event: PointerEvent) {
  if (!mouse(event) || empty.value || (pinned.value && !press) || (press && event.pointerId !== press.id)) return
  inspect()
  keyboard = false
  active.value = nearest(event)
  if (press && Math.abs(event.clientX - press.x) >= 4) anchor.value = press.index
}
function up(event: PointerEvent) {
  if (press?.id !== event.pointerId) return
  const down = press
  press = null
  const previous = active.value
  active.value = nearest(event)
  if (down.mouse && Math.abs(event.clientX - down.x) >= 4) {
    anchor.value = down.index
    select()
  } else if (Math.hypot(event.clientX - down.x, event.clientY - down.y) <= 10) {
    const hit = hitLine(event)
    if (hit) { toggle(hit); reset() }
    else if (hitPeak(event)) zoom(peak.value)
    else if (pinned.value && previous === active.value) reset()
    else pinned.value = true
  } else reset()
}
function keydown(event: KeyboardEvent) {
  if (empty.value || !["ArrowLeft", "ArrowRight", "Enter", "Escape"].includes(event.key)) return
  if (event.key === "Escape" && active.value < 0) return
  event.preventDefault()
  if (event.key === "Escape") return reset()
  keyboard = true
  inspect()
  if (active.value < 0) active.value = peak.value ? points.value.indexOf(peak.value) : 0
  if (event.key === "Enter") return anchor.value >= 0 ? select() : zoom(selected.value, event.shiftKey)
  anchor.value = event.shiftKey ? (anchor.value >= 0 ? anchor.value : active.value) : -1
  active.value = Math.min(points.value.length - 1, Math.max(0, active.value + (event.key === "ArrowLeft" ? -1 : 1)))
}
function outside(event: PointerEvent) {
  if (pinned.value && !panel.value?.contains(event.target as Node)) reset()
}
function escape(event: KeyboardEvent) {
  if (event.key === "Escape" && active.value >= 0) reset()
}

function resizeChart() {
  const el = chartElement.value
  if (!el?.clientWidth || (chart.getWidth() === el.clientWidth && chart.getHeight() === el.clientHeight)) return
  const prevStep = step.value, prevLeft = left.value, prevDivisions = divisions.value
  width.value = el.clientWidth
  divisions.value = el.clientHeight >= 440 ? 6 : 3
  chart.resize()
  if (prevStep !== step.value || prevLeft !== left.value || prevDivisions !== divisions.value) draw()
  else positionOverlay()
}

watch([active, anchor], updateCursor)
watch(expanded, () => nextTick(resizeChart))
watch(() => runtime.revision, reset)
watch(() => props.groupTitle, () => { groupFocus.value = null; reset() })
watch(empty, message => { if (message && inspected) reset() })
watch(groups, next => {
  if (next.length && !focusedGroup.value) groupFocus.value = null
})
watch([points, measure, enabled, stacked, () => props.dark, empty], draw, { flush: "post" })
onMounted(() => {
  chart = init(chartElement.value!, undefined, { renderer: "svg" })
  resize = new ResizeObserver(resizeChart)
  resize.observe(chartElement.value!)
  window.addEventListener("blur", reset)
  document.addEventListener("pointerdown", outside)
  document.addEventListener("keydown", escape)
  draw()
})
onBeforeUnmount(() => {
  reset()
  resize.disconnect()
  chart.dispose()
  window.removeEventListener("blur", reset)
  document.removeEventListener("pointerdown", outside)
  document.removeEventListener("keydown", escape)
})
</script>

<template>
  <section ref="panel" id="trendPanel" :aria-label="title">
    <Modal v-if="expanded" ref="modal" :title="title" @close="collapse">
      <div id="trendLarge" ref="large"></div>
    </Modal>
    <Teleport :to="expanded ? '#trendLarge' : 'body'" :disabled="!expanded">
      <div class="trend-view" :class="{ grouped, dark }" :style="{ '--metric': 'var(--' + (peakGroup?.color ?? measure) + ')' }">
        <div v-if="expanded" class="trend-scope row muted">
          {{ deviceName(filters.device) }}{{ analysis.focus ? " · " + primaryName(analysis.focus) : "" }} · {{ rangeLabel }}
          <button v-if="runtime.originalRangeSnapshot" id="restoreLargeRangeBtn" class="link" @click="changeWithUndo(restoreOriginalRange, 'range')">恢复原范围</button>
        </div>
        <div class="trend-heading row" :class="{ selectable: $slots.group && !grouped }">
          <h2 v-if="!expanded">{{ title }}</h2>
          <div class="trend-options row">
            <slot name="group" />
            <label class="trend-grain row">
              <select :value="scale.manual" aria-label="时间粒度" @change="setTrendBucket(Number(($event.target as HTMLSelectElement).value))">
                <option value="0">自动 · {{ intervals[scale.auto] }}</option>
                <option v-for="size in scale.options" :key="size" :value="size">{{ intervals[size] }}</option>
              </select>
              <IconChevronDown aria-hidden="true" />
            </label>
            <span v-if="metrics.utc" class="muted">UTC</span>
            <div v-if="grouped" class="group-measure row" role="group" aria-label="流量指标">
              <button v-for="k in keys" :key="k" class="plain" :data-series="k"
                :aria-pressed="measure === k" @click="groupMeasure = k">{{ series[k] }}</button>
            </div>
          </div>
          <span class="muted average" v-if="!empty && !multiple && stats.averageBytesPerBucket !== null">均值 {{ formatBytes(stats.averageBytesPerBucket) }}</span>
          <slot name="context" />
          <div class="segmented trend-mode" :class="{ summary: stacked }" role="group" aria-label="图表视图">
            <button class="plain" :aria-pressed="!stacked" @click="stacked = false">趋势</button>
            <button class="plain" :aria-pressed="stacked" @click="stacked = true">构成</button>
          </div>
          <button v-if="!expanded" ref="opener" class="plain expand-trend" aria-haspopup="dialog"
            title="最大化" :aria-label="'最大化' + title" @click="expand"><IconArrowsMaximize /></button>
        </div>
        <div ref="box" id="trendChartWrap" :tabindex="empty ? -1 : 0" role="group" :aria-label="title" aria-describedby="trendHelp"
          :aria-busy="runtime.pending.has('trend')"
          @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="reset"
          @pointerleave="!pinned && !press && !keyboard && mouse($event) && reset()"
          @blur="keyboard && reset()" @keydown="keydown">
          <div id="trendChart" ref="chartElement" aria-hidden="true" :class="{ plotted: !empty }"></div>
          <p class="sr-only" id="trendHelp">左右方向键选择时段，按住 Shift 扩展选区，回车查看该时段，Shift 加回车放大附近，Esc 取消。</p>
          <div v-if="empty" class="chart-empty muted" :class="{ pending: runtime.pending.has('trend') }" role="status">
            {{ empty }}<button v-if="future" class="link" @click="setRange('today')">回到今天</button>
          </div>
          <template v-else>
            <div class="trend-slots" v-memo="[points, stacked, measure, focus, axis.max, left, right]" :style="{ left: left + 'px', right: right + 'px' }" aria-hidden="true">
              <div v-for="(p, index) in points" :key="p.timestamp" :class="{
                missing: !plottable(p), partial: plottable(p) && (p.archived || p.coverage === 'partial'), ongoing: p.inProgress,
              }">
                <div v-if="grouped && stacked && plottable(p) && p[measure]" class="trend-bar group-bar" :style="{ height: p[measure] / axis.max * 100 + '%' }">
                  <template v-for="g in visible" :key="g.id">
                    <i v-if="plottable(g.points[index]) && g.points[index][measure]"
                      :style="{ background: 'var(--' + g.color + ')', height: g.points[index][measure] / p[measure] * 100 + '%' }"></i>
                  </template>
                </div>
                <div v-else-if="!grouped && stacked && plottable(p)" class="trend-bar" :style="{ height: p[measure] / axis.max * 100 + '%' }">
                  <i v-if="part !== 'download'" :style="{ height: part || !p.total ? '100%' : p.upload / p.total * 100 + '%' }"></i>
                </div>
              </div>
            </div>
            <template v-if="marker && peak">
              <span class="peak-dot" :style="{ left: marker.left + 'px', top: marker.top + 'px' }"></span>
              <button class="peak plain" :disabled="!zoomable" :title="'查看' + peakName + series[measure] + '峰值时段排行'"
                :aria-label="'查看' + peakName + series[measure] + '峰值时段 ' + bucketLabel(peak, metrics.utc)"
                :style="peakStyle"
                @pointerdown.stop @pointermove.stop @click.stop="zoom(peak)" @keydown.stop>
                <span v-if="grouped" class="group-name">{{ peakName }}</span>
                <span class="peak-text">{{ peakLabel }}　{{ formatBytes(peak[measure]) }}</span>
                <IconZoomIn v-if="zoomable" />
              </button>
            </template>
            <template v-if="selected">
              <div class="cursor" :style="{ left: cursor + 'px' }"></div>
              <div class="band" v-if="anchor >= 0" :style="{ left: Math.min(cursor, startX) - slotWidth / 2 + 'px', width: Math.abs(cursor - startX) + slotWidth + 'px' }"></div>
              <div role="tooltip" id="trendTooltip" aria-live="polite" :style="{ left: tipLeft + 'px', width: tipWidth + 'px' }"
                :class="{ scrollable: grouped && pinned }" @pointerdown.stop @pointermove.stop>
                <time>{{ bucketLabel(selected, metrics.utc) }}</time>
                <template v-if="grouped">
                  <div class="row spread">
                    <span>{{ series[measure] }}{{ selected.inProgress ? " · 进行中" : "" }}</span>
                    <span v-if="multiple && stacked && plottable(selected)">图中合计 {{ formatBytes(selected[measure]) }}</span>
                  </div>
                  <div v-for="g in readings" class="row group-reading" :key="g.id">
                    <i class="swatch" :style="{ background: 'var(--' + g.color + ')' }"></i>
                    <span class="group-name">{{ g.name }}</span>
                    <span v-if="g.status">{{ g.status }}</span>
                    <strong v-if="plottable(g.point)">{{ formatBytes(g.point[measure]) }}</strong>
                  </div>
                </template>
                <template v-else-if="plottable(selected)">
                  <div v-for="k in (measure === 'total' ? keys : [measure])" class="row spread" :key="k">
                    {{ series[k] }}<strong>{{ formatBytes(selected[k]) }}</strong>
                  </div>
                  <div v-if="metrics[measure]" class="row spread">占所选{{ series[measure] }}<strong>{{ formatPercent(selected[measure], metrics[measure]) }}</strong></div>
                  <div v-if="selected.coverage === 'observed' && !selected.archived && !selected.inProgress" class="row spread">
                    平均速率<strong>{{ formatBytes(selected[measure] * 1000 / (selected.endExclusive - selected.timestamp)) }}/s</strong>
                  </div>
                </template>
                <div v-if="!grouped && note">{{ note }}</div>
              </div>
            </template>
          </template>
        </div>
        <div v-if="!empty || (grouped && groups.length && !future && !runtime.pending.has('trend'))" class="trend-footer row">
          <div v-if="grouped" class="legend group-legend row" role="group" aria-label="图例">
            <button class="plain" :aria-pressed="!focusedGroup" @click="groupFocus = null">全部</button>
            <button v-for="g in groups" :key="g.id" class="plain" :title="g.name" :aria-pressed="focusedGroup === g"
              @click="groupFocus = focusedGroup === g ? null : g.id">
              <i class="swatch" :style="{ background: 'var(--' + g.color + ')' }"></i>
              <span class="group-name">{{ g.name }}</span>
            </button>
          </div>
          <div v-else class="legend row" role="group" aria-label="图例">
            <button class="plain" :aria-pressed="!focus" @click="toggle(null)">全部</button>
            <button v-for="k in (stacked ? keys.slice(1) : keys)" :key="k" :data-series="k" :aria-pressed="focus === k"
              :title="focus === k ? '显示全部' : '只看' + series[k]" class="plain" @click="toggle(k)">{{ series[k] }}</button>
          </div>
          <span v-if="metrics.hasInProgress" class="muted ongoing-note">末段进行中</span>
          <span v-if="!empty && !pinned && zoomable" class="muted chart-hint">{{ !grouped && !stacked && !focus ? '点击曲线单独查看' : '拖动选择时段' }}</span>
          <div v-if="!empty && pinned && selected" class="trend-actions row">
            <template v-if="zoomable && plottable(selected)">
              <button class="link" @click="zoom(selected)">查看该时段</button>
              <button v-if="!weekly && selected.endExclusive - selected.timestamp < 3600000 && filters.endExclusive - filters.start > 900000"
                class="link" @click="zoom(selected, true)"><IconZoomIn />放大附近</button>
            </template>
            <button class="plain" aria-label="取消选中" @click="reset"><IconX /></button>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.grouped {
  --group-0: var(--total);
  --group-1: var(--download);
  --group-2: var(--upload);
  --group-3: #aa5108;
  --group-4: #bb3568;
  --group-5: #517518;
  --group-6: #246c93;
  --group-7: #835745;
}
.grouped.dark {
  --group-3: #ffae61;
  --group-4: #ff89bc;
  --group-5: #b3d770;
  --group-6: #74d1ef;
  --group-7: #ddb398;
}
.grouped .trend-heading { gap: 4px 8px; }
.trend-options { display: contents; }
.group-measure { gap: 2px; }
.group-measure .plain { font-weight: 520; color: var(--muted); }
.group-measure [aria-pressed="true"] { font-weight: 630; background: var(--tint); color: var(--accent); }
.group-bar { flex-direction: column-reverse; background: transparent; }
.group-name { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.swatch { flex: none; width: 12px; height: 4px; border-radius: 2px; }
.group-legend { flex-wrap: wrap; max-width: 100%; }
.group-legend button { max-width: min(100%, 16em); }
.group-legend [aria-pressed="true"] { max-width: 100%; }
.group-legend [aria-pressed="true"] .group-name { white-space: normal; text-align: left; }
.grouped #trendChartWrap { min-height: 212px; }
.grouped #trendTooltip { max-height: calc(100% - 12px); overflow: auto; padding: 8px 10px; line-height: 1.5; }
.grouped #trendTooltip.scrollable { pointer-events: auto; }
.group-reading { gap: 6px; }
.group-reading .group-name { flex: 1; }
.group-reading strong { white-space: nowrap; }
.group-reading .swatch { height: 8px; width: 8px; outline: 1px solid var(--surface); }
@media (max-width: 767px), (any-pointer: coarse) {
  .group-measure .plain { min-width: 44px; }
  .grouped .trend-actions { order: -1; }
}
@media (max-width: 767px) {
  .grouped .trend-heading { gap: 0 4px; }
  .trend-heading.selectable { flex-wrap: nowrap; }
  .selectable h2, .selectable .expand-trend, .trend-options .muted { flex: none; }
  .selectable .trend-options, .grouped .trend-options { display: flex; gap: 4px; }
  .grouped .trend-options { flex-basis: 100%; order: 1; }
  .group-measure { margin-left: auto; gap: 0; flex: none; }
  .group-legend button { max-width: min(100%, 12em); }
  #trendLarge .grouped #trendChartWrap { height: max(230px, 100dvh - 440px); }
}
@media (max-width: 379px) {
  .selectable h2 { display: none; }
  .grouped .trend-options { gap: 2px; }
  .trend-options :deep(.trend-grain select) { padding-inline: 2px 14px; }
  .trend-options :deep(.trend-grain svg) { right: 0; }
}
</style>
