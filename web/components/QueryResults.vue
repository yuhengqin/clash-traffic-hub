<script setup lang="ts">
import { computed, ref, watch } from "vue"
import { formatBytes, formatDateTime } from "../core/utils.ts"
import { deviceName } from "../core/labels.ts"
import { bytes, known, ranks, type Rank, type Result, type Group } from "../core/explore.ts"
import type { Point } from "../core/models.ts"
import FlowPaths from "./FlowPaths.vue"

const props = defineProps<{ data: Result; groups: Group[] }>()
defineEmits<{ refine: [field: Rank, label: string] }>()
const field = defineModel<Rank>("rank", { required: true })
const limit = ref(10)
const selected = ref(0)
const rows = computed(() => props.data.ranks[field.value] || [])
const maximum = computed(() => Math.max(1, ...props.data.points.map(bytes)))
const point = computed(() => props.data.points[selected.value])
const hasTotal = computed(() => {
  const d = props.data
  return bytes(d) > 0 || known(d) && !d.pending && !d.interrupted && !d.missingSourceBytes
})
watch(() => props.data, data => {
  selected.value = Math.max(0, data.points.findIndex(p => bytes(p) === maximum.value))
  limit.value = 10
}, { immediate: true })
watch(field, () => { limit.value = 10 })
function canFilter(label: string, key: Rank = field.value) {
  if (key === "provider" && (label === "Unknown" || label.includes(" → "))) return false
  return !!label && !props.groups.some(g => g.field === key && g.name === label)
}
function change(delta: number) {
  if (!delta) return "持平"
  return (delta > 0 ? "+" : "−") + formatBytes(Math.abs(delta))
}
function amount(p: Point) {
  const text = known(p) ? formatBytes(bytes(p)) : "—"
  return text + (p.missingSourceBytes ? " · 部分流量未记录订阅" : p.inexact || p.archived ? " · 归档无法拆分" : p.coverage === "expired" ? " · 已过期"
    : p.coverage === "unobserved" ? " · 无采样" : p.coverage === "partial" ? " · 采样不完整" : "")
}
</script>
<template>
  <div class="results">
    <div class="summary">
      <strong id="exploreTotal">{{ hasTotal ? formatBytes(bytes(data)) : "—" }}</strong>
      <span v-if="hasTotal">
        <span class="up">上传 {{ formatBytes(data.upload) }}</span>　<span class="down">下载 {{ formatBytes(data.download) }}</span>
      </span>
    </div>
    <div class="muted">{{ formatDateTime(data.start) }} 至 {{ formatDateTime(data.end) }} · 仅统计已结束的分钟</div>
    <div v-if="data.previous != null" class="compared">
      较 {{ formatDateTime(data.compareStart) }} 起的等长时段 {{ change(bytes(data) - data.previous) }}
      <span class="muted">（此前 {{ formatBytes(data.previous) }}）</span>
    </div>
    <div class="caution" v-if="data.inexact || data.coverage !== 'observed' || data.pending || data.interrupted || data.previousInterrupted ||
      data.missingSourceBytes || data.previousMissingBytes || data.compareStart && data.previous == null">
      <p v-if="data.pending">有设备仍在补传。</p>
      <p v-if="data.interrupted || data.previousInterrupted">{{ data.interrupted ? "选定" : "对照" }}时段有采样中断或计数器重置。</p>
      <p v-if="data.expired">部分或全部记录已过保留期。</p>
      <p v-else-if="data.coverage !== 'observed'">{{ data.coverage === "partial" ? "采样不完整，显示已记录用量。" : "所选时段没有采样。" }}</p>
      <p v-if="data.inexact">归档无法按边界拆分，已排除不能确定的部分。</p>
      <p v-if="data.missingSourceBytes">有 {{ formatBytes(data.missingSourceBytes) }} 未记录订阅，未计入本次筛选。</p>
      <p v-if="data.previousMissingBytes">对照时段有 {{ formatBytes(data.previousMissingBytes) }} 未记录订阅。</p>
      <p v-if="data.compareStart && data.previous == null">两期有效数据不足或设备不同，暂不比较。</p>
    </div>
    <section v-if="data.points.length" class="series">
      <p v-if="data.utc" class="muted">历史日归档按 UTC 划分，起止时间以本地时间显示。</p>
      <div class="columns" aria-hidden="true" @pointermove="selected = Math.max(0, Math.min(data.points.length - 1, Math.floor($event.offsetX * data.points.length / ($event.currentTarget as HTMLElement).clientWidth)))">
        <i v-for="(p,i) in data.points" :key="p.timestamp" :class="{ selected: i === selected, missing: !known(p) }"
          :style="{ height: (known(p) ? Math.max(2, bytes(p) * 100 / maximum) : 100) + '%' }" />
      </div>
      <input v-if="data.points.length > 1" type="range" step="1" min="0" :max="data.points.length - 1" v-model.number="selected"
        aria-label="查看各时段流量" :aria-valuetext="formatDateTime(point.timestamp) + ' ' + amount(point)" />
      <div class="muted">{{ formatDateTime(point.timestamp) }} · {{ amount(point) }}</div>
      <p v-if="data.unplaced" class="muted">另有 {{ formatBytes(data.unplaced) }} 已计入总量，无法定位到具体刻度。</p>
    </section>
    <FlowPaths v-if="data.paths.length" :paths="data.paths" :total="bytes(data)" :can-filter="canFilter" @refine="(key,name) => $emit('refine', key, name)" />
    <div class="row by-field">
      <h3>流量排行</h3>
      <select v-model="field" aria-label="排行维度">
        <option v-for="(title, id) in ranks" :key="id" :value="id">{{ title }}</option>
      </select>
    </div>
    <p class="muted" v-if="!rows.length">没有符合当前条件的记录。</p>
    <div class="breakdown" v-for="r in rows.slice(0, limit)" :key="r.label">
      <div>
        <component :is="canFilter(r.label) ? 'button' : 'span'" :class="{ link: canFilter(r.label) }"
          @click="canFilter(r.label) && $emit('refine', field, r.label)">
          {{ field === "device" ? deviceName(r.label) : r.label === "Unknown" || !r.label ? "未知" : r.label }}
        </component>
        <span class="track" :style="{ width: (100 * bytes(r) / Math.max(1, bytes(rows[0]))) + '%' }"></span>
      </div>
      <div>{{ formatBytes(bytes(r)) }}<small v-if="data.previous != null">{{ change(bytes(r) - r.previous) }}</small></div>
    </div>
    <button v-if="rows.length > limit" class="link" @click="limit += 20">显示更多（最多 100 项）</button>
  </div>
