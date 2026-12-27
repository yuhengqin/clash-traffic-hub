<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue"
import { NPopover } from "naive-ui"
import { IconArrowDownLeft, IconArrowUpRight, IconArrowsLeftRight, IconChevronDown, IconDevices, IconInfoCircle, IconListNumbers } from "@tabler/icons-vue"
import {
  state, metrics, expandToFullUTCDays, setFocus, setMode, zoomToWindow, canUseLocalControls, openSettings,
  computeTrend, dimensions, groupTrend, visibleDimensions,
} from "../core/store.ts"
import type { Dimension } from "../core/models.ts"
import { issues, showDevices, snapshot } from "../core/diagnostics.ts"
import { byDevice, deviceName, primaryName } from "../core/labels.ts"
import { plottable } from "../core/trend.ts"
import { changeWithUndo, undoView } from "../core/navigation.ts"
import { useLazyView } from "../core/panel.ts"
import { api } from "../core/dashboard.ts"
import { isAbortError } from "../core/api.ts"
import { dashboard } from "../core/pages.ts"
import { formatBytes, formatPercent, formatShortTime, localZone } from "../core/utils.ts"
import Plan from "./Plan.vue"
import Trend from "./Trend.vue"
import UndoNotice from "./UndoNotice.vue"

defineProps<{ dark: boolean }>()
const { filters, runtime, analysis, data, settings } = state
const trend = ref<InstanceType<typeof Trend>>()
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
const gapInfo = ref(false)
watch(() => runtime.revision, () => { gapInfo.value = false })
const Meter = useLazyView(() => import("../features/Meter.vue"))
const meterButton = ref<HTMLButtonElement>()
const expanded = ref(false)
const meterIssue = ref("")
watch([() => filters.device, () => filters.start, () => filters.endExclusive], () => { meterIssue.value = "" })
const warning = computed(() => meterIssue.value || (metrics.value.expired ? "有时段已过保留期"
  : metrics.value.partial ? "趋势采样不完整" : ""))
