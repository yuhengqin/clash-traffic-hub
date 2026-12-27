<script setup lang="ts">
import { ref, shallowRef, watch } from "vue"
import { createApiClient, isAbortError } from "../core/api.ts"
import { state, toApiRange } from "../core/store.ts"
import { completeMinute } from "../core/explore.ts"
import { formatBytes, formatDateTime, formatShortTime, localZone } from "../core/utils.ts"
import { visit } from "../core/navigation.ts"

interface Period {
  start: number; end: number; minutes: number; delta: number; valid: number; interrupted: boolean
}
const props = defineProps<{ id: string }>()
const client = createApiClient(() => props.id)
const history = shallowRef<{ days: Period[]; peaks?: Period[] }>()
const error = ref(false)
const { filters, runtime } = state
const retry = ref(0)
watch([() => filters.start, () => filters.endExclusive, () => Math.floor(runtime.lastUpdated / 60000), retry],
  async (_, __, cleanup) => {
    cleanup(() => client.abort("history"))
    error.value = false
    try {
      history.value = await client.read("history", "traffic/meter", { ...toApiRange(filters), zone: localZone })
    } catch (e) {
      if (!isAbortError(e)) error.value = true
    }
  }, { immediate: true })
function amount(p: Period) {
  return p.valid ? (p.delta < 0 ? "−" : p.delta > 0 ? "+" : "") + formatBytes(Math.abs(p.delta)) : "—"
}
function inspect(p: Period) {
  visit("explore", props.id + "-" + p.start, { start: p.start, end: Math.min(completeMinute(), p.end), device: props.id })
}
</script>
<template>
  <p v-if="error" role="alert">差额明细读取失败。<button class="link" @click="retry++">重试</button></p>
  <template v-else-if="history?.days?.length">
    <p v-if="history.peaks?.length">按小时查看差额较大的时段，点选可分析已结束分钟的连接记录。</p>
    <div v-for="p in history.peaks" :key="p.start">
      <button class="link" :id="id + '-' + p.start" :disabled="p.start >= completeMinute()" @click="inspect(p)">
        {{ formatDateTime(p.start) }}–{{ formatShortTime(p.end) }}　{{ amount(p) }}
      </button>
      {{ p.minutes }} / {{ (p.end - p.start) / 60000 }} 分钟{{ p.interrupted ? " · 采样异常" : "" }}
    </div>
    <details v-if="history.days.length > 1">
      <summary>每日差额与覆盖</summary>
      <div class="days">
        <span v-for="p in history.days" :key="p.start">
          {{ formatDateTime(p.start).slice(0, 10) }}　{{ amount(p) }}　{{ p.minutes }} / {{ (p.end - p.start) / 60000 }} 分钟{{ p.interrupted ? " · 采样异常" : "" }}
        </span>
      </div>
    </details>
  </template>
</template>
<style scoped>
summary { cursor: pointer; margin-top: 6px; color: var(--accent); }
.days { display: grid; gap: 4px; max-height: 240px; overflow: auto; font-variant-numeric: tabular-nums; }
</style>
