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
import { formatBytes, formatPercent, formatShortTime } from "../core/utils.ts"
import { deviceName, primaryName, rangeLabel } from "../core/labels.ts"
import Modal from "./Modal.vue"

use([LineChart, GridComponent, SVGRenderer])
const props = defineProps<{ dark: boolean }>()
const { runtime, filters, data, analysis } = state
const panel = ref<HTMLElement>()
const modal = ref<InstanceType<typeof Modal>>()
const opener = ref<HTMLButtonElement>()
const chartElement = ref<HTMLDivElement>()
const box = ref<HTMLDivElement>()
const series = { total: "总量", upload: "上传", download: "下载" }
const keys = Object.keys(series) as Series[]
const stacked = ref(false), expanded = ref(false)
const title = computed(() => stacked.value ? "流量构成" : "流量趋势")
const solo = ref<Series | null>("total")
const part = ref<Series | null>(null)
const focus = computed(() => stacked.value ? part.value : solo.value)
const measure = computed(() => focus.value ?? "total")
const enabled = computed(() => focus.value ? [focus.value] : keys)
const scale = computed(() => chartScale(state))
const metrics = computed(() => computeTrend())
const points = computed(() => metrics.value.plotPoints.filter(p => !p.future))
const stats = computed(() => measure.value === "total" ? metrics.value : trendStats(points.value, measure.value, metrics.value.bucketMs))
const peak = computed(() => stats.value.peakPoint)
const active = ref(-1), anchor = ref(-1)
const selected = computed(() => points.value[active.value])
const cursor = ref(0), startX = ref(0), width = ref(0), divisions = ref(3)
const future = computed(() => !!data.trend.length && !points.value.length)
const zoomable = computed(() => filters.endExclusive - filters.start > 60000)
const marker = shallowRef<{ left: number; top: number }>()
const pinned = ref(false)
const peakLabel = computed(() => {
  const point = peak.value
  if (!point) return ""
  if (metrics.value.utc || metrics.value.bucketMs === 86400000) return axisTick(point.timestamp)
  const day = filters.endExclusive - filters.start > 86400000 ? tick(point.timestamp, 86400000) + " " : ""
  return day + formatShortTime(point.timestamp) + "–" + formatShortTime(point.endExclusive)
})
let chart: ECharts
let resize: ResizeObserver
let keyboard = false
let inspected: Bounds | undefined
let press: { id: number; index: number; x: number; y: number; mouse: boolean } | null = null

