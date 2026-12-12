<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, reactive, ref, shallowRef, watch } from "vue"
import { IconZoomIn } from "@tabler/icons-vue"
import { init, use, graphic, type ECharts } from "echarts/core"
import { LineChart, type LineSeriesOption } from "echarts/charts"
import { GridComponent } from "echarts/components"
import { SVGRenderer } from "echarts/renderers"
import type { PlotPoint, Series } from "../core/models.ts"
import { computeDerivedMetrics, setInteractiveRegion, state, zoomToWindow } from "../core/store.ts"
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
const touch = matchMedia("(max-width: 767px), (pointer: coarse)")
const metrics = computed(() => computeDerivedMetrics())
const points = computed(() => metrics.value.plotPoints.filter(p => !p.future))
const peak = computed(() => metrics.value.peakPoint)
const active = ref(-1)
const anchor = ref(-1)
const selected = computed(() => points.value[active.value])
const cursor = ref(0), startX = ref(0), width = ref(0)
const marker = shallowRef<{ left: number; top: number }>()
let chart: ECharts
let resize: ResizeObserver
let keyboard = false
let touched: number | null = null
let press: { id: number; index: number; x: number; y: number; mouse: boolean } | null = null

const note = computed(() => {
  if (selected.value?.archivedOnly) return filters.mode === "detail" ? "明细已过期" : "仅保留日汇总，无法拆分"
  if (selected.value?.archived) return "仅显示可定位的流量"
  return selected.value?.inProgress ? "进行中" : ""
})
const empty = computed(() => {
  if (!data.trend.length && runtime.loading) return "正在读取趋势…"
  if (!data.trend.length && runtime.errors.trend) return "趋势读取失败，请刷新重试"
  if (metrics.value.archivedOnly) return "该时段没有可精确绘制的流量"
  if (!metrics.value.total && !data.ranking.length && !runtime.errors.ranking) {
    return "所选时间范围内没有可用记录。可能当时无流量、尚未开始采集，或历史数据已超过保留期限。"
  }
  if (!points.value.length) return "该时段尚未开始"
  return ""
})

function toggle(key: Series) {
  if (visible[key] && enabled.value.length === 1) return
  visible[key] = !visible[key]
}

function updateCursor() {
  if (active.value < 0) return
  cursor.value = chart.convertToPixel({ xAxisIndex: 0 }, active.value) as number
  startX.value = anchor.value < 0 ? cursor.value : chart.convertToPixel({ xAxisIndex: 0 }, anchor.value) as number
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
  const minimumStep = rows.length * (bucket === 3600000 ? 110 : 70) / width.value
  const spacing = [1, 2, 3, 4, 6, 8, 12, 18, 24, 36, 48, 72, 96, 120, 180, 365].find(n => n >= minimumStep)
  const font = { color: color("muted"), fontFamily: "system-ui", fontSize: narrow ? 10 : 11, hideOverlap: true }
  let maximum = 0
  const lines: LineSeriesOption[] = enabled.value.map(key => ({
    type: "line", name: key, silent: true, animation: false,
    data: rows.map((p, i) => {
      if (!plottable(p)) return null
      maximum = Math.max(maximum, p[key])
      // 单个有效桶被归档缺口隔开时也要画出点。
      if (!plottable(rows[i - 1]) && !plottable(rows[i + 1])) return { value: p[key], symbolSize: 6 }
      return p[key]
    }),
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
      axisLabel: { ...font, interval: (spacing ?? Math.ceil(minimumStep)) - 1,
        formatter: (ts: string) => tick(+ts, bucket) },
    },
    yAxis: {
      type: "value", min: 0, max, interval,
      axisLabel: { ...font, formatter },
      splitLine: { lineStyle: { type: "dashed", color: color("line") } },
    },
    series: lines,
  }, { notMerge: true })
  if (peak.value?.total && visible.total) {
    const [x, y] = chart.convertToPixel({ seriesIndex: 0 }, [rows.indexOf(peak.value), peak.value.total]) as number[]
    marker.value = { left: x, top: y }
  }
  updateCursor()
}

