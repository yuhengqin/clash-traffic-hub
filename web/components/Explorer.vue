<script setup lang="ts">
import { computed, nextTick, ref, watch, onUnmounted } from "vue"
import { NDropdown, NInput, NPopover } from "naive-ui"
import {
  IconArrowLeft, IconArrowNarrowDown, IconArrowNarrowUp, IconChevronRight, IconDevices,
  IconFilter, IconInfoCircle, IconRoute, IconSearch, IconSortAscending, IconSortDescending,
  IconTerminal2, IconWorld, IconX,
} from "@tabler/icons-vue"
import { dimensions, getDirectPolicySummary, layer, metrics, setInteractiveRegion, state } from "../core/store.ts"
import { useNavigation } from "../core/navigation.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"
import { byDevice, primaryName, primaryTitle, secondaryName, secondaryTitle } from "../core/labels.ts"
import type { Series } from "../core/models.ts"
import Connections from "./Connections.vue"
import CopyText from "./CopyText.vue"

const pageSize = 50
const { analysis, filters, runtime, data, settings } = state
const panel = ref<HTMLElement>()
const { enter, back } = useNavigation(panel)
const icons = { device: IconDevices, process: IconTerminal2, host: IconWorld, outbound: IconRoute, rule: IconFilter }
const columns = { upload: "上传", download: "下载", total: "总量" }
const title = computed(() => layer.value === "ranking" ? primaryTitle.value
  : layer.value === "secondary" ? secondaryTitle.value : "连接明细")
const itemLabel = computed(() => layer.value === "ranking" ? dimensions[analysis.dimension] : secondaryTitle.value)
const name = computed(() => layer.value === "ranking" ? primaryName : secondaryName)
const rowIcon = computed(() => layer.value === "ranking" ? icons[analysis.dimension] : byDevice.value ? IconDevices : IconWorld)
const drillable = computed(() => layer.value === "ranking" || filters.mode === "detail")
const copyable = computed(() => layer.value === "ranking" ? ["process", "host"].includes(analysis.dimension) : !byDevice.value)
const list = computed(() => layer.value === "ranking" ? state.lists.primary : state.lists.secondary)
const page = computed(() => layer.value === "details" ? state.lists.detail : list.value)
const rows = computed(() => layer.value === "ranking" ? data.ranking : data.secondary)
const total = computed(() => rows.value.reduce((sum, row) => sum + row.total, 0))
const search = ref<InstanceType<typeof NInput>>()
const searchOpen = ref(false)
const policyOpen = ref(false)
const term = computed(() => list.value.search.trim().toLowerCase())
const matches = computed(() => {
  if (layer.value === "details") return []
  const { sort, order } = list.value
  const subset = term.value ? rows.value.filter(row =>
    [row.label, name.value(row.label)].some(text => text.toLowerCase().includes(term.value))) : rows.value.slice()
  return subset.sort((a, b) => order === "desc" ? b[sort] - a[sort] : a[sort] - b[sort])
})
const length = computed(() => layer.value === "details" ? data.details.length : matches.value.length)
const last = computed(() => Math.max(0, Math.ceil(length.value / pageSize) - 1))
const start = computed(() => page.value.page * pageSize)
const records = computed(() => matches.value.slice(start.value, start.value + pageSize).map(row => {
  const text = name.value(row.label)
  const index = term.value ? text.toLowerCase().indexOf(term.value) : -1
  return { ...row, labelText: text, index }
}))
const sortOptions = (Object.keys(columns) as Series[]).flatMap(key => [
  { label: columns[key] + "从高到低", key: key + "-desc" },
  { label: columns[key] + "从低到高", key: key + "-asc" },
])
const empty = computed(() => {
  if (runtime.errors[layer.value]) return "读取失败，请刷新重试"
  if (runtime.loading) return "正在读取…"
  if (runtime.errors.trend && filters.mode === "detail") return "趋势读取失败，无法确认明细是否已过期。"
  if (metrics.value.archivedOnly && filters.mode === "detail") return "明细已过期，请切换到汇总查看"
  if (layer.value === "details") return "当前时段没有匹配的连接明细。请返回查看其他关联项或调整时间范围。"
  if (rows.value.length) return "没有匹配的结果，请修改搜索内容"
  return layer.value === "ranking" ? "当前范围没有可用排行" : "当前范围没有关联记录"
})

