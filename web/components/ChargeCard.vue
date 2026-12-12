<script setup lang="ts">
import { computed, ref } from "vue"
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime, formatPercent } from "../core/utils.ts"
import { cycleDate, projection, usageKnown, type Charge } from "../core/subscriptions.ts"

const props = defineProps<{ value: Charge; editable: boolean; previous: boolean }>()
defineEmits<{ edit: [] }>()
const v = computed(() => props.value)
const chart = computed(() => projection(v.value))
const known = computed(() => usageKnown(v.value))
const dim = ref("device")
const labels = { device: "设备", process: "应用", host: "主机", outbound: "代理" }
</script>
<template>
  <article class="charge">
    <div class="row spread">
      <h3>{{ v.name }} <span v-if="!v.active" class="muted">已暂停</span></h3>
      <button v-if="editable && !previous" class="link" @click="$emit('edit')">编辑套餐</button>
    </div>
    <p class="muted">{{ cycleDate(v.start, v.zone) }} 起 · {{ v.end ? cycleDate(v.end, v.zone) + (previous ? " 已重置" : " 重置") : "不重置" }} · {{ v.zone }}</p>
    <div class="bill-line row spread">
      <span><strong>{{ known ? formatBytes(v.usedBytes) : "—" }}</strong> / {{ formatBytes(v.quotaBytes) }}</span>
      <b v-if="known" :class="{ danger: v.usedBytes > v.quotaBytes }">{{ formatPercent(v.usedBytes, v.quotaBytes) }}</b>
    </div>
    <progress v-if="known" :value="v.usedBytes" :max="v.quotaBytes" :aria-label="v.name + '用量'"></progress>
    <p v-if="known" class="row fine">
      <span>原始用量 {{ formatBytes(v.rawBytes) }}</span>
      <span :class="{ danger: v.usedBytes > v.quotaBytes }">{{ v.usedBytes > v.quotaBytes ? "超出" : "估算剩余" }} {{ formatBytes(Math.abs(v.quotaBytes - v.usedBytes)) }}</span>
      <span v-if="v.dailyBudget != null">每日预算 {{ formatBytes(v.dailyBudget) }}</span>
    </p>
    <div v-if="v.interrupted || v.pending || v.coverage !== 'observed' || v.historyGap || v.inexact || v.missingSourceBytes" class="note">
      <p v-if="v.interrupted">期间有采样中断或计数器重置，暂不预测。</p>
      <p v-if="v.pending">还有设备正在补传，完成后再估算预算与用量。</p>
      <p v-if="v.historyGap || v.coverage === 'expired'">部分历史已超出保留期。</p>
      <p v-if="v.inexact">已排除无法按账期拆分的历史边界。</p>
      <p v-if="v.missingSourceBytes">有 {{ formatBytes(v.missingSourceBytes) }} 缺少订阅来源，未计入此套餐。</p>
      <p v-if="v.coverage !== 'observed'">{{ v.coverage === 'partial' ? '部分时段缺少采样，用量可能偏低。' : '没有可核对的完整采样。' }}</p>
    </div>
    <template v-if="chart">
      <svg viewBox="0 0 1000 154" preserveAspectRatio="none" role="img" aria-label="账期累计用量、均匀预算与用量预测">
        <line x1="0" x2="1000" :y1="chart.quota" :y2="chart.quota" stroke="var(--line)" />
        <line x1="0" x2="1000" y1="144" :y2="chart.quota" stroke="var(--muted)" stroke-dasharray="2 5" />
        <polyline :points="chart.line" stroke="var(--total)" stroke-width="2.5" />
        <line v-if="chart.end != null" :x1="chart.current" :y1="chart.used" x2="1000" :y2="chart.end" stroke="var(--warn)" stroke-width="2" stroke-dasharray="5 4" />
      </svg>
      <p class="muted">蓝线为累计用量，灰色虚线为均匀预算。{{ v.forecast != null ? "橙色虚线按已过时长推算。" : "" }}</p>
      <p v-if="v.forecast != null" :class="{ danger: v.forecast > v.quotaBytes }">
        预计本期用量 {{ formatBytes(v.forecast) }}
        <span v-if="v.usedBytes >= v.quotaBytes"> · 已用完</span>
        <span v-else-if="v.exhaustion"> · 预计 {{ cycleDate(v.exhaustion, v.zone) }} 用完</span>
      </p>
    </template>
    <div v-for="s in v.reports" :key="s.device + '/' + s.name" class="source-note">
      <strong>{{ s.name }} · 服务商报告</strong>
      <span>{{ s.usedBytes == null ? "未提供用量" : formatBytes(s.usedBytes) }} / {{ s.quotaBytes ? formatBytes(s.quotaBytes) : "额度未知" }}</span>
      <p v-if="s.usedBytes != null && known">
        {{ s.usedBytes >= v.usedBytes ? "比本地估算多" : "比本地估算少" }} {{ formatBytes(Math.abs(s.usedBytes - v.usedBytes)) }}，统计范围和账期可能不同。
      </p>
      <p class="muted">{{ deviceName(s.device) }} 于 {{ formatDateTime(s.fetched) }} 读取<span v-if="s.updated"> · 订阅更新 {{ formatDateTime(s.updated) }}</span><span v-if="s.expire"> · 到期 {{ formatDateTime(s.expire) }}</span></p>
    </div>
    <details v-if="v.rawBytes" class="breakdown">
      <summary>用量来源</summary>
      <div class="row" role="group" aria-label="套餐排行">
        <button v-for="(label,key) in labels" :key class="plain" :aria-pressed="dim === key" @click="dim = key">{{ label }}</button>
      </div>
      <div v-for="row in v.top[dim]" :key="row.name" class="row spread contributor">
        <span>{{ dim === "device" ? deviceName(row.name) : row.name }}</span>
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
.charge .bill-line { margin: 12px 0 6px; }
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
.contributor span { flex: 1 1 80px; }
.contributor + p { margin-top: 10px; }
svg { display: block; width: 100%; height: 98px; fill: none; margin: 10px 0; border-bottom: 1px solid var(--line); }
svg > * { vector-effect: non-scaling-stroke; }
</style>
