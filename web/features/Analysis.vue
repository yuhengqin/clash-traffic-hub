<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from "vue"
import { NButton } from "naive-ui"
import { IconX } from "@tabler/icons-vue"
import Modal from "../components/Modal.vue"
import RecentUsage from "../components/RecentUsage.vue"
import UsageCalendar from "../components/UsageCalendar.vue"
import QueryResults from "../components/QueryResults.vue"
import { createApiClient, isAbortError } from "../core/api.ts"
import { deviceName } from "../core/labels.ts"
import { formatInputDateTime } from "../core/utils.ts"
import { analysisDevice, state } from "../core/store.ts"
import { fields, routeTypes, termsFor, dayMS, completeMinute, parseValues,
  type Term, type Field, type Rank, type Group, type Finding, type Result, type Report } from "../core/explore.ts"
import type { Point } from "../core/models.ts"

const tabs = { explore: "交叉分析", report: "用量洞察", calendar: "流量日历" }
const props = defineProps<{ initial: keyof typeof tabs }>()
defineEmits<{ close: [] }>()
const tab = ref(props.initial)
const { filters, analysis } = state
const device = ref(analysisDevice())
const client = createApiClient(() => device.value)
const start = ref(Math.max(filters.start, Math.min(filters.endExclusive, completeMinute()) - 366 * dayMS))
const end = ref(Math.min(filters.endExclusive, completeMinute()))
if (start.value >= end.value) start.value = end.value - 3600000
const from = ref(formatInputDateTime(start.value)), to = ref(formatInputDateTime(end.value))
const dirty = computed(() => from.value !== formatInputDateTime(start.value) || to.value !== formatInputDateTime(end.value))
const compare = ref<"previous" | "week" | "none">("previous")
const terms = ref<Term[]>([]), groups = ref<Group[]>([])
if (analysis.focus && analysis.dimension !== "device") {
  const key = analysis.dimension === "host" && !state.settings.domainGroupingEnabled ? "hostExact" : analysis.dimension
  terms.value.push({ field: key, values: [analysis.focus], exclude: false })
}
const field = ref<Field>("process"), entry = ref(""), mode = ref("include"), alias = ref("")
const loading = ref(false), error = ref(""), invalid = ref("")
const output = shallowRef<Result>(), report = shallowRef<Report>(), days = shallowRef<Point[]>()
const suggestions = computed(() => {
  const key = field.value === "hostExact" ? "host" : field.value
  if (!output.value || key === "node" || key === "sourceIP" || key === "route") return []
  return output.value.ranks[key].map(r => r.label).filter(label => !groups.value.some(g => g.name === label && g.field === key)
    && (key !== "provider" || label !== "Unknown" && !label.includes(" → ")))
})
let revision = 0
async function load() {
  const current = ++revision
  loading.value = true
  error.value = ""
  try {
    const stop = completeMinute()
    if (tab.value === "calendar") {
      const first = Math.floor((stop - 1) / dayMS) * dayMS - 55 * dayMS
      days.value = await client.read<Point[]>("analysis", "traffic/trend", { start: first, end: stop - 1, bucket: dayMS, utcOffset: 0 })
    } else if (tab.value === "report") {
      report.value = await client.read<Report>("analysis", "traffic/insights")
    } else {
      const spec = JSON.stringify({ conditions: terms.value, groups: groups.value, compare: compare.value })
      output.value = await client.read<Result>("analysis", "traffic/explore", { start: start.value, end: end.value - 1, spec })
    }
  } catch (e) {
    if (current === revision && !isAbortError(e)) error.value = e instanceof Error ? e.message : "无法加载统计，请重试。"
  } finally {
    if (current === revision) loading.value = false
  }
}
watch([device, tab, start, end, compare, terms, groups], load, { immediate: true, deep: true })
onUnmounted(() => { revision++; client.abort("analysis") })
watch([field, mode], () => {
  if (mode.value === "group" && field.value !== "host" && field.value !== "process") field.value = "process"
  invalid.value = ""
  entry.value = field.value === "route" ? "proxy" : ""
})
watch(tab, () => { invalid.value = "" })
function setRange(lo: number, until: number) {
  invalid.value = ""
  start.value = lo
  end.value = until
  from.value = formatInputDateTime(lo)
  to.value = formatInputDateTime(until)
  if (until - lo > 7 * dayMS && compare.value === "week") compare.value = "previous"
}
function applyRange() {
  const lo = Date.parse(from.value), hi = Date.parse(to.value)
  const until = Math.min(hi, completeMinute())
  if (!lo || !hi || until <= lo || until - lo > 366 * dayMS || formatInputDateTime(lo) !== from.value || formatInputDateTime(hi) !== to.value) {
    invalid.value = "请选择一年以内、至少包含一个已结束分钟的有效时段。"
    return
  }
  setRange(lo, until)
}
function inspect(at: number | Finding) {
  groups.value = []
  terms.value = []
  if (typeof at === "number") {
    setRange(at, Math.min(at + dayMS, completeMinute()))
  } else {
    device.value = at.device
    terms.value = termsFor(at)
    setRange(at.start, at.end)
  }
  compare.value = "previous"
  tab.value = "explore"
}
function add() {
  invalid.value = ""
  const names = parseValues(entry.value)
  if (!names.length || names.length > 64) { invalid.value = "请填写 1 至 64 个值。"; return }
  if (mode.value === "group") {
    const name = alias.value.trim()
    if (!name || field.value !== "process" && field.value !== "host") { invalid.value = "请填写分组名称。"; return }
    if (groups.value.some(g => g.field === field.value && g.values.some(v => names.includes(v)))) {
      invalid.value = "同一个值只能加入一个分组。"; return
    }
    groups.value.push({ field: field.value, name, values: names })
    alias.value = ""
  } else {
    terms.value.push({ field: field.value, values: names, exclude: mode.value === "exclude" })
  }
  if (field.value !== "route") entry.value = ""
}
function refine(key: Rank, name: string) {
  if (key === "device") device.value = name
  else {
    const field = key === "host" ? "hostExact" : key
    if (!terms.value.some(t => !t.exclude && t.field === field && t.values.length === 1 && t.values[0] === name))
      terms.value.push({ field, values: [name], exclude: false })
  }
}
function clear() {
  terms.value = []; groups.value = []; invalid.value = ""; mode.value = "include"; field.value = "process"; entry.value = ""; alias.value = ""
}
</script>