function sortBy(key: Series, order?: "asc" | "desc") {
  const current = list.value
  current.order = order ?? (current.sort === key && current.order === "desc" ? "asc" : "desc")
  current.sort = key
  current.page = 0
}
function chooseSort(value: string) {
  const [key, order] = value.split("-")
  sortBy(key as Series, order as "asc" | "desc")
}
function updateSearch(text: string) {
  list.value.search = text
  list.value.page = 0
}
async function toggleSearch() {
  searchOpen.value = !searchOpen.value
  if (!searchOpen.value) return updateSearch("")
  await nextTick()
  search.value?.focus()
}
function changePage(delta: number) {
  page.value.page += delta
  panel.value?.scrollIntoView({ block: "start" })
}
async function navigateRows(event: KeyboardEvent) {
  if (!["ArrowUp", "ArrowDown"].includes(event.key)) return
  const buttons = () => [...panel.value!.querySelectorAll<HTMLButtonElement>("button[data-label]")]
  const index = buttons().indexOf(event.target as HTMLButtonElement)
  if (index < 0) return
  event.preventDefault()
  const delta = event.key === "ArrowDown" ? 1 : -1
  const next = buttons()[index + delta]
  if (next) return next.focus()
  const target = page.value.page + delta
  if (target < 0 || target > last.value) return
  page.value.page = target
  await nextTick()
  buttons().at(delta > 0 ? 0 : -1)?.focus()
}

let hovering = false
function lock(mouse?: boolean) {
  if (mouse !== undefined) hovering = mouse
  const active = document.activeElement
  const focused = active && panel.value?.contains(active) && active.matches("input,select,:focus-visible,.copy")
  setInteractiveRegion(layer.value, hovering || !!focused)
}
watch(layer, (_, previous) => {
  setInteractiveRegion(previous, false)
  hovering = searchOpen.value = false
})
watch([last, () => runtime.loading], () => {
  if (!runtime.loading && page.value.page > last.value) page.value.page = last.value
})
onUnmounted(() => setInteractiveRegion(layer.value, false))
</script>