function reset() {
  active.value = anchor.value = -1
  touched = press = null
  keyboard = false
  setInteractiveRegion("trend", false)
}
function nearest(event: PointerEvent) {
  const offset = event.clientX - chartElement.value!.getBoundingClientRect().left
  const index = chart.convertFromPixel({ xAxisIndex: 0 }, offset) as number
  return Math.max(0, Math.min(points.value.length - 1, Math.round(index)))
}
function zoom(point?: PlotPoint) {
  if (!point || !plottable(point)) return
  const { start, endExclusive } = around(point, filters)
  reset()
  zoomToWindow(start, endExclusive)
}
function select() {
  const first = points.value[Math.min(active.value, anchor.value)]
  const last = points.value[Math.max(active.value, anchor.value)]
  if (!first || !last) return reset()
  reset()
  zoomToWindow(first.timestamp, last.endExclusive)
}
function mouse(event: PointerEvent) {
  return event.pointerType === "mouse" && !touch.matches
}
function down(event: PointerEvent) {
  if (!event.isPrimary || event.button !== 0 || empty.value) return
  keyboard = false
  const index = nearest(event)
  press = { id: event.pointerId, x: event.clientX, y: event.clientY, index, mouse: mouse(event) }
  anchor.value = -1
  setInteractiveRegion("trend", true)
  if (press.mouse) {
    box.value!.setPointerCapture(event.pointerId)
    active.value = index
  }
}
function move(event: PointerEvent) {
  if (!mouse(event) || empty.value || (press && event.pointerId !== press.id)) return
  setInteractiveRegion("trend", true)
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
    touched = selected.value?.timestamp ?? null
    setInteractiveRegion("trend", false)
  } else reset()
}
function keydown(event: KeyboardEvent) {
  if (empty.value || !["ArrowLeft", "ArrowRight", "Enter", "Escape"].includes(event.key)) return
  event.preventDefault()
  if (event.key === "Escape") return reset()
  keyboard = true
  setInteractiveRegion("trend", true)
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
  resize = new ResizeObserver(() => { chart.resize(); draw() })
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
      <span class="muted">每 {{ intervals[metrics.bucketMs] }}</span>
      <span class="muted average" v-if="metrics.averageBytesPerBucket !== null">均值 {{ formatBytes(metrics.averageBytesPerBucket) }}</span>
      <span v-if="metrics.hasInProgress" class="muted current">当前时段未结束</span>
      <div class="legend row" role="group" aria-label="显示曲线">
        <button v-for="(label, k) in series" :key="k" :data-series="k" :aria-pressed="visible[k]"
          :aria-disabled="visible[k] && enabled.length === 1" class="plain" @click="toggle(k)">{{ label }}</button>
      </div>
    </div>
    <div ref="box" id="trendChartWrap" tabindex="0" role="group" aria-label="流量趋势" aria-describedby="trendHelp"
      @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="reset"
      @pointerleave="!press && !keyboard && mouse($event) && reset()"
      @blur="keyboard && reset()" @keydown="keydown">
      <div id="trendChart" ref="chartElement" aria-hidden="true"></div>
      <p class="sr-only" id="trendHelp">左右方向键选择时间点，按住 Shift 扩展选区，回车放大，Esc 取消。可拖动选择时段，或轻触查看。</p>
      <p v-if="empty" class="chart-empty muted" role="status">{{ empty }}</p>
      <template v-else>
        <button v-if="marker && peak" class="peak plain" title="放大至峰值时段" aria-label="放大至峰值时段"
          :style="{ left: marker.left + 'px', top: marker.top + 'px' }" @pointerdown.stop @click.stop="zoom(peak)" @keydown.stop>
        </button>
        <span v-if="marker && peak" class="peak-text" :style="{ left: Math.max(66, Math.min(marker.left, width - 66)) + 'px', top: marker.top + 'px' }">
          {{ tick(peak.timestamp, metrics.bucketMs) }}　{{ formatBytes(peak.total) }}
        </span>
        <template v-if="selected">
          <div class="cursor" :style="{ left: cursor + 'px' }"></div>
          <div class="band" v-if="anchor >= 0" :style="{ left: Math.min(cursor, startX) + 'px', width: Math.max(2, Math.abs(cursor - startX)) + 'px' }"></div>
          <div role="tooltip" id="trendTooltip" aria-live="polite" :style="{ left: Math.max(0, Math.min(width - 174, cursor + (cursor + 186 > width ? -186 : 12))) + 'px' }">
            <time>{{ formatDateTime(selected.timestamp) }}</time>
            <template v-if="plottable(selected)">
              <div v-for="(label, k) in series" class="row spread" :key="k">{{ label }}<strong>{{ formatBytes(selected[k]) }}</strong></div>
            </template>
            <div v-if="note">{{ note }}</div>
          </div>
        </template>
      </template>
    </div>
    <div class="touch-actions row" v-if="!empty">
      <button class="link" :disabled="!peak?.total" @click="zoom(peak ?? undefined)"><IconZoomIn />放大至峰值时段</button>
      <button v-if="selected" class="link" :disabled="!plottable(selected)" @click="zoom(selected)">放大该时段</button>
      <span v-else class="muted">轻触曲线查看数值</span>
    </div>
  </section>
</template>