<template>
  <Modal title="流量分析" wide @close="$emit('close')">
    <div class="tools row">
      <div class="modes row">
        <button v-for="(name, id) in tabs" :key="id" class="plain" :aria-pressed="tab === id" @click="tab = id">{{ name }}</button>
      </div>
      <select v-model="device" aria-label="分析设备">
        <option value="all">全部设备</option>
        <option v-for="d in state.data.devices" :key="d.deviceId" :value="d.deviceId">{{ deviceName(d.deviceId) }}</option>
      </select>
      <button v-if="tab !== 'explore'" class="link" :disabled="loading" @click="load">刷新</button>
    </div>
    <template v-if="tab === 'explore'">
      <form class="dates" @submit.prevent="applyRange">
        <label>开始时间<input type="datetime-local" v-model="from" required /></label>
        <label>结束（不含）<input type="datetime-local" v-model="to" required /></label>
        <label>比较范围<select aria-label="比较范围" v-model="compare" :disabled="dirty">
          <option value="previous">前一时段</option>
          <option value="week" :disabled="end - start > 7 * dayMS">上周同期</option>
          <option value="none">不比较</option>
        </select></label>
        <NButton attr-type="submit" :disabled="!dirty">应用时段</NButton>
      </form>
      <form class="clauses" @submit.prevent="add">
        <select v-model="mode" aria-label="筛选方式">
          <option value="include">包含</option><option value="exclude">排除</option><option value="group">合并为组</option>
        </select>
        <select v-model="field" aria-label="筛选字段">
          <template v-for="(name,id) in fields" :key="id">
            <option v-if="mode !== 'group' || id === 'host' || id === 'process'" :value="id">{{ name }}</option>
          </template>
        </select>
        <select v-if="field === 'route'" v-model="entry" aria-label="连接类型">
          <option v-for="(name, id) in routeTypes" :key="id" :value="id">{{ name }}</option>
        </select>
        <input v-else list="suggest" type="text" maxlength="4096" v-model="entry" aria-label="筛选值" placeholder="多个值用逗号分隔" />
        <datalist id="suggest"><option v-for="v in suggestions" :key="v" :value="v" /></datalist>
        <input v-if="mode === 'group'" v-model="alias" type="text" maxlength="100" aria-label="分组名称" placeholder="分组名称" />
        <NButton type="primary" attr-type="submit">添加</NButton>
      </form>
      <div class="chips row" v-if="terms.length || groups.length">
        <button class="plain" v-for="(c,i) in terms" :key="'t'+i" @click="terms.splice(i,1)" title="移除此条件">
          {{ c.exclude ? "排除" : "" }}{{ fields[c.field] }} · {{ c.field === "route" ? routeTypes[c.values[0]] : c.values.join("、") }}<IconX />
        </button>
        <button class="plain" v-for="(g,i) in groups" :key="'g'+i" @click="groups.splice(i,1)" title="移除此分组">
          {{ g.name }} · {{ g.values.join("、") }}<IconX />
        </button>
        <button class="link" @click="clear">清空条件</button>
      </div>
      <p v-else class="muted">单项内匹配任意值，多项需同时匹配。分组只合并显示。点击排行可继续筛选。</p>
      <p v-if="invalid" class="error" role="alert">{{ invalid }}</p>
    </template>
    <p v-if="loading" class="empty" role="status">正在读取流量…</p>
    <div v-else-if="error" class="notice error" role="alert">{{ error }}<button class="link" @click="load">重试</button></div>
    <QueryResults v-else-if="tab === 'explore' && output" :data="output" :groups @refine="refine" />
    <UsageCalendar v-else-if="tab === 'calendar' && days" :days @inspect="inspect" />
    <RecentUsage v-else-if="tab === 'report' && report" :report @inspect="inspect" />
  </Modal>
