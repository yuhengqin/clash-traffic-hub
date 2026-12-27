<script setup lang="ts">
import { computed, ref } from "vue"
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime, formatPercent, localZone } from "../core/utils.ts"
import { cycleDate, projection, usageKnown, type Charge } from "../core/subscriptions.ts"

const props = defineProps<{ value: Charge; editable: boolean; previous: boolean }>()
defineEmits<{ edit: [] }>()
const v = computed(() => props.value)
const currentReport = computed(() => v.value.flClash?.status === "current" ? v.value.flClash.report : undefined)
const chart = computed(() => currentReport.value || v.value.manual ? undefined : projection(v.value))
const known = computed(() => usageKnown(v.value))
const used = computed(() => v.value.manual?.usedBytes ?? currentReport.value?.usedBytes ?? (known.value ? v.value.usedBytes : undefined))
const quota = computed(() => currentReport.value?.quotaBytes ?? v.value.quotaBytes)
const estimate = computed(() => v.value.manual ?? (currentReport.value ? v.value.flClash! : v.value))
const profileNotes = {
  unavailable: "未收到对应的 FlClash 报告，请在该设备核对当前订阅。",
  outside: "FlClash 更新时间不在本期，暂不采用这份报告。",
  stale: "FlClash 报告已超过 24 小时，暂不按报告预测。",
  mismatch: "报告额度与套餐设置不同，请核对订阅。",
  expires: "订阅到期日早于本期结束日，暂不按报告预测。",
  inactive: "套餐暂停或没有重置日，暂不按报告预测。",
  current: "",
}
function difference(report: number) {
  const delta = report - v.value.usedBytes
  return !delta ? "报告与设备记录相同" : "报告比设备记录" + (delta > 0 ? "多 " : "少 ") + formatBytes(Math.abs(delta))
}
const dim = ref("device")
const labels = { device: "设备", process: "应用", host: "主机", outbound: "代理" }
</script>
<template>
  <article class="charge">
    <div class="row spread">
      <h3>{{ v.name }} <span v-if="!v.active" class="muted">已暂停</span></h3>
      <button v-if="editable && !previous" :id="'edit-' + v.id" class="link" @click="$emit('edit')">编辑套餐</button>
    </div>
    <p class="muted">{{ v.device ? deviceName(v.device) : "全部设备" }} · {{ cycleDate(v.start, v.zone) }} 起 · {{ v.end ? cycleDate(v.end, v.zone) + (previous ? " 已重置" : " 重置") : "不重置" }} · {{ v.zone }}</p>
    <p class="origin">{{ v.manual ? "手动校准后的本期用量" : currentReport ? "FlClash 订阅报告" : previous ? "上期设备用量" : "本期设备用量" }}</p>
    <div class="bill-line row spread">
      <span><strong>{{ used == null ? "—" : formatBytes(used) }}</strong>{{ quota ? " / " + formatBytes(quota) : " · 额度未知" }}</span>
      <b v-if="used != null && quota" :class="{ danger: used > quota }">{{ formatPercent(used, quota) }}</b>
    </div>
    <progress v-if="used != null && quota" :value="used" :max="quota" :aria-label="v.name + '用量'"></progress>
    <p v-if="used != null && quota && !v.manual?.partial" class="row fine">
      <span :class="{ danger: used > quota }">{{ used > quota ? "超出" : "估算剩余" }} {{ formatBytes(Math.abs(quota - used)) }}</span>
      <span v-if="estimate.dailyBudget != null">每日预算 {{ formatBytes(estimate.dailyBudget) }}</span>
    </p>
    <div v-if="estimate.forecast != null && used != null" class="forecast">
      <p :class="{ danger: quota && estimate.forecast > quota }">
        预计本期用量 <b>{{ formatBytes(estimate.forecast) }}</b>
        <span v-if="quota && used >= quota"> · 已用完</span>
        <span v-else-if="estimate.exhaustion"> · 预计 {{ cycleDate(estimate.exhaustion, v.zone) }} 用完</span>
      </p>
      <p class="muted">{{ v.manual ? "按本期开始至最近完整分钟的平均用量推算。" : currentReport ? "按本期开始到订阅更新时的平均用量推算。" : "按本期已采样的平均用量推算。" }}</p>
    </div>
    <p v-else-if="!previous && v.active && v.end && (currentReport || chart || (v.manual && !v.manual.partial))" class="muted">本期满 24 小时并取得有效数据后才可预测。</p>
    <div v-if="v.manual" class="fine manual-reading">
      <p>{{ formatDateTime(v.manual.at) }} 校准为 <b>{{ formatBytes(v.manual.baseBytes) }}</b></p>
      <p>此后新增 {{ formatBytes(v.manual.addedBytes) }}，统计至 {{ formatDateTime(v.manual.until) }}。</p>
      <p v-if="v.manual.partial" class="note">校准后数据不完整，仅显示已记录的用量，暂不估算剩余额度和预测。</p>
    </div>
    <template v-if="v.flClash">
      <p v-if="profileNotes[v.flClash.status]" class="note">{{ profileNotes[v.flClash.status] }}</p>
      <p v-if="v.flClash.report" class="muted report-time">
        <span v-if="!currentReport">上次报告 {{ formatBytes(v.flClash.report.usedBytes) }} / {{ formatBytes(v.flClash.report.quotaBytes) }} · </span>
        {{ formatDateTime(v.flClash.report.updated) }} 更新<span v-if="v.flClash.report.expire"> · {{ formatDateTime(v.flClash.report.expire) }} 到期</span>
      </p>
    </template>
    <p v-if="currentReport" class="fine">本期设备记录 <b>{{ known ? formatBytes(v.usedBytes) : "—" }}</b>。
      <template v-if="known">{{ difference(currentReport.usedBytes) }}。</template>统计范围和截止时间可能不同，两者不相加。</p>
    <p class="muted">设备查询截止 {{ formatDateTime(v.until) }} · {{ v.lastSampleMinute ? "最近采样分钟 " + formatDateTime(v.lastSampleMinute) : "本期暂无采样" }}（{{ localZone }}）</p>
    <p v-if="known && v.usedBytes !== v.rawBytes" class="fine">倍率折算前 {{ formatBytes(v.rawBytes) }}</p>
    <div v-if="!v.manual && (v.interrupted || v.pending || v.coverage !== 'observed' || v.historyGap || v.inexact || v.missingSourceBytes)" class="note">
      <p v-if="v.interrupted">设备采样有中断或计数器重置。</p>
      <p v-if="v.pending">设备仍在补传，用量可能偏低。</p>
      <p v-if="v.historyGap || v.coverage === 'expired'">部分历史已超出保留期。</p>
      <p v-if="v.inexact">已排除无法按账期拆分的历史边界。</p>
      <p v-if="v.missingSourceBytes">有 {{ formatBytes(v.missingSourceBytes) }} 无法确认代理归属，未计入此套餐。</p>
      <p v-if="v.coverage !== 'observed'">{{ v.coverage === 'partial' ? '设备仅覆盖部分时段，实际用量可能更高。' : '没有可核对的完整采样。' }}</p>
      <p v-if="!previous && v.active && v.end && !currentReport">暂不按设备记录预测本期用量。</p>
    </div>
    <template v-if="chart">
      <svg viewBox="0 0 1000 154" preserveAspectRatio="none" role="img" :aria-label="chart.quota == null ? '账期累计用量与用量预测' : '账期累计用量、均匀预算与用量预测'">
        <line v-if="chart.quota != null" x1="0" x2="1000" :y1="chart.quota" :y2="chart.quota" stroke="var(--line)" />
        <line v-if="chart.quota != null" x1="0" x2="1000" y1="144" :y2="chart.quota" stroke="var(--muted)" stroke-dasharray="2 5" />
        <polyline :points="chart.line" stroke="var(--total)" stroke-width="2.5" />
        <line v-if="chart.end != null" :x1="chart.current" :y1="chart.used" x2="1000" :y2="chart.end" stroke="var(--warn)" stroke-width="2" stroke-dasharray="5 4" />
      </svg>
      <p class="muted">蓝线为累计用量。{{ chart.quota == null ? "" : "灰色虚线为均匀预算。" }}{{ v.forecast != null ? "橙色虚线按已过时长推算。" : "" }}</p>
    </template>
    <div v-for="s in v.reports" :key="s.device + '/' + s.name" class="source-note">
      <strong>{{ s.name }} · 服务商报告</strong>
      <span>{{ s.usedBytes == null ? "未提供用量" : formatBytes(s.usedBytes) }} / {{ s.quotaBytes ? formatBytes(s.quotaBytes) : "额度未知" }}</span>
      <p v-if="s.usedBytes != null && known">
        {{ difference(s.usedBytes) }}，统计范围、账期和截止时间可能不同。
      </p>
      <p v-if="s.expire && s.expire <= v.until" class="note">该订阅已到期，请核对服务商账单。</p>
      <p v-else-if="v.until - (s.updated || s.fetched) > 86400000" class="note">上次{{ s.updated ? "订阅更新" : "读取报告" }}已超过 24 小时，请核对最新账单。</p>
      <p class="muted">{{ deviceName(s.device) }} 于 {{ formatDateTime(s.fetched) }} 读取<span v-if="s.updated"> · 订阅更新 {{ formatDateTime(s.updated) }}</span><span v-if="s.expire"> · 到期 {{ formatDateTime(s.expire) }}</span></p>
    </div>
    <details v-if="v.rawBytes" class="breakdown">
      <summary>{{ v.manual ? "设备用量来源" : "用量来源" }}</summary>
      <p v-if="v.manual" class="muted">本期设备记录共 {{ formatBytes(v.usedBytes) }}，包含校准前的采样，不与校准读数相加。</p>
      <div class="row" role="group" aria-label="套餐排行">
        <button v-for="(label,key) in labels" :key class="plain" :aria-pressed="dim === key" @click="dim = key">{{ label }}</button>
      </div>
      <div v-for="(row,i) in v.top[dim]" :key="i" class="row spread contributor">
        <span>{{ dim === "device" ? deviceName(row.name) : row.name }}
          <span v-if="row.device" class="muted outlet">{{ deviceName(row.device) }} · {{ row.providers?.join(" → ") || "未标明订阅" }}</span>
        </span>
        <b>{{ formatBytes(row.bytes) }}</b>
      </div>
      <p class="muted">按倍率折算后列出前 10 项。</p>
    </details>
  </article>