function closeInfo() {
  gapInfo.value = false
  document.getElementById("gapButton")?.focus({ preventScroll: true })
}
async function openMeter() {
  gapInfo.value = false
  expanded.value = true
  await nextTick()
  meterButton.value?.focus({ preventScroll: true })
  meterButton.value?.scrollIntoView({ block: "start" })
}
const observedWindow = computed(() => {
  const past = metrics.value.plotPoints.filter(p => !p.future)
  const shown = past.filter(plottable)
  const first = shown[0], last = shown.at(-1)
  if (!first || !last || (first === past[0] && last === past.at(-1))) return null
  return { start: first.timestamp, endExclusive: last.endExclusive }
})
function zoomObserved() {
  closeInfo()
  const range = observedWindow.value
  if (range) zoomToWindow(range.start, range.endExclusive)
}
const group = computed(() => analysis.focus ? undefined : analysis.groupBy)
const groupTitle = computed(() => {
  if (!group.value) return
  const name = dimensions[group.value]
  if (state.lists.primary.selected?.length) return "已选" + name
  return name + "对比" + (data.groups.some(item => item.other) ? " · 前 5 项及其他" : "")
})
const series = computed(() => {
  if (!group.value) return
  const now = Date.now()
  return data.groups.map(g => ({
    ...g, name: g.other ? "其他" : primaryName(g.label),
    points: computeTrend(state, now, g.points).plotPoints,
  }))
})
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
const yesterday = ref("")
watch([() => dashboard.value && analysis.overview && !analysis.focus && filters.range === "today",
  () => filters.device, () => Math.floor(runtime.lastUpdated / 60000)],
async ([show, , minute], _, cleanup) => {
  yesterday.value = ""
  if (!show || !minute) return
  cleanup(() => api.abort("yesterday"))
  try {
    const v = await api.read<{ reason: string; until: number; yesterday: number; today: number }>("yesterday", "traffic/yesterday", { zone: localZone })
    const delta = v.today - v.yesterday
    yesterday.value = v.reason ? "昨日同期暂不比较 · " + v.reason : "截至 " + formatShortTime(v.until) + "，较昨日同期" +
      (!delta ? "持平" : (delta > 0 ? "多 " : "少 ") + formatBytes(Math.abs(delta)))
  } catch (e) {
    if (!isAbortError(e)) yesterday.value = "昨日同期读取失败"
  }
}, { immediate: true })
const fullDays = computed(() => expandToFullUTCDays(filters.start, filters.endExclusive))
</script>
<template>
  <div v-if="sampling" class="notice arrive" :class="{ warning: !waiting }" role="status">
    <span>{{ sampling }}</span>
    <button v-if="!waiting" class="link" @click="openSettings(!settings.mihomo?.url)">{{ settings.mihomo?.url ? "检查设置" : "连接 Mihomo" }}</button>
  </div>
  <div v-if="snapshot?.addressChanged || snapshot?.deliveryFailed || issues.some(v => !v.d.isLocal)" class="notice warning" role="status">
    <span v-if="snapshot?.deliveryFailed">上报失败，记录已留在本机，将自动重试。请核对中心地址与网络。</span>
    <span v-else-if="snapshot?.addressChanged">中心配置的局域网地址不在本机网卡上，请核对上报地址。</span>
    <span v-else>{{ issues.filter(v => !v.d.isLocal).map(v => deviceName(v.d.deviceId)).join("、") }} 在线，但最近采集失败。请在对应设备检查 Mihomo。</span>
    <button class="link" @click="showDevices">查看设备状态</button>
  </div>
  <Plan v-if="runtime.cycles && analysis.overview" />
  <section class="kpis" aria-label="流量概览" :aria-busy="runtime.pending.size > 0">
    <div v-for="kpi in kpis" :key="kpi.key" :class="kpi.key">
      <span v-if="kpi.key === 'total'"><IconArrowsLeftRight aria-hidden="true" />总流量
        <NPopover v-if="metrics.partial && !unavailable" trigger="click" placement="bottom-start" v-model:show="gapInfo"
          :to="false" :show-arrow="false">
          <template #trigger>
            <button id="gapButton" class="plain gap-info" :aria-expanded="gapInfo" @keydown.esc="closeInfo">
              采样不完整<IconInfoCircle />
            </button>
          </template>
          <div class="policy-body" @keydown.esc="closeInfo">
            <p>部分时段缺少采样，实际流量可能更高。设备当前在线也可能缺少历史记录。</p>
            <p>图中灰色表示没有可绘制的数据，斜纹表示统计不完整。</p>
            <div class="row spread">
              <button v-if="observedWindow" class="link" @click="zoomObserved">查看有数据的时段</button>
              <button class="link" aria-controls="meterContent" @click="openMeter">查看流量对账</button>
            </div>
          </div>
        </NPopover>
      </span>
      <span v-if="kpi.key === 'upload'"><IconArrowUpRight />上传</span>
      <span v-if="kpi.key === 'download'"><IconArrowDownLeft />下载</span>
      <div class="row">
        <strong :key="kpi.amount + kpi.unit" :id="kpi.key + 'Value'" class="value" :class="{ placeholder: runtime.pending.has('trend') }">{{ kpi.amount }} <small>{{ kpi.unit }}</small></strong>
        <span v-if="kpi.percent" class="muted">{{ kpi.percent }}</span>
      </div>
      <p v-if="kpi.key === 'total' && metrics.focusShare" class="muted">{{ metrics.focusShare }}</p>
    </div>
    <div class="count" :title="metrics.countCard.note">
      <span>
        <component :is="(analysis.focus ? byDevice : analysis.dimension === 'device') ? IconDevices : IconListNumbers" aria-hidden="true" />
        {{ metrics.countCard.label }}
      </span>
      <strong id="countValue" class="value" :key="count" :class="{ placeholder: runtime.pending.has(analysis.focus ? 'secondary' : 'ranking') }">{{ count.split(" / ")[0] }} <small v-if="count.includes(' / ')">/ {{ count.split(" / ")[1] }} 台</small></strong>
    </div>
  </section>
  <div v-if="metrics.inexact || metrics.expired || metrics.archivedBytes || detailArchive" class="notice warning" role="status">
    <span>
      <template v-if="metrics.expired">有时段已超出保留期。</template>
      <template v-if="metrics.inexact">边界处的历史汇总无法精确拆分，已排除对应时段。</template>
      <template v-if="metrics.archivedBytes">{{ formatBytes(metrics.archivedBytes) }} 已计入合计，无法按图表刻度拆分。</template>
      <template v-if="detailArchive">{{ runtime.minuteStart < filters.endExclusive ? "部分连接明细已过期" : "这段时间的连接明细已过期" }}，仍可查看排行和关联分布。</template>
    </span>
    <button v-if="metrics.inexact" class="link" @click="zoomToWindow(fullDays.start, fullDays.endExclusive)">按完整 UTC 日查看</button>
    <button v-if="detailArchive && runtime.minuteStart > filters.start && runtime.minuteStart < filters.endExclusive"
      class="link" @click="zoomToWindow(runtime.minuteStart, filters.endExclusive)">只看有明细的时段</button>
    <button v-if="detailArchive" class="link" @click="setMode('summary')">切换到汇总</button>
  </div>
  <div v-if="missed && !detailArchive && !metrics.inexact" class="notice" role="status">
    所选时段没有当前聚焦项的记录。
    <button class="link" @click="changeWithUndo(() => setFocus(null), 'focus')">清除聚焦</button>
  </div>
  <Trend v-if="analysis.overview || analysis.focus || group" ref="trend" :dark :groups="series" :group-title="groupTitle">
    <template #context>
      <span v-if="yesterday" class="muted desktop">{{ yesterday }}</span>
      <button v-if="analysis.overview && observedWindow && !gapInfo" class="desktop link" @click="zoomObserved">略去首尾无采样时段</button>
    </template>
    <template v-if="analysis.overview && !analysis.focus" #group>
      <label class="trend-grain row">
        <select aria-label="趋势分组" :value="group || ''"
          @change="groupTrend((($event.target as HTMLSelectElement).value || undefined) as Dimension | undefined)">
          <option value="">合计</option>
          <option v-for="key in visibleDimensions" :key :value="key">按{{ dimensions[key] }}</option>
        </select><IconChevronDown aria-hidden="true" />
      </label>
    </template>
  </Trend>
  <section id="meterPanel" aria-label="流量对账">
    <button id="meterBtn" ref="meterButton" class="plain" :aria-expanded="expanded" aria-controls="meterContent" @click="expanded = !expanded">
      <IconChevronDown />流量对账<span v-if="warning">{{ warning }}</span>
    </button>
    <div id="meterContent" :hidden="!expanded">
      <Meter v-if="expanded" @issue="meterIssue = $event" />
    </div>
  </section>
  <!-- 原生对话框打开时，撤销按钮也要在可交互的顶层。 -->
  <Teleport :to="trend?.large ?? 'body'">
    <div role="status" aria-live="polite">
      <Transition name="reveal"><UndoNotice v-if="undoView" :notice="undoView" /></Transition>
    </div>
  </Teleport>
</template>
<style scoped>
@media (max-width: 990px) {
  #meterPanel { border-bottom: 1px solid var(--line); }
}
#meterBtn { width: 100%; justify-content: flex-start; padding-inline: 0; font-weight: 580; scroll-margin-top: 10px; }
#meterBtn[aria-expanded=false] svg { transform: rotate(-90deg); }
#meterBtn span { color: var(--warn); font-weight: 450; font-size: 12px; }
</style>
