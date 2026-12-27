<script setup lang="ts">
import { computed } from "vue"
import type { Point } from "../core/models.ts"
import { localDay } from "../core/rangePicker.ts"
import { formatBytes, localZone } from "../core/utils.ts"
import { utcDate, known, bytes } from "../core/explore.ts"

const props = defineProps<{ days: Point[]; utc?: boolean; month?: string }>()
defineEmits<{ inspect: [at: number] }>()
const date = (p: Point) => (props.utc ? utcDate : localDay)(p.timestamp)
const weekday = (p: Point) => (new Date(date(p)).getUTCDay() + 6) % 7 + 1
const unobserved = (p: Point) => p.coverage === "unobserved" && !bytes(p)
const archived = (p: Point) => !unobserved(p) && p.coverage !== "expired" && (p.archived || p.inexact)
const recorded = computed(() => props.days.filter(p => known(p) && !archived(p)))
const peak = computed(() => Math.max(1, ...recorded.value.map(bytes)))
const complete = computed(() => props.days.filter(p => p.coverage === "observed" && !archived(p) && !p.interrupted))
const peakDay = computed(() => recorded.value.reduce<Point | undefined>((best, p) => bytes(p) > (best ? bytes(best) : 0) ? p : best, undefined))
// 新近的一周排在顶部，每周内仍按周一到周日排列。
const weeks = computed(() => {
  const groups: Point[][] = []
  for (const p of props.days) {
    if (!groups.length || weekday(p) === 1) groups.push([])
    groups[groups.length - 1].push(p)
  }
  return props.month ? props.days : groups.reverse().flat()
})
function amount(p: Point) {
  if (p.coverage === "expired") return "已过期"
  if (archived(p)) return "难以拆分"
  if (!known(p)) return p.interrupted ? "异常" : "无采样"
  return formatBytes(bytes(p)) + (p.coverage !== "observed" || p.interrupted ? "*" : "")
}
</script>
<template>
  <section>
    <h3>{{ month ? month.slice(0, 7) : "近八周" }}流量 · {{ utc ? "UTC" : localZone }}</h3>
    <p class="muted">有记录 {{ recorded.length }} / {{ days.length }} 天，采样完整 {{ complete.length }} 天。{{ month ? "" : "最近一周在上方。" }}今天只计已结束的分钟。星号表示不完整，短横线表示无采样，× 表示已过期。</p>
    <p v-if="days.some(archived)" class="muted">部分归档不能按当前日期拆分。{{ utc ? "请核对完整 UTC 日。" : "可切换到 UTC 日核对。" }}</p>
    <p v-if="days.some(p => p.interrupted)" class="warning">标有「异常」的日期发生过采样中断或计数器重置。</p>
    <p v-if="!days.length" class="muted">这个月还没有已结束的分钟。</p>
    <div class="calendar">
      <small v-for="d in '一二三四五六日'" :key="d">{{ d }}</small>
      <button class="plain" v-for="p in weeks" :key="p.timestamp" :id="'day-' + p.timestamp" :aria-label="date(p) + ' ' + amount(p) + (peakDay === p ? ' 记录最高' : '') + (p.interrupted ? ' 采样异常' : '')"
        :disabled="p.coverage === 'expired'" :class="{ gap: p.coverage === 'partial' || p.interrupted }" :style="{ gridColumn: weekday(p), '--level': (Math.sqrt((archived(p) ? 0 : bytes(p)) / peak) * 32).toFixed(2) + '%' }"
        @click="$emit('inspect', p.timestamp)">
        <span>{{ date(p).slice(5).replace('-', '/') }}<small v-if="p.interrupted" class="warning"> 异常</small><small v-else-if="peakDay === p"> 最高</small></span><strong :class="{ muted: !known(p) }">{{ p.coverage === 'expired' ? "×" : !known(p) && !archived(p) ? "—" : amount(p) }}</strong>
      </button>
    </div>
  </section>
</template>
<style scoped>
p { margin-block: 4px 12px; }
.calendar { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 5px; text-align: center; }
small { color: var(--muted); }
button.plain {
  display: flex; flex-direction: column; justify-content: space-between; gap: 5px; min-height: 58px;
  border: 1px solid var(--line); padding: 6px 2px; font-size: 13px; background: color-mix(in srgb, var(--total) var(--level), var(--surface));
}
.warning { color: var(--warn); }
button.gap { border-bottom-color: var(--warn); }
button:enabled:hover { border-color: var(--total); }
button:disabled { color: var(--muted); background: var(--soft); }
strong { font-weight: 560; }
strong.muted { font-size: 12px; font-weight: 400; }
@media(max-width: 600px) {
  .calendar { gap: 3px; }
  button.plain { font-size: 11px; border-radius: 5px; min-height: 66px; line-height: 1.35; padding-inline: 0; }
}
@media(max-width: 370px) {
  .calendar { gap: 1px; }
  button.plain { font-size: 10px; }
}
</style>
