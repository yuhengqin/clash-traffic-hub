<script setup lang="ts">
import { computed } from "vue"
import { state } from "../core/store.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"

const { runtime, filters } = state
const bill = computed(() => runtime.usage)
const known = computed(() => bill.value && (bill.value.usedBytes > 0 ||
  (!bill.value.inexact && bill.value.coverage === "observed")))
const reset = computed(() => {
  if (!bill.value) return ""
  const { start, end, zone } = bill.value
  const fmt = new Intl.DateTimeFormat("zh-CN", { timeZone: zone, month: "numeric", day: "numeric" })
  const date = fmt.format(start) + " 起 · " + fmt.format(end)
  if (filters.range === "previous") return date + " 已重置"
  const minutes = Math.max(0, Math.ceil((end - Date.now()) / 60000))
  return date + " 重置 · 还剩 " + (minutes >= 1440 ? Math.floor(minutes / 1440) + " 天 " : "") +
    (minutes >= 60 ? Math.floor(minutes / 60) % 24 + " 小时" : minutes + " 分钟")
})
</script>
<template>
  <section class="plan" aria-label="套餐用量">
    <div class="row">
      <strong>{{ filters.range === "previous" ? "上周期" : "本周期" }}套餐</strong>
      <span class="muted">全部设备 · 本地估算</span>
      <span class="muted reset">{{ reset }}</span>
    </div>
    <template v-if="bill">
      <div class="row">
        <span>已用 <b>{{ known ? formatBytes(bill.usedBytes) : "—" }}</b> / {{ formatBytes(bill.quotaBytes) }}</span>
        <span v-if="known && bill.usedBytes > bill.quotaBytes" class="danger">超出 {{ formatBytes(bill.usedBytes - bill.quotaBytes) }}</span>
        <span v-else>{{ bill.inexact || bill.coverage !== "observed" ? "按记录估算剩余" : "剩余" }} {{ known ? formatBytes(bill.quotaBytes - bill.usedBytes) : "—" }}</span>
        <b v-if="known" class="progress">{{ formatPercent(bill.usedBytes, bill.quotaBytes) }}</b>
      </div>
      <progress v-if="known" :value="bill.usedBytes" :max="bill.quotaBytes" aria-label="已用额度"></progress>
      <p class="muted" v-if="bill.inexact">部分历史汇总无法按重置时间拆分，已排除这些时段。</p>
      <p class="muted" v-else-if="bill.coverage !== 'observed'">
        {{ bill.coverage === 'expired' ? '该周期已超出保留期。' : known ? '采样未覆盖整个时段，用量可能偏低。' : '该周期暂无可核对的采样记录。' }}
      </p>
    </template>
    <p class="muted" v-else role="status">{{ runtime.usageError ? "套餐用量读取失败，请刷新重试。" : "正在读取套餐用量…" }}</p>
  </section>
</template>