</template>
<style scoped>
.charge { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 16px; }
.charge h3 { font-size: 17px; }
.charge .row { flex-wrap: wrap; }
.origin { margin-top: 14px; color: var(--muted); font-size: 13px; }
.charge .bill-line { margin: 2px 0 6px; }
.forecast { background: var(--tint); border-radius: var(--radius); padding: 9px 12px; margin: 10px 0; }
.forecast b { font-size: 16px; }
.report-time { margin-top: 8px; }
.charge .bill-line strong { font-size: 22px; }
.charge progress { display: block; width: 100%; accent-color: var(--total); height: 9px; }
.fine, .source-note, .note { font-size: 13px; margin-block: 10px; }
.fine { gap: 4px 18px; }
.note { color: var(--warn); }
.source-note { background: var(--soft); border-radius: var(--radius); padding: 10px 12px; }
.source-note > span { margin-left: 12px; }
.breakdown summary { line-height: var(--target); color: var(--accent); cursor: pointer; font-weight: 550; }
.breakdown button { padding: 0 10px; }
.breakdown [aria-pressed="true"] { color: var(--accent); background: var(--tint); }
.contributor { padding-block: 7px; border-bottom: 1px solid var(--line); }
.outlet { display: block; }
.contributor > span { flex: 1 1 80px; }
.contributor + p { margin-top: 10px; }
svg { display: block; width: 100%; height: 98px; fill: none; margin: 10px 0; border-bottom: 1px solid var(--line); }
svg > * { vector-effect: non-scaling-stroke; }
</style>