<template>
  <section ref="panel" class="explorer" :data-layer="layer" :aria-label="title"
    @focusin="lock()" @focusout="nextTick(() => lock())" @keydown="navigateRows"
    @pointerleave="lock(false)">
    <div v-if="analysis.focus" class="breadcrumb row">
      <button class="plain back" @click="back()"><IconArrowLeft />{{ layer === "details" ? "返回分布" : "返回排行" }}</button>
      <button v-if="layer === 'details'" class="link" @click="back(2)">{{ primaryTitle }}</button>
      <span>{{ primaryName(analysis.focus) }}</span>
      <template v-if="analysis.secondary"><IconChevronRight /><span>{{ secondaryName(analysis.secondary) }}</span></template>
    </div>
    <div class="table-title row" :class="{ searching: searchOpen || term }">
      <h2>{{ title }}</h2>
      <NPopover v-model:show="policyOpen" trigger="click" placement="bottom-start" :show-arrow="false">
        <template #trigger>
          <button class="plain policy" aria-label="查看统计范围" title="查看统计范围" :aria-expanded="policyOpen" @keydown.esc="policyOpen = false"><IconInfoCircle /></button>
        </template>
        <div class="policy-body">
          <p>域名分组{{ settings.domainGroupingEnabled ? "已开" : "已关" }}</p>
          <p>{{ getDirectPolicySummary() }}</p>
          <p>{{ metrics.countCard.note }}</p>
        </div>
      </NPopover>
      <template v-if="layer !== 'details'">
        <NInput ref="search" clearable class="search" :value="list.search" :placeholder="'搜索' + itemLabel"
          :input-props="{ 'aria-label': '搜索' + itemLabel, id: layer + 'Search' }"
          @update:value="updateSearch" @keydown.esc="updateSearch('')">
          <template #prefix><IconSearch /></template>
        </NInput>
        <button class="plain mobile search-toggle" :aria-label="searchOpen || term ? '关闭搜索' : '搜索' + itemLabel"
          @click="term && !searchOpen ? updateSearch('') : toggleSearch()">
          <IconX v-if="searchOpen || term" /><IconSearch v-else />
        </button>
        <NDropdown trigger="click" :options="sortOptions" :value="list.sort + '-' + list.order" @select="chooseSort">
          <button class="plain sort" aria-label="选择排序方式">
            <IconSortDescending v-if="list.order === 'desc'" /><IconSortAscending v-else />{{ columns[list.sort] }}
          </button>
        </NDropdown>
      </template>
    </div>
    <p v-if="analysis.dimension === 'rule' && layer === 'ranking'" class="rule-note muted">
      占比按已识别规则流量计算。未提供规则的流量仍计入顶部指标。
    </p>
    <div v-if="!length" class="empty" role="status">
      {{ empty }}
      <button v-if="!runtime.loading && layer !== 'details' && term" class="link" @click="updateSearch('')">清除搜索</button>
      <button v-if="!runtime.loading && layer === 'details'" class="link" @click="back()">返回分布</button>
    </div>
    <Connections v-else-if="layer === 'details'" :rows="data.details.slice(start, start + pageSize)"
      @pointerover="($event: PointerEvent) => { if ($event.pointerType === 'mouse') lock(true) }" />
    <table v-else class="traffic-table" :aria-label="title" :class="{ drillable }"
      @pointerenter="$event.pointerType === 'mouse' && lock(true)" @pointerleave="lock(false)">
      <thead>
        <tr>
          <th scope="col">{{ itemLabel }}</th>
          <th v-for="(label,key) in columns" :key :class="key" scope="col"
            :aria-sort="list.sort === key ? (list.order === 'asc' ? 'ascending' : 'descending') : undefined">
            <button class="plain" :data-sort="key" @click="sortBy(key)">
              {{ label }}<template v-if="list.sort === key"><IconArrowNarrowDown v-if="list.order === 'desc'" /><IconArrowNarrowUp v-else /></template>
            </button>
          </th>
          <th scope="col" class="share">流量占比</th><th v-if="drillable" aria-label="查看下一级"></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in records" :key="row.label" @click="enter(row.label)">
          <th scope="row">
            <CopyText :text="row.labelText" :label="itemLabel" :disabled="!copyable || row.label === 'Unknown'">
              <component :is="drillable ? 'button' : 'span'" class="plain name" :data-label="row.label" :title="row.labelText">
                <component :is="rowIcon" aria-hidden="true" />
                <span v-if="row.index < 0">{{ row.labelText }}</span>
                <span v-else>{{ row.labelText.slice(0,row.index) }}<mark>{{ row.labelText.slice(row.index,row.index + term.length) }}</mark>{{ row.labelText.slice(row.index + term.length) }}</span>
              </component>
            </CopyText>
            <span class="mobile bytes">上传 {{ formatBytes(row.upload) }}　下载 {{ formatBytes(row.download) }}</span>
          </th>
          <td class="upload">{{ formatBytes(row.upload) }}</td>
          <td class="download">{{ formatBytes(row.download) }}</td>
          <td class="total" :aria-label="'总量 ' + formatBytes(row.total)"><strong>{{ formatBytes(row.total) }}</strong></td>
          <td class="share" :aria-label="'流量占比 ' + formatPercent(row.total, total)">
            <div class="row">
              <span class="track"><i :style="{ width: (total ? row.total / total * 100 : 0) + '%' }"></i></span>
              <span>{{ formatPercent(row.total, total) }}</span>
            </div>
          </td>
          <td v-if="drillable"><IconChevronRight aria-hidden="true" /></td>
        </tr>
      </tbody>
    </table>
    <nav v-if="last" class="pager row" aria-label="列表分页">
      <button class="plain" :disabled="!page.page" @click="changePage(-1)">上一页</button>
      {{ start + 1 }}–{{ Math.min(length, start + pageSize) }} / {{ length }}
      <button class="plain" :disabled="page.page >= last" @click="changePage(1)">下一页</button>
    </nav>
  </section>
</template>
