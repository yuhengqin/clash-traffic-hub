<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, reactive, ref, shallowRef, watch } from "vue"
import { IconZoomIn } from "@tabler/icons-vue"
import { init, use, graphic, type ECharts } from "echarts/core"
import { LineChart, type LineSeriesOption } from "echarts/charts"
import { GridComponent } from "echarts/components"
import { SVGRenderer } from "echarts/renderers"
import type { Bounds, PlotPoint, Series } from "../core/models.ts"
import { computeTrend, setInteractiveRegion, setRange, state, zoomToWindow } from "../core/store.ts"
import { around, intervals, plottable, tick, verticalScale } from "../core/trend.ts"
import { formatBytes, formatDateTime } from "../core/utils.ts"

use([LineChart, GridComponent, SVGRenderer])
const props = defineProps<{ dark: boolean }>()
const { runtime, filters, data } = state
const chartElement = ref<HTMLDivElement>()
const box = ref<HTMLDivElement>()
const series = { total: "总量", upload: "上传", download: "下载" }
const visible = reactive<Record<Series, boolean>>({ total: true, upload: true, download: true })
const keys = Object.keys(series) as Series[]
const enabled = computed(() => keys.filter(key => visible[key]))
const metrics = computed(() => computeTrend())
function axisTick(at: number, bucket: number) {
  return metrics.value.utc ? new Date(at).toISOString().slice(5, 10) : tick(at, bucket)
}
const points = computed(() => metrics.value.plotPoints.filter(p => !p.future))
const peak = computed(() => metrics.value.peakPoint)
const active = ref(-1)
const anchor = ref(-1)
const selected = computed(() => points.value[active.value])
const cursor = ref(0), startX = ref(0), width = ref(0)
const future = computed(() => !!data.trend.length && !points.value.length)
const zoomable = computed(() => filters.endExclusive - filters.start > 60000)
const marker = shallowRef<{ left: number; top: number }>()
let chart: ECharts
let resize: ResizeObserver
let keyboard = false
let inspected: Bounds | undefined
let touched: number | null = null
let press: { id: number; index: number; x: number; y: number; mouse: boolean } | null = null