</template>
<style scoped>
.summary { display: flex; gap: 4px 16px; align-items: baseline; flex-wrap: wrap; margin-top: 16px; }
.summary strong { font-size: 26px; letter-spacing: -.6px; font-weight: 640; }
.up { color: var(--upload); }
.down { color: var(--download); }
.caution { color: var(--warn); font-size: 13px; margin-top: 10px; }
.compared { margin-top: 8px; }
.series { margin: 14px 0; }
.columns { display: flex; height: 76px; align-items: end; border-bottom: 1px solid var(--line); }
.columns i { flex: 1; background: var(--bar); opacity: .72; pointer-events: none; }
.columns .missing { background: repeating-linear-gradient(125deg, var(--line),var(--line) 2px,transparent 2px, transparent 5px); }
.columns .selected { background: var(--total); opacity: 1; box-shadow: 0 0 0 1px var(--total); }
.series input[type=range] { accent-color: var(--total); padding: 0; margin: 0; border: none; display: block; min-height: 26px; }
.by-field { margin: 16px 0 10px; justify-content: space-between; }
.by-field select { width: auto; min-width: 86px; }
.breakdown { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; min-height: 50px; margin: 6px 0; }
.breakdown > :last-child { text-align: right; }
.breakdown small { display: block; color: var(--muted); }
.breakdown .link { text-align: left; white-space: normal; word-break: break-word; }
.breakdown .track { display: block; background: var(--bar); height: 3px; border-radius: 2px; }
</style>
