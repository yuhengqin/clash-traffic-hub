<script setup lang="ts">
import { computed } from "vue"
import { IconArrowDownLeft, IconArrowUpRight } from "@tabler/icons-vue"
import { isPartialArchiveError } from "../core/api.ts"
import {
  state, metrics, expandToFullUTCDays, isMultiDeviceMode, setFocus, setMode, useArchiveSummary, zoomToWindow,
} from "../core/store.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"
import Trend from "./Trend.vue"
import Filters from "./Filters.vue"

defineProps<{ dark: boolean }>()
const { filters, runtime, analysis, data } = state
const partial = computed(() => Object.values(runtime.errors).some(isPartialArchiveError))
const detailArchive = computed(() => filters.mode === "detail" && metrics.value.hasArchived)
const unavailable = computed(() => !metrics.value.plotPoints.length || (detailArchive.value && metrics.value.archivedOnly))
const count = computed(() => {
  if (runtime.errors[analysis.focus ? "secondary" : "ranking"] ||
    (unavailable.value && !data.ranking.length)) return "—"
  return String(metrics.value.countCard.value)
})
const missed = computed(() => analysis.focus && !runtime.loading && !runtime.errors.ranking &&
  !data.ranking.some(row => row.label === analysis.focus))
const kpis = computed(() => (["total", "upload", "download"] as const).map(key => {
  const value = metrics.value[key]
  const [amount, unit] = unavailable.value ? ["—"] : formatBytes(value).split(" ")
  return { key, amount, unit, percent: key !== "total" && !unavailable.value && metrics.value.total
    ? formatPercent(value, metrics.value.total) : "" }
}))
function fullDays() {
  const { start, endExclusive } = expandToFullUTCDays(filters.start, filters.endExclusive)
  zoomToWindow(start, endExclusive)
}
</script>
<template>
  <Filters />
  <section class="kpis" aria-label="流量概览">
    <div v-for="kpi in kpis" :key="kpi.key" :class="kpi.key">
      <span v-if="kpi.key === 'total'">总流量</span>
      <span v-if="kpi.key === 'upload'"><IconArrowUpRight />上传</span>
      <span v-if="kpi.key === 'download'"><IconArrowDownLeft />下载</span>
      <div class="row">
        <strong :id="kpi.key + 'Value'">{{ kpi.amount }} <small>{{ kpi.unit }}</small></strong>
        <span v-if="kpi.percent" class="muted">{{ kpi.percent }}</span>
      </div>
      <p v-if="kpi.key === 'total' && metrics.focusShare" class="muted">{{ metrics.focusShare }}</p>
    </div>
    <div class="count" :title="metrics.countCard.note">
      <span>{{ metrics.countCard.label }}</span>
      <strong id="countValue">{{ count.split(" / ")[0] }} <small v-if="count.includes(' / ')">/ {{ count.split(" / ")[1] }} 台</small></strong>
    </div>
  </section>
  <div v-if="partial" class="notice warning" role="status">
    部分早期记录只保留了整日汇总，无法精确拆分。
    <button class="link" @click="fullDays">扩大至完整 UTC 日期</button>
  </div>
  <div v-else-if="detailArchive" class="notice warning" role="status">
    <span>{{ metrics.archivedOnly ? "所选时段的明细已过期，无法在细节模式统计用量。" : "部分早期明细已过期，当前总量可能不完整。" }}</span>
    <button v-if="analysis.dimension !== 'process'" class="link" @click="setMode('summary')">切换到汇总</button>
    <template v-else>
      <span>汇总将移除应用条件。{{ isMultiDeviceMode() && filters.device !== 'all' ? '设备汇总将切回全部设备。' : '' }}</span>
      <button class="link" @click="useArchiveSummary('host')">改用主机汇总</button>
      <button v-if="isMultiDeviceMode()" class="link" @click="useArchiveSummary('device')">改用设备汇总</button>
    </template>
  </div>
  <div v-else-if="metrics.archivedBytes" class="notice warning" role="status">
    另有 {{ formatBytes(metrics.archivedBytes) }} 仅保留日汇总，已计入合计，未绘入走势。
  </div>
  <div v-if="missed && !detailArchive && !partial" class="notice" role="status">
    所选时段没有当前聚焦项的记录。
    <button class="link" @click="setFocus(null)">清除聚焦</button>
  </div>
  <Trend :dark />
</template>
