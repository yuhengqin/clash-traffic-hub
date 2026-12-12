<script setup lang="ts">
import { computed } from "vue"
import { IconArrowDownLeft, IconArrowUpRight } from "@tabler/icons-vue"
import {
  state, metrics, expandToFullUTCDays, setFocus, setMode, zoomToWindow, canUseLocalControls, openSettings,
} from "../core/store.ts"
import { changeWithUndo } from "../core/navigation.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"
import Plan from "./Plan.vue"
import Trend from "./Trend.vue"

defineProps<{ dark: boolean }>()
const { filters, runtime, analysis, data, settings } = state
const sampling = computed(() => {
  if (!canUseLocalControls() || runtime.catalogError) return ""
  switch (runtime.samplingStatus) {
    case "unconfigured": return runtime.hubMode ? "" : "尚未连接 Mihomo，仅显示已有记录。"
    case "denied": return "Mihomo 拒绝访问，本次未采集流量。请检查控制器密钥和访问权限。"
    case "failed": return "最近一次采集失败，将自动重试。请检查 Mihomo 是否运行、控制器地址是否正确。"
    case "waiting": return "已保存控制器地址，正在等待首次采样。"
    case "baseline": return "已连接 Mihomo，下次采样开始统计新增流量。"
    default: return ""
  }
})
const waiting = computed(() => runtime.samplingStatus === "waiting" || runtime.samplingStatus === "baseline")
const showGaps = computed(() => metrics.value.partial && !(runtime.usage?.coverage === "partial" &&
  runtime.usage.start === filters.start && runtime.usage.end === filters.endExclusive && !analysis.focus && filters.device === "all"))
const detailArchive = computed(() => filters.mode === "detail" && metrics.value.noDetails)
const unavailable = computed(() => metrics.value.unavailable)
const count = computed(() => {
  const region = analysis.focus ? "secondary" : "ranking"
  if (runtime.pending.has(region) || (runtime.errors[region] && !runtime.lastUpdated) ||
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
const fullDays = computed(() => expandToFullUTCDays(filters.start, filters.endExclusive))
</script>
<template>
  <div v-if="sampling" class="notice arrive" :class="{ warning: !waiting }" role="status">
    <span>{{ sampling }}</span>
    <button v-if="!waiting" class="link" @click="openSettings(!settings.mihomo?.url)">{{ settings.mihomo?.url ? "检查设置" : "连接 Mihomo" }}</button>
  </div>
  <Plan v-if="runtime.cycles" />
  <section class="kpis" aria-label="流量概览" :aria-busy="runtime.pending.size > 0">
    <div v-for="kpi in kpis" :key="kpi.key" :class="kpi.key">
      <span v-if="kpi.key === 'total'">总流量</span>
      <span v-if="kpi.key === 'upload'"><IconArrowUpRight />上传</span>
      <span v-if="kpi.key === 'download'"><IconArrowDownLeft />下载</span>
      <div class="row">
        <strong :key="kpi.amount + kpi.unit" :id="kpi.key + 'Value'" class="value" :class="{ placeholder: runtime.pending.has('trend') }">{{ kpi.amount }} <small>{{ kpi.unit }}</small></strong>
        <span v-if="kpi.percent" class="muted">{{ kpi.percent }}</span>
      </div>
      <p v-if="kpi.key === 'total' && metrics.focusShare" class="muted">{{ metrics.focusShare }}</p>
    </div>
    <div class="count" :title="metrics.countCard.note">
      <span>{{ metrics.countCard.label }}</span>
      <strong id="countValue" class="value" :key="count" :class="{ placeholder: runtime.pending.has(analysis.focus ? 'secondary' : 'ranking') }">{{ count.split(" / ")[0] }} <small v-if="count.includes(' / ')">/ {{ count.split(" / ")[1] }} 台</small></strong>
    </div>
  </section>
  <div v-if="metrics.inexact || metrics.expired || metrics.archivedBytes || detailArchive || showGaps" class="notice warning" role="status">
    <span>
      <template v-if="metrics.expired">有时段已超出保留期。</template>
      <template v-if="metrics.inexact">边界处的历史汇总无法精确拆分，已排除对应时段。</template>
      <template v-if="metrics.archivedBytes">{{ formatBytes(metrics.archivedBytes) }} 已计入合计，无法按图表刻度拆分。</template>
      <template v-if="detailArchive">部分连接明细已过期，仍可查看排行和关联分布。</template>
      <template v-if="showGaps && !metrics.expired">{{ unavailable ? '所选时段暂无可用采样。' : '仅统计已采样时段。' }}</template>
    </span>
    <button v-if="metrics.inexact" class="link" @click="zoomToWindow(fullDays.start, fullDays.endExclusive)">按完整 UTC 日查看</button>
    <button v-if="detailArchive" class="link" @click="setMode('summary')">切换到汇总</button>
  </div>
  <div v-if="missed && !detailArchive && !metrics.inexact" class="notice" role="status">
    所选时段没有当前聚焦项的记录。
    <button class="link" @click="changeWithUndo(() => setFocus(null), '已清除聚焦，恢复当前排行。')">清除聚焦</button>
  </div>
  <Trend :dark />
</template>