</template>
<style scoped>
.tools, .chips { flex-wrap: wrap; }
.tools { gap: 10px; padding-bottom: 14px; margin-bottom: 14px; border-bottom: 1px solid var(--line); }
.tools select { width: auto; max-width: 230px; }
.modes { margin-right: auto; gap: 5px; }
.modes button { font-weight: 540; }
.modes [aria-pressed=true], .chips .plain { background: var(--tint); color: var(--accent); }
.dates, .clauses { display: grid; align-items: end; gap: 8px; grid-template-columns: 1fr 1fr .65fr auto; margin-block: 10px; }
.dates label { display: grid; gap: 4px; min-width: 0; font-size: 13px; color: var(--muted); }
.clauses { grid-template-columns: 115px 125px 1fr auto; }
.clauses:has([aria-label=分组名称]) { grid-template-columns: 100px 116px 1fr .7fr auto; }
.chips .plain { min-height: 30px; text-align: left; overflow-wrap: anywhere; white-space: normal; }
.chips svg { width: 14px; height: 14px; }
.error { color: var(--danger); margin-top: 8px; }
@media (max-width: 730px) {
  .modes { flex: 1 0 100%; }
  .modes button { flex: 1; font-size: 13px; padding-inline: 2px; white-space: nowrap; }
  .tools select { flex: 1; max-width: none; }
  .dates, .clauses, .clauses:has([aria-label=分组名称]) { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .clauses [aria-label=筛选值], .clauses [aria-label=连接类型] { grid-column: 1 / -1; }
  .clauses:not(:has([aria-label=分组名称])) { grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr) auto; }
  .clauses:not(:has([aria-label=分组名称])) :is(input, [aria-label=连接类型]) { grid-column: 1 / 3; }
  .clauses:not(:has([aria-label=分组名称])) button { grid-column: 3; grid-row: 2; }
  .clauses:not(:has([aria-label=分组名称])) [aria-label=筛选字段] { grid-column: 2 / -1; }
  .dates label:has(input) { grid-column: 1 / -1; grid-template-columns: 84px minmax(0, 1fr); align-items: center; }
  .dates label:has(select) { display: block; font-size: 0; }
  .dates label select { font-size: 16px; }
  .dates input { appearance: none; }
  .chips .plain { min-height: 44px; }
}
@media (max-width: 389px) {
  .dates label:has(input) { grid-template-columns: 1fr; }
  .dates input { padding-inline: 6px; }
}
</style>