const note = computed(() => {
  if (selected.value?.coverage === "expired") return "已超出保留期"
  if (selected.value?.coverage === "unobserved") return "未采集"
  if (selected.value?.archivedOnly) return "汇总精度不足，无法拆分"
  if (selected.value?.coverage === "partial") return "仅统计已采样时段"
  if (selected.value?.archived) return "仅显示可定位的流量"
  return selected.value?.inProgress ? "进行中" : ""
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

function toggle(key: Series) {
  if (visible[key] && enabled.value.length === 1) return
  visible[key] = !visible[key]
}

function updateCursor() {
  if (active.value < 0 || empty.value) return
  cursor.value = chart.convertToPixel({ xAxisIndex: 0 }, active.value) as number
  startX.value = anchor.value < 0 ? cursor.value : chart.convertToPixel({ xAxisIndex: 0 }, anchor.value) as number
}

const tickStep = computed(() => {
  const minimum = points.value.length * (metrics.value.bucketMs === 3600000 ? 110 : 70) / width.value
  return [1, 2, 3, 4, 6, 8, 12, 18, 24, 36, 48, 72, 96, 120, 180, 365].find(n => n >= minimum)
    ?? Math.ceil(minimum)
})

function positionOverlay() {
  if (empty.value) return
  if (peak.value?.total && visible.total) {
    const [x, y] = chart.convertToPixel({ seriesIndex: 0 }, [points.value.indexOf(peak.value), peak.value.total]) as number[]
    marker.value = { left: x, top: y }
  }
  updateCursor()
}

// ECharts 负责坐标和折线，操作始终映射回原始时间桶，放大后由整个看板重新查询。
function draw() {
  if (!chart || !chartElement.value?.clientWidth) return
  width.value = chartElement.value.clientWidth
  const narrow = width.value < 560
  marker.value = undefined
  if (empty.value) {
    chart.clear()
    return
  }
  const styles = getComputedStyle(chartElement.value)
  const color = (key: string) => styles.getPropertyValue("--" + key).trim()
  const rows = points.value
  const bucket = metrics.value.bucketMs
  const font = { color: color("muted"), fontFamily: "system-ui", fontSize: narrow ? 10 : 11, hideOverlap: true }
  let maximum = 0
  const isolated = rows.some((p, i) => plottable(p) && !plottable(rows[i - 1]) && !plottable(rows[i + 1]))
  const lines: LineSeriesOption[] = enabled.value.map(key => ({
    type: "line", name: key, silent: true, animation: false,
    data: rows.map((p, i) => {
      if (!plottable(p)) return null
      maximum = Math.max(maximum, p[key])
      // 单个有效桶被归档缺口隔开时也要画出点。
      if (!plottable(rows[i - 1]) && !plottable(rows[i + 1])) return { value: p[key], symbolSize: 6 }
      return p[key]
    }),
    showSymbol: isolated,
    showAllSymbol: true, symbol: "circle", symbolSize: 0, connectNulls: false,
    lineStyle: { color: color(key), width: key === "total" ? 2 : 1.45 },
    itemStyle: { color: color(key) }, z: key === "total" ? 4 : 3,
    areaStyle: key === "total" ? { color: new graphic.LinearGradient(0, 0, 0, 1,
      [{ offset: 0, color: color(key) + "49" }, { offset: 1, color: color(key) + "08" }]) } : undefined,
  }))
  const { interval, max, formatter } = verticalScale(maximum)
  const left = narrow ? 56 : 65
  chart.setOption({
    animation: false,
    grid: { left, top: 33, right: 18, bottom: 27, outerBoundsMode: "none" },
    xAxis: {
      type: "category", data: rows.map(p => String(p.timestamp)), boundaryGap: false,
      axisLine: { show: false }, axisTick: { show: false },
      axisLabel: { ...font, interval: tickStep.value - 1,
        formatter: (ts: string) => axisTick(+ts, bucket) },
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
  touched = press = null
  inspected = undefined
  keyboard = false
  setInteractiveRegion("trend", false)
}
function nearest(event: PointerEvent) {
  const offset = event.clientX - chartElement.value!.getBoundingClientRect().left
  const index = chart.convertFromPixel({ xAxisIndex: 0 }, offset) as number
  return Math.max(0, Math.min(points.value.length - 1, Math.round(index)))
}
function zoom(point?: PlotPoint) {
  if (!point || !plottable(point) || !zoomable.value) return
  const { start, endExclusive } = around(point, inspected ?? filters)
  reset()
  zoomToWindow(start, endExclusive)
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
  if (press.mouse) {
    box.value!.setPointerCapture(event.pointerId)
    active.value = index
  }
}
function move(event: PointerEvent) {
  if (!mouse(event) || empty.value || (press && event.pointerId !== press.id)) return
  inspect()
  keyboard = false
  active.value = nearest(event)
  if (press && Math.abs(event.clientX - press.x) >= 4) anchor.value = press.index
}
function up(event: PointerEvent) {
  if (press?.id !== event.pointerId) return
  const down = press
  press = null
  active.value = nearest(event)
  if (down.mouse && Math.abs(event.clientX - down.x) >= 4) {
    anchor.value = down.index
    select()
  } else if (down.mouse && visible.total && selected.value === peak.value && peak.value.total) {
    zoom(peak.value)
  } else if (!down.mouse && Math.hypot(event.clientX - down.x, event.clientY - down.y) <= 10) {
    if (touched === selected.value?.timestamp) return reset()
    touched = selected.value?.timestamp ?? null
  } else reset()
}
function keydown(event: KeyboardEvent) {
  if (empty.value || !["ArrowLeft", "ArrowRight", "Enter", "Escape"].includes(event.key)) return
  event.preventDefault()
  if (event.key === "Escape") return reset()
  keyboard = true
  inspect()
  if (active.value < 0) active.value = peak.value ? points.value.indexOf(peak.value) : 0
  if (event.key === "Enter") return anchor.value >= 0 ? select() : zoom(selected.value)
  anchor.value = event.shiftKey ? (anchor.value >= 0 ? anchor.value : active.value) : -1
  active.value = Math.min(points.value.length - 1, Math.max(0, active.value + (event.key === "ArrowLeft" ? -1 : 1)))
}
function outside(event: PointerEvent) {
  if (touched != null && !(event.target as Element).closest("#trendPanel")) reset()
}
function escape(event: KeyboardEvent) {
  if (event.key === "Escape" && active.value >= 0) reset()
}

watch([active, anchor], updateCursor)
watch(() => runtime.revision, reset)
watch([points, enabled, () => props.dark, empty], () => {
  if (touched != null) active.value = points.value.findIndex(p => p.timestamp === touched)
  draw()
}, { flush: "post" })
onMounted(() => {
  chart = init(chartElement.value!, undefined, { renderer: "svg" })
  resize = new ResizeObserver(() => {
    const el = chartElement.value!
    if (!el.clientWidth || (chart.getWidth() === el.clientWidth && chart.getHeight() === el.clientHeight)) return
    const step = tickStep.value, narrow = width.value < 560
    width.value = el.clientWidth
    chart.resize()
    // resize 已更新坐标。仅在刻度密度或窄屏边界变化时重建图表选项。
    if (step !== tickStep.value || narrow !== (width.value < 560)) draw()
    else positionOverlay()
  })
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
  <section id="trendPanel" aria-label="流量趋势">
    <div class="trend-heading row">
      <h2>流量趋势</h2>
      <span class="muted">每 {{ intervals[metrics.bucketMs] }}{{ metrics.utc ? " · UTC" : "" }}</span>
      <span class="muted average" v-if="metrics.averageBytesPerBucket !== null">均值 {{ formatBytes(metrics.averageBytesPerBucket) }}</span>
      <span v-if="metrics.hasInProgress" class="muted current">当前时段未结束</span>
      <span v-if="!empty && zoomable" class="muted chart-hint">拖动选择时段</span>
      <div v-if="!empty || runtime.pending.has('trend')" class="legend row" role="group" aria-label="显示曲线">
        <button v-for="(label, k) in series" :key="k" :data-series="k" :aria-pressed="visible[k]"
          :aria-disabled="visible[k] && enabled.length === 1" :title="visible[k] && enabled.length === 1 ? '至少保留一条曲线' : (visible[k] ? '隐藏' : '显示') + label"
          class="plain" @click="toggle(k)">{{ label }}</button>
      </div>
    </div>
    <div ref="box" id="trendChartWrap" :tabindex="empty ? -1 : 0" role="group" aria-label="流量趋势" aria-describedby="trendHelp"
      :aria-busy="runtime.pending.has('trend')"
      @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="reset"
      @pointerleave="!press && !keyboard && mouse($event) && reset()"
      @blur="keyboard && reset()" @keydown="keydown">
      <div id="trendChart" ref="chartElement" aria-hidden="true" :class="{ plotted: !empty }"></div>
      <p class="sr-only" id="trendHelp">左右方向键选择时间点，按住 Shift 扩展选区，回车放大，Esc 取消。可拖动选择时段，或轻触查看。</p>
      <div v-if="empty" class="chart-empty muted" :class="{ pending: runtime.pending.has('trend') }" role="status">
        {{ empty }}<button v-if="future" class="link" @click="setRange('today')">回到今天</button>
      </div>
      <template v-else>
        <button v-if="marker && peak && zoomable" class="peak plain" title="放大至峰值时段" aria-label="放大至峰值时段"
          :style="{ left: marker.left + 'px', top: marker.top + 'px' }" @pointerdown.stop @click.stop="zoom(peak)" @keydown.stop>
        </button>
        <span v-if="marker && peak" class="peak-text" :style="{ left: Math.max(66, Math.min(marker.left, width - 66)) + 'px', top: marker.top + 'px' }">
          {{ axisTick(peak.timestamp, metrics.bucketMs) }}　{{ formatBytes(peak.total) }}
        </span>
        <template v-if="selected">
          <div class="cursor" :style="{ transform: 'translateX(' + cursor + 'px)' }"></div>
          <div class="band" v-if="anchor >= 0" :style="{ transform: 'translateX(' + Math.min(cursor, startX) + 'px) scaleX(' + Math.max(2, Math.abs(cursor - startX)) + ')' }"></div>
          <div role="tooltip" id="trendTooltip" aria-live="polite" :style="{ transform: 'translateX(' + Math.max(0, Math.min(width - 174, cursor + (cursor + 186 > width ? -186 : 12))) + 'px)' }">
            <time>{{ metrics.utc ? new Date(selected.timestamp).toISOString().slice(0, 16).replace("T", " ") + " UTC" : formatDateTime(selected.timestamp) }}</time>
            <template v-if="plottable(selected)">
              <div v-for="(label, k) in series" class="row spread" :key="k">{{ label }}<strong>{{ formatBytes(selected[k]) }}</strong></div>
            </template>
            <div v-if="note">{{ note }}</div>
          </div>
        </template>
      </template>
    </div>
    <div class="touch-actions row" v-if="!empty">
      <button v-if="zoomable && peak?.total" class="link" @click="zoom(peak)"><IconZoomIn />放大至峰值时段</button>
      <button v-if="selected && zoomable && plottable(selected)" class="link arrive" @click="zoom(selected)">放大该时段</button>
      <span v-else-if="selected" class="muted">再次轻触可收起</span>
      <span v-else class="muted">轻触曲线查看数值</span>
    </div>
  </section>
</template>