const note = computed(() => {
  const p = selected.value
  if (!p) return ""
  if (p.coverage === "expired") return "已超出保留期"
  if (p.coverage === "unobserved") return "未采集"
  if (p.archivedOnly) return "汇总精度不足，无法拆分"
  return [p.inProgress && "进行中", p.coverage === "partial" && "部分采样", p.archived && "仅显示可定位的流量"].filter(Boolean).join(" · ")
})
const empty = computed(() => {
  if (runtime.pending.has("trend")) return "正在读取趋势…"
  if (!data.trend.length && runtime.errors.trend) return "趋势读取失败，请重试"
  if (future.value) return "所选时段尚未开始"
  if (metrics.value.archivedOnly) return "该时段没有可精确绘制的流量"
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
function axisTick(at: number) {
  if (metrics.value.utc) return new Date(at).toISOString().slice(5, 10)
  if (metrics.value.bucketMs === 86400000) return tick(at, 86400000)
  return filters.endExclusive - filters.start > 86400000 ? tick(at, 3600000) : formatShortTime(at)
}
const left = computed(() => width.value < 560 ? 54 : 65)
const plotWidth = computed(() => width.value - left.value - 20)
const step = computed(() => tickInterval(points.value.length, metrics.value.bucketMs, plotWidth.value))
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
  const lines: LineSeriesOption[] = stacked.value ? [] : enabled.value.map(key => ({
    type: "line", name: key, silent: true, animation: false,
    data: rows.map((p, i) => {
      if (!plottable(p)) return null
      if (!plottable(rows[i - 1]) && !plottable(rows[i + 1])) return { value: p[key], symbolSize: 6 }
      return p[key]
    }),
    showSymbol: rows.some((p, i) => plottable(p) && !plottable(rows[i - 1]) && !plottable(rows[i + 1])),
    showAllSymbol: true, symbol: "circle", symbolSize: 0, connectNulls: false,
    lineStyle: { color: color(key), width: focus.value ? 2 : 1.65, type: !focus.value && key === "total" ? "dashed" : "solid" },
    itemStyle: { color: color(key) }, z: key === "total" ? 4 : 3,
    areaStyle: focus.value ? { color: new graphic.LinearGradient(0, 0, 0, 1,
      [{ offset: 0, color: color(key) + "49" }, { offset: 1, color: color(key) + "04" }]) } : undefined,
  }))
  const { interval, max, formatter } = axis.value
  const { bucketMs, utc } = metrics.value
  const first = rows[0].timestamp
  chart.setOption({
    animation: false,
    grid: { left: left.value, top: 33, right: 20, bottom: 27, outerBoundsMode: "none" },
    xAxis: {
      type: "category", data: rows.map(p => String(p.timestamp)), boundaryGap: true,
      axisLine: { show: false }, axisTick: { show: false },
      axisLabel: { ...font, interval: (index: number, ts: string) => {
        if (bucketMs === 86400000) return index % (step.value / bucketMs) === 0
        const offset = utc ? 0 : new Date(+ts).getTimezoneOffset() * 60000
        return (+ts - offset) % step.value === 0 || (+ts === first && rows.length < 3)
      }, formatter: (ts: string) => axisTick(+ts) },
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
  if (stacked.value || solo.value || !plottable(selected.value)) return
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
  const { start, endExclusive } = nearby ? around(point, bounds) : { start: point.timestamp, endExclusive: point.endExclusive }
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
watch([points, enabled, stacked, () => props.dark, empty], draw, { flush: "post" })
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
      <div id="trendLarge"></div>
    </Modal>
    <Teleport :to="expanded ? '#trendLarge' : 'body'" :disabled="!expanded">
      <div class="trend-view" :style="{ '--metric': 'var(--' + measure + ')' }">
        <div v-if="expanded" class="trend-scope row muted">
          {{ deviceName(filters.device) }}{{ analysis.focus ? " · " + primaryName(analysis.focus) : "" }} · {{ rangeLabel }}
          <button v-if="runtime.originalRangeSnapshot" class="link" @click="restoreOriginalRange">恢复原范围</button>
        </div>
        <div class="trend-heading row">
          <h2 v-if="!expanded">{{ title }}</h2>
          <label class="trend-grain row">
            <select :value="scale.manual" aria-label="时间粒度" @change="setTrendBucket(Number(($event.target as HTMLSelectElement).value))">
              <option value="0">自动 · {{ intervals[scale.auto] }}</option>
              <option v-for="size in scale.options" :key="size" :value="size">{{ intervals[size] }}</option>
            </select>
            <IconChevronDown aria-hidden="true" />
          </label>
          <span v-if="metrics.utc" class="muted">UTC</span>
          <span class="muted average" v-if="stats.averageBytesPerBucket !== null">均值 {{ formatBytes(stats.averageBytesPerBucket) }}</span>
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
            <div class="trend-slots" v-memo="[points, stacked, focus, axis.max, left]" :style="{ left: left + 'px' }" aria-hidden="true">
              <div v-for="p in points" :key="p.timestamp" :class="{
                missing: !plottable(p), partial: plottable(p) && (p.archived || p.coverage === 'partial'), ongoing: p.inProgress,
              }">
                <div v-if="stacked && plottable(p)" class="trend-bar" :style="{ height: p[measure] / axis.max * 100 + '%' }">
                  <i v-if="part !== 'download'" :style="{ height: part || !p.total ? '100%' : p.upload / p.total * 100 + '%' }"></i>
                </div>
              </div>
            </div>
            <template v-if="marker && peak">
              <span class="peak-dot" :style="{ left: marker.left + 'px', top: marker.top + 'px' }"></span>
              <button class="peak plain" :disabled="!zoomable" :title="'查看' + series[measure] + '峰值时段排行'"
                :aria-label="'查看' + series[measure] + '峰值时段 ' + bucketLabel(peak, metrics.utc)"
                :style="{ left: Math.max(118, Math.min(marker.left, width - 118)) + 'px', top: marker.top + 'px' }"
                @pointerdown.stop @pointermove.stop @click.stop="zoom(peak)" @keydown.stop>
                <span class="peak-text">{{ peakLabel }}　{{ formatBytes(peak[measure]) }}</span>
                <IconZoomIn v-if="zoomable" />
              </button>
            </template>
            <template v-if="selected">
              <div class="cursor" :style="{ left: cursor + 'px' }"></div>
              <div class="band" v-if="anchor >= 0" :style="{ left: Math.min(cursor, startX) - slotWidth / 2 + 'px', width: Math.abs(cursor - startX) + slotWidth + 'px' }"></div>
              <div role="tooltip" id="trendTooltip" aria-live="polite" :style="{ left: Math.max(0, Math.min(width - 206, cursor + (cursor + 218 > width ? -218 : 12))) + 'px' }">
                <time>{{ bucketLabel(selected, metrics.utc) }}</time>
                <template v-if="plottable(selected)">
                  <div v-for="k in (measure === 'total' ? keys : [measure])" class="row spread" :key="k">
                    {{ series[k] }}<strong>{{ formatBytes(selected[k]) }}</strong>
                  </div>
                  <div v-if="metrics[measure]" class="row spread">占所选{{ series[measure] }}<strong>{{ formatPercent(selected[measure], metrics[measure]) }}</strong></div>
                  <div v-if="selected.coverage === 'observed' && !selected.archived && !selected.inProgress" class="row spread">
                    平均速率<strong>{{ formatBytes(selected[measure] * 1000 / (selected.endExclusive - selected.timestamp)) }}/s</strong>
                  </div>
                </template>
                <div v-if="note">{{ note }}</div>
              </div>
            </template>
          </template>
        </div>
        <div v-if="!empty" class="trend-footer row">
          <div class="legend row" role="group" aria-label="图例">
            <button class="plain" :aria-pressed="!focus" @click="toggle(null)">全部</button>
            <button v-for="k in (stacked ? keys.slice(1) : keys)" :key="k" :data-series="k" :aria-pressed="focus === k"
              :title="focus === k ? '显示全部' : '只看' + series[k]" class="plain" @click="toggle(k)">{{ series[k] }}</button>
          </div>
          <span v-if="metrics.hasInProgress" class="muted ongoing-note">末段进行中</span>
          <span v-if="!pinned && zoomable" class="muted chart-hint">{{ !stacked && !focus ? '点击曲线单独查看' : '拖动选择时段' }}</span>
          <div v-if="pinned && selected" class="trend-actions row">
            <template v-if="zoomable && plottable(selected)">
              <button class="link" @click="zoom(selected)">查看该时段</button>
              <button v-if="selected.endExclusive - selected.timestamp < 3600000 && filters.endExclusive - filters.start > 900000"
                class="link" @click="zoom(selected, true)"><IconZoomIn />放大附近</button>
            </template>
            <button class="plain" aria-label="取消选中" @click="reset"><IconX /></button>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>
