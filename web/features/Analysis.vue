<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, shallowRef, toRefs, watch } from "vue"
import { NButton } from "naive-ui"
import { IconX } from "@tabler/icons-vue"
import { page, pageReady } from "../core/pages.ts"
import { visit } from "../core/navigation.ts"
import RecentUsage from "../components/RecentUsage.vue"
import UsageCalendar from "../components/UsageCalendar.vue"
import SavedConditions from "../components/SavedConditions.vue"
import QueryResults from "../components/QueryResults.vue"
import { createApiClient, isAbortError } from "../core/api.ts"
import { deviceName } from "../core/labels.ts"
import { localDay, moveDay } from "../core/rangePicker.ts"
import { formatInputDateTime, localZone } from "../core/utils.ts"
import { state } from "../core/store.ts"
import { fields, routeTypes, newQuery, dayMS, completeMinute, parseValues, utcDate,
  type Field, type Rank, type Finding, type Result, type Report } from "../core/explore.ts"
import type { Point } from "../core/models.ts"

const view = page.value
const tab = view.name
const query = tab === "explore" ? view.query! : reactive(newQuery(view.device, 0, 0))
const { start, end, compare, terms, groups } = toRefs(query)
const device = computed({
  get: () => tab === "explore" ? query.device : view.device,
  set: value => { if (tab === "explore") query.device = value; else view.device = value },
})
const client = createApiClient(() => device.value)
const from = ref(formatInputDateTime(start.value)), to = ref(formatInputDateTime(end.value))
const dirty = computed(() => from.value !== formatInputDateTime(start.value) || to.value !== formatInputDateTime(end.value))
const field = ref<Field>("process"), entry = ref(""), mode = ref("include"), alias = ref("")
const loading = ref(false), error = ref(""), invalid = ref("")
const output = shallowRef<Result>(), report = shallowRef<Report>(), days = shallowRef<Point[]>()
const suggestions = computed(() => {
  const key = field.value === "hostExact" ? "host" : field.value
  if (!output.value || key === "node" || key === "sourceIP" || key === "route") return []
  return output.value.ranks[key].map(r => r.label).filter(label => !groups.value.some(g => g.name === label && g.field === key)
    && (key !== "provider" || label !== "Unknown" && !label.includes(" → ")))
})
const currentMonth = ref("")
const moveMonth = (n: number) => { view.calendarMonth = moveDay(view.calendarMonth || currentMonth.value, 0, n) }
let revision = 0
async function load() {
  const current = ++revision
  loading.value = true
  error.value = ""
  try {
    const stop = completeMinute()
    if (tab === "calendar") {
      const today = (view.calendarUTC ? utcDate : localDay)(stop - 1)
      currentMonth.value = today.slice(0, 8) + "01"
      const midnight = (d: string) => Date.parse(d + (view.calendarUTC ? "T00:00Z" : "T00:00"))
      const start = midnight(view.calendarMonth || moveDay(today, -55))
      const end = Math.min(stop, view.calendarMonth ? midnight(moveDay(view.calendarMonth, 0, 1)) : stop)
      days.value = start >= end ? [] : await client.read<Point[]>("analysis", "traffic/trend", {
        start, end: end - 1, bucket: dayMS, calendar: 1, zone: view.calendarUTC ? "UTC" : localZone,
      })
    } else if (tab === "report") {
      report.value = await client.read<Report>("analysis", "traffic/insights", view.period ? { period: view.period, zone: localZone } : {})
    } else {
      if (start.value >= end.value) {
        error.value = "所选范围内还没有已结束的分钟，请调整时段。"
        return
      }
      const spec = JSON.stringify({ conditions: terms.value, groups: groups.value, compare: compare.value })
      output.value = await client.read<Result>("analysis", "traffic/explore", { start: start.value, end: end.value - 1, spec, zone: localZone })
    }
  } catch (e) {
    if (current === revision && !isAbortError(e)) error.value = e instanceof Error ? e.message : "无法加载统计，请重试。"
  } finally {
    if (current === revision) { loading.value = false; pageReady() }
  }
}
watch([device, start, end, compare, terms, groups, () => view.calendarMonth, () => view.calendarUTC, () => view.period], load, { immediate: true, deep: true })
onUnmounted(() => { revision++; client.abort("analysis") })
watch([field, mode], () => {
  if (mode.value === "group" && field.value !== "host" && field.value !== "process") field.value = "process"
  invalid.value = ""
  entry.value = field.value === "route" ? "proxy" : ""
})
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
  visit("explore", typeof at === "number" ? "day-" + at : "finding-" + at.device + "-" + at.kind + "-" + at.start, at)
}
function focusCondition() {
  nextTick(() => document.getElementById("conditionMode")?.focus({ preventScroll: true }))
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
function exportResult() {
  if (!output.value || dirty.value || loading.value || error.value) return
  const file = { zone: localZone, query, limits: { paths: 20, rowsPerRank: 100 }, result: output.value }
  const url = URL.createObjectURL(new Blob([JSON.stringify(file, null, 2)], { type: "application/json" }))
  const a = document.createElement("a")
  a.href = url
  a.download = "traffic-" + localDay(start.value) + ".json"
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
function clear() {
  focusCondition()
  terms.value = []; groups.value = []; invalid.value = ""; mode.value = "include"; field.value = "process"; entry.value = ""; alias.value = ""
}
</script>

<template>
  <div class="analysis-page">
    <div class="tools row">
      <button v-if="tab !== 'calendar'" class="link" id="calendarBtn" @click="visit('calendar', 'calendarBtn')">流量日历</button>
      <select v-if="tab === 'report'" aria-label="洞察时段" :value="view.period || ''" @change="view.period = ($event.target as HTMLSelectElement).value as typeof view.period">
        <option value="">最近 60 分钟</option><option value="today">今天</option><option value="7d">近 7 天</option>
      </select>
      <select v-model="device" aria-label="分析设备">
        <option value="all">全部设备</option>
        <option v-for="d in state.data.devices" :key="d.deviceId" :value="d.deviceId">{{ deviceName(d.deviceId) }}</option>
      </select>
      <template v-if="tab === 'calendar'">
        <button class="link" :aria-pressed="!view.calendarMonth" @click="view.calendarMonth = undefined">近八周</button>
        <button class="link" @click="moveMonth(-1)" :disabled="!!view.calendarMonth && view.calendarMonth <= moveDay(currentMonth, 0, -48)">上个月</button>
        <button class="link" @click="view.calendarMonth = currentMonth">本月</button>
        <button class="link" :disabled="!view.calendarMonth || view.calendarMonth >= currentMonth" @click="moveMonth(1)">下个月</button>
        <label class="row"><input type="checkbox" v-model="view.calendarUTC" />按 UTC 日</label>
      </template>
      <button class="link" :disabled="loading" @click="load">刷新</button>
      <button v-if="tab === 'explore'" class="link" :disabled="dirty || loading || !!error || !output"
        title="含已应用条件、各维度前 100 项及前 20 条路径" @click="exportResult">导出 JSON</button>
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
      <SavedConditions :query :ready="!!output && !loading && !error" @apply="value => { Object.assign(query, value); invalid = '' }" />
      <form class="clauses" @submit.prevent="add">
        <select id="conditionMode" v-model="mode" aria-label="筛选方式">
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
        <button class="plain" v-for="(c,i) in terms" :key="'t'+i" @click="terms.splice(i,1); focusCondition()" title="移除此条件">
          {{ c.exclude ? "排除" : "" }}{{ fields[c.field] }} · {{ c.field === "route" ? routeTypes[c.values[0]] : c.values.join("、") }}<IconX />
        </button>
        <button class="plain" v-for="(g,i) in groups" :key="'g'+i" @click="groups.splice(i,1); focusCondition()" title="移除此分组">
          {{ g.name }} · {{ g.values.join("、") }}<IconX />
        </button>
        <button class="link" @click="clear">清空条件</button>
      </div>
      <p v-else class="muted">单项内匹配任意值，多项需同时匹配。分组只合并显示。点击排行可继续筛选。</p>
      <p v-if="invalid" class="error" role="alert">{{ invalid }}</p>
    </template>
    <p v-if="loading" class="empty" role="status">正在读取流量…</p>
    <div v-else-if="error" class="notice error" role="alert">{{ error }}<button class="link" @click="load">重试</button></div>
    <QueryResults v-else-if="tab === 'explore' && output" :data="output" v-model:rank="query.rank" :groups @refine="refine" />
    <UsageCalendar v-else-if="tab === 'calendar' && days" :days :month="view.calendarMonth" :utc="view.calendarUTC" @inspect="inspect" />
    <RecentUsage v-else-if="tab === 'report' && report" :report @inspect="inspect" />
  </div>
</template>
<style scoped>
.tools, .chips { flex-wrap: wrap; }
.tools { gap: 10px; padding-bottom: 14px; margin-bottom: 14px; border-bottom: 1px solid var(--line); }
.tools select { width: auto; max-width: 230px; }
.tools select { margin-left: auto; }
.chips .plain { background: var(--tint); color: var(--accent); }
.dates, .clauses { display: grid; align-items: end; gap: 8px; grid-template-columns: 1fr 1fr .65fr auto; margin-block: 10px; }
.dates label { display: grid; gap: 4px; min-width: 0; font-size: 13px; color: var(--muted); }
.clauses { grid-template-columns: 115px 125px 1fr auto; }
.clauses:has([aria-label=分组名称]) { grid-template-columns: 100px 116px 1fr .7fr auto; }
.chips .plain { min-height: 30px; text-align: left; overflow-wrap: anywhere; white-space: normal; }
.chips svg { width: 14px; height: 14px; }
.error { color: var(--danger); margin-top: 8px; }
@media (max-width: 730px) {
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
