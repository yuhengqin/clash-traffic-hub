<script setup lang="ts">
import { computed, nextTick, ref, watch, onUnmounted } from "vue"
import { NPopover } from "naive-ui"
import {
  IconArrowLeft, IconArrowNarrowDown, IconChartLine, IconChevronRight, IconDevices,
  IconFilter, IconInfoCircle, IconRoute, IconSearch, IconSortAscending, IconSortDescending,
  IconTerminal2, IconWorld, IconX,
} from "@tabler/icons-vue"
import { compareLabel, dimensions, getDirectPolicySummary, groupTrend, layer, maxCompare, metrics, setInteractiveRegion, state } from "../core/store.ts"
import { refresh } from "../core/dashboard.ts"
import { useNavigation } from "../core/navigation.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"
import { byDevice, deviceName, primaryName, primaryTitle, secondaryName, secondaryTitle } from "../core/labels.ts"
import { groupSoftware, type RankedRow } from "../core/ranking.ts"
import type { Series } from "../core/models.ts"
import { deviceNotes, showDevices } from "../core/diagnostics.ts"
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
const drillable = computed(() => layer.value === "ranking" || (filters.mode === "detail" && filters.start >= runtime.minuteStart && !metrics.value.noDetails))
const copyable = computed(() => layer.value === "ranking" ? ["process", "host"].includes(analysis.dimension) : !byDevice.value)
const list = computed(() => layer.value === "ranking" ? state.lists.primary : state.lists.secondary)
const page = computed(() => layer.value === "details" ? state.lists.detail : list.value)
const rows = computed(() => layer.value === "ranking" ? data.ranking : data.secondary)
const canCompare = computed(() => !analysis.overview && layer.value === "ranking")
const selected = computed(() => state.lists.primary.selected ?? [])
async function toggleTrend() {
  const show = !analysis.groupBy
  groupTrend(show ? analysis.dimension : undefined)
  if (show) {
    await nextTick()
    const plot = document.getElementById("trendPanel")
    plot?.scrollIntoView({ block: "nearest" })
    plot?.querySelector("select")?.focus({ preventScroll: true })
  }
}
const applications = computed(() => layer.value === "ranking" && analysis.dimension === "process")
const hideMatch = computed(() => layer.value === "ranking" && analysis.dimension === "rule" && list.value.hideMatch)
const visibleRows = computed(() => hideMatch.value ? rows.value.filter(row => row.label.toLowerCase() !== "match") : rows.value)
const total = computed(() => visibleRows.value.reduce((sum, row) => sum + row.total, 0))
function toggleList(key: "grouped" | "hideMatch") {
  list.value[key] = !list.value[key]
  list.value.page = 0
  list.value.openGroup = undefined
}
function inspect(row: RankedRow) {
  if (!drillable.value) return
  if (row.processes) list.value.openGroup = list.value.openGroup === row.label ? undefined : row.label
  else enter(row.label)
}
const search = ref<HTMLInputElement>()
const searchButton = ref<HTMLButtonElement>()
const searchOpen = ref(false)
const direction = ref<"forward" | "backward" | "">("")
const policyOpen = ref(false)
const sortOpen = ref(false), sortTrigger = ref<HTMLButtonElement>()
watch(sortOpen, async open => {
  if (!open) return
  await nextTick()
  panel.value?.querySelector<HTMLButtonElement>('.sort-options [aria-pressed="true"]')?.focus({ preventScroll: true })
})
const term = computed(() => list.value.search.trim().toLowerCase())
// 搜索只筛选已排序的数组，连续输入时不反复对整份排行排序。
const ordered = computed<RankedRow[]>(() => {
  const { sort, order } = list.value
  const source = applications.value && list.value.grouped && !term.value ? groupSoftware(visibleRows.value) : visibleRows.value.slice()
  return source.sort((a, b) => order === "desc" ? b[sort] - a[sort] : a[sort] - b[sort])
})
const searchKeys = computed(() => {
  const devices = layer.value === "ranking" ? analysis.dimension === "device" : byDevice.value
  const display = name.value
  return ordered.value.map(row => (devices ? row.label + "\n" + display(row.label) : row.label).toLowerCase())
})
const matches = computed(() => {
  if (layer.value === "details") return []
  const keyword = term.value
  if (!keyword) return ordered.value
  const keys = searchKeys.value
  return ordered.value.filter((_, index) => keys[index].includes(keyword))
})
const matchedBytes = computed(() => matches.value.reduce((sum, row) => sum + row.total, 0))
const compact = computed(() => layer.value === "ranking" && !term.value &&
  ["process", "host"].includes(analysis.dimension) && ordered.value.length > 20)
const other = computed(() => {
  if (!compact.value || list.value.expanded) return null
  const tail = ordered.value.slice(20)
  const bytes = tail.reduce((n, item) => n + item.total, 0)
  return { count: tail.length, bytes, percent: formatPercent(bytes, total.value) }
})
const length = computed(() => layer.value === "details" ? data.details.length : other.value ? 20 : matches.value.length)
async function toggleAll() {
  const expand = !list.value.expanded
  list.value.expanded = expand
  list.value.page = 0
  await nextTick()
  const target = panel.value?.querySelector<HTMLElement>(expand ? "tbody tr:nth-child(21) button.name" : ".show-all")
  target?.focus()
}
const last = computed(() => Math.max(0, Math.ceil(length.value / pageSize) - 1))
const start = computed(() => page.value.page * pageSize)
const records = computed(() => matches.value.slice(start.value, Math.min(length.value, start.value + pageSize)).map(row => {
  const text = name.value(row.label)
  const index = term.value ? text.toLowerCase().indexOf(term.value) : -1
  const device = rowIcon.value === IconDevices && !runtime.catalogError ? deviceNotes.value.get(row.label) : undefined
  return { ...row, labelText: text, index, device }
}))
const sortOptions = (Object.keys(columns) as Series[]).flatMap(key => [
  { label: columns[key] + "从高到低", key: key + "-desc" },
  { label: columns[key] + "从低到高", key: key + "-asc" },
])
const pending = computed(() => runtime.pending.has(layer.value))
const failed = computed(() => runtime.errors[layer.value])
const empty = computed(() => {
  if (pending.value) return "正在读取" + title.value + "…"
  if (failed.value) return title.value + "读取失败"
  if (runtime.errors.trend && filters.mode === "detail") return "趋势读取失败，无法确认明细是否已过期。"
  if (metrics.value.unavailable && !rows.value.length) return metrics.value.expired ? "所选时段已超出保留期" : "所选时段没有可用的采样记录"
  if (layer.value === "details") return "当前时段没有匹配的连接明细。请返回查看其他关联项或调整时间范围。"
  if (hideMatch.value && rows.value.length && !visibleRows.value.length) return "所选时段只有兜底规则，取消隐藏可查看。"
  if (rows.value.length) return "当前列表中没有匹配的结果"
  return layer.value === "ranking" ? "所选时段暂无" + dimensions[analysis.dimension] + "记录" : "所选时段暂无关联记录"
})

function sortBy(key: Series, order?: "asc" | "desc") {
  const current = list.value
  current.order = order ?? (current.sort === key && current.order === "desc" ? "asc" : "desc")
  current.sort = key
  current.page = 0
}
function focusSort(event: KeyboardEvent) {
  const buttons = [...(event.currentTarget as HTMLElement).querySelectorAll("button")]
  const current = buttons.indexOf(document.activeElement as HTMLButtonElement)
  if (!buttons.length || !["ArrowDown", "ArrowUp"].includes(event.key)) return
  event.preventDefault()
  buttons[(current + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length].focus()
}
function chooseSort(value: string) {
  const [key, order] = value.split("-")
  sortBy(key as Series, order as "asc" | "desc")
  sortOpen.value = false
  sortTrigger.value?.focus()
}
function updateSearch(text: string) {
  list.value.search = text
  list.value.page = 0
}
async function toggleSearch() {
  if (list.value.search) return clearSearch()
  if (searchOpen.value) {
    searchOpen.value = false
    await nextTick()
    searchButton.value?.focus({ preventScroll: true })
    return
  }
  searchOpen.value = true
  await nextTick()
  search.value?.focus()
}
function clearSearch() {
  updateSearch("")
  search.value?.focus()
}
function escapeSearch() {
  if (list.value.search) clearSearch()
  else if (searchOpen.value) toggleSearch()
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
watch(layer, (current, previous) => {
  direction.value = current === "ranking" || previous === "details" ? "backward" : "forward"
  setInteractiveRegion(previous, false)
  hovering = false
  searchOpen.value = current !== "details" && !!list.value.search
})
watch(() => state.lists.primary, () => { searchOpen.value = !!list.value.search })
watch(() => runtime.revision, () => { direction.value = "" }, { flush: "sync" })
watch([last, () => runtime.loading], () => {
  if (!runtime.loading && page.value.page > last.value) page.value.page = last.value
})
onUnmounted(() => setInteractiveRegion(layer.value, false))
</script>

<template>
  <section ref="panel" class="explorer" :data-layer="layer" :aria-label="title" :aria-busy="pending" :class="direction"
    @focusin="lock()" @focusout="nextTick(() => lock())" @keydown="navigateRows"
    @pointerleave="lock(false)">
    <div v-if="analysis.focus" class="breadcrumb row arrive">
      <button class="plain back" @click="back()"><IconArrowLeft />{{ layer === "details" ? "返回分布" : "返回排行" }}</button>
      <button v-if="layer === 'details'" class="link" @click="back(2)">{{ primaryTitle }}</button>
      <span>{{ primaryName(analysis.focus) }}</span>
      <template v-if="analysis.secondary"><IconChevronRight /><span>{{ secondaryName(analysis.secondary) }}</span></template>
    </div>
    <div class="table-title row" :class="{ searching: searchOpen || term }">
      <h2 class="arrive" :key="title">{{ title }}</h2>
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
      <button v-if="canCompare" class="plain compare-button" :aria-expanded="!!analysis.groupBy" @click="toggleTrend">
        <IconChartLine />{{ analysis.groupBy ? '收起趋势' : '对比趋势' }}{{ selected.length ? ' (' + selected.length + ')' : '' }}
      </button>
      <button v-if="applications && rows.length > 1" class="plain desktop" :aria-pressed="!!list.grouped"
        @click="toggleList('grouped')">{{ list.grouped ? "按进程显示" : "按软件归组" }}</button>
      <template v-if="layer !== 'details' && (rows.length || term || searchOpen || pending)">
        <div class="search row">
          <IconSearch aria-hidden="true" />
          <input ref="search" :id="layer + 'Search'" :aria-label="'搜索' + itemLabel" :placeholder="'搜索' + itemLabel"
            :value="list.search" @input="updateSearch(($event.target as HTMLInputElement).value)"
            @keydown.esc="escapeSearch" @focus="searchOpen = true" />
          <button v-if="list.search" class="plain clear-query" aria-label="清除搜索内容" @mousedown.prevent @click.stop="clearSearch"><IconX /></button>
        </div>
        <button ref="searchButton" class="plain mobile search-toggle" :aria-label="list.search ? '清除搜索内容' : searchOpen ? '关闭搜索' : '搜索' + itemLabel"
          :aria-expanded="!!(searchOpen || term)" @click="toggleSearch">
          <IconX v-if="searchOpen || term" class="swap" /><IconSearch v-else class="swap" />
        </button>
        <NPopover v-if="rows.length > 1 || pending" v-model:show="sortOpen" placement="bottom-end" trigger="click" :show-arrow="false" :to="false">
          <template #trigger>
            <button ref="sortTrigger" class="plain sort" :aria-expanded="sortOpen" @keydown.esc="sortOpen = false" @keydown.down.prevent="sortOpen = true" :aria-label="'选择排序方式，当前按' + columns[list.sort] + (list.order === 'desc' ? '降序' : '升序')">
              <IconSortDescending v-if="list.order === 'desc'" class="swap" /><IconSortAscending v-else class="swap" />{{ columns[list.sort] }}
            </button>
          </template>
          <div class="sort-options" @keydown="focusSort" role="group" aria-label="排序方式" @keydown.esc="sortOpen = false; sortTrigger?.focus()">
            <button v-for="item in sortOptions" :key="item.key" class="plain" :aria-pressed="item.key === list.sort + '-' + list.order"
              @click="chooseSort(item.key)">{{ item.label }}</button>
          </div>
        </NPopover>
      </template>
    </div>
    <div v-if="canCompare && selected.length" class="chosen row">
      <span class="muted">已选 {{ selected.length }}/{{ maxCompare }}</span>
      <button v-for="label in selected" :key="label" class="plain" :aria-label="'移除 ' + name(label)" @click="compareLabel(label)">
        <span>{{ name(label) }}</span><IconX />
      </button>
      <button class="link" @click="compareLabel()">清空选择</button>
    </div>
    <p v-if="analysis.dimension === 'rule' && layer === 'ranking'" class="rule-note muted">
      <button class="link" v-if="hideMatch || rows.some(row => row.label.toLowerCase() === 'match')" :aria-pressed="!!hideMatch"
        @click="toggleList('hideMatch')">{{ hideMatch ? "显示兜底规则" : "隐藏兜底规则" }}</button>
      {{ hideMatch ? "已排除 match，按其余已识别规则的 " + formatBytes(total) + " 计算占比。顶部和趋势保持原范围。进入交叉分析可查看剩余规则。" : "占比按已识别规则流量计算。未提供规则的流量仍计入顶部指标。" }}
    </p>
    <p v-if="term && layer !== 'details' && !pending && !failed" class="list-summary muted" role="status">
      匹配 {{ matches.length }} / {{ ordered.length }} 项 · 合计 {{ formatBytes(matchedBytes) }} · 占列表 {{ formatPercent(matchedBytes, total) }}
    </p>
    <p v-if="applications && list.grouped" class="muted">按名称合并同名进程、常见别名和辅助进程。点击分组展开，搜索和趋势使用原进程名。</p>
    <div v-if="compact" class="list-summary row muted">
      <span>{{ other ? "前 20 项" : "全部" }} · 共 {{ ordered.length }} 项 · 合计 {{ formatBytes(total) }}</span>
      <button class="link show-all" :aria-expanded="!!list.expanded" @click="toggleAll">{{ other ? "查看全部" : "只看前 20 项" }}</button>
    </div>
    <div v-if="!length" class="empty" role="status" :class="{ pending }">
      {{ empty }}
      <button v-if="failed" class="link" :disabled="runtime.loading" @click="refresh()">重试{{ title }}</button>
      <button v-else-if="!pending && layer !== 'details' && term" class="link" @click="clearSearch">清除搜索</button>
      <button v-else-if="!pending && layer === 'details'" class="link" @click="back()">返回分布</button>
    </div>
    <Connections v-else-if="layer === 'details'" :rows="data.details.slice(start, start + pageSize)"
      @pointerover="($event: PointerEvent) => { if ($event.pointerType === 'mouse') lock(true) }" />
    <table v-else class="traffic-table" :aria-label="title" :class="{ drillable, comparable: canCompare, wide: rowIcon === IconWorld || rowIcon === IconRoute }"
      @pointerenter="$event.pointerType === 'mouse' && lock(true)" @pointerleave="lock(false)">
      <thead>
        <tr>
          <th scope="col" v-if="canCompare" class="choose">对比</th>
          <th scope="col" class="item">{{ itemLabel }}</th>
          <th v-for="(label,key) in columns" :key :class="key" scope="col"
            :aria-sort="list.sort === key ? (list.order === 'asc' ? 'ascending' : 'descending') : undefined">
            <button class="plain" :data-sort="key" @click="sortBy(key)">
              {{ label }}<IconArrowNarrowDown v-if="list.sort === key" :class="{ ascending: list.order === 'asc' }" />
            </button>
          </th>
          <th scope="col" class="share">流量占比</th><th v-if="drillable" aria-label="查看下一级"></th>
        </tr>
      </thead>
      <tbody :key="layer + analysis.dimension">
        <tr v-for="row in records" :key="row.label"
          v-memo="[row.labelText, row.upload, row.download, row.total, total, term, copyable, drillable, itemLabel, canCompare, selected, row.device, row.sources, row.processes, list.openGroup === row.label]"
          @click="inspect(row)">
          <td v-if="canCompare" class="choose" @click.stop>
            <label v-if="!row.processes"><input type="checkbox" :checked="selected.includes(row.label)" :aria-label="'对比 ' + row.labelText"
              :disabled="selected.length >= maxCompare && !selected.includes(row.label)" @change="compareLabel(row.label)" /></label>
          </td>
          <th scope="row" class="item" :class="{ 'device-item': row.device }">
            <CopyText :text="row.labelText" :label="itemLabel" :disabled="!!row.processes || !copyable || row.label === 'Unknown'">
              <component :is="drillable ? 'button' : 'span'" class="plain name" :data-label="row.label" :title="row.labelText" :aria-expanded="row.processes ? list.openGroup === row.label : undefined">
                <component :is="rowIcon" aria-hidden="true" />
                <span v-if="row.processes">{{ row.labelText }} · {{ row.processes.length }} 个进程</span>
                <span v-else-if="row.index < 0 && rowIcon === IconWorld"><template v-for="(part,i) in row.labelText.split('.')" :key="i"><template v-if="i">.<wbr /></template>{{ part }}</template></span>
                <span v-else-if="row.index < 0">{{ row.labelText }}</span>
                <span v-else>{{ row.labelText.slice(0,row.index) }}<mark>{{ row.labelText.slice(row.index,row.index + term.length) }}</mark>{{ row.labelText.slice(row.index + term.length) }}</span>
              </component>
            </CopyText>
            <div v-if="row.processes && list.openGroup === row.label" @click.stop>
              <div v-for="p in row.processes" :key="p.label" class="row">
                <input v-if="canCompare" type="checkbox" :checked="selected.includes(p.label)" :aria-label="'对比 ' + p.label"
                  :disabled="selected.length >= maxCompare && !selected.includes(p.label)" @change="compareLabel(p.label)" />
                <CopyText :text="p.label" label="进程">
                  <button class="link" :data-label="p.label" @click="enter(p.label)">{{ p.label }}</button>
                </CopyText>
                <small class="muted">{{ formatBytes(p.total) }}</small>
              </div>
            </div>
            <div v-if="row.sources?.length" class="source-lines muted desktop">
              <div v-for="(s,i) in row.sources" :key="i">{{ deviceName(s.device) }} · {{ s.providers?.join(" → ") || "未记录订阅" }} · {{ formatBytes(s.bytes) }}</div>
              <div v-if="(row.sourceCount ?? 0) > row.sources.length">共 {{ row.sourceCount }} 项，仅列前 10 项</div>
            </div>
            <template v-if="row.device">
              <button class="link device-state" :class="{ online: row.device.online, caution: row.device.issue }"
                @click.stop="showDevices">{{ row.device.status }}</button>
              <button class="link device-note desktop" @click.stop="showDevices">
                <span class="compact-note">{{ row.device.summary }}</span>
                <span v-if="row.device.coverage">近一小时采样 {{ row.device.coverage }}</span>
                <span v-if="row.device.last">{{ row.device.last }}</span>
              </button>
            </template>
            <span class="mobile bytes"><span>上传 {{ formatBytes(row.upload) }}</span><span>下载 {{ formatBytes(row.download) }}</span></span>
          </th>
          <td class="upload">{{ formatBytes(row.upload) }}</td>
          <td class="download">{{ formatBytes(row.download) }}</td>
          <td class="total" :aria-label="'总量 ' + formatBytes(row.total)"><strong>{{ formatBytes(row.total) }}</strong></td>
          <td class="share" :aria-label="'流量占比 ' + formatPercent(row.total, total)">
            <div class="row">
              <span class="track"><i :style="{ transform: 'scaleX(' + (total ? row.total / total : 0) + ')' }"></i></span>
              <span>{{ formatPercent(row.total, total) }}</span>
            </div>
          </td>
          <td v-if="drillable"><IconChevronRight aria-hidden="true" /></td>
        </tr>
      </tbody>
    </table>
    <button v-if="other" class="plain other" aria-expanded="false" @click="toggleAll">
      <span>其他 {{ other.count }} 项</span>
      <span>{{ formatBytes(other.bytes) }} · {{ other.percent }}</span>
      <IconChevronRight aria-hidden="true" />
    </button>
    <nav v-if="last" class="pager row" aria-label="列表分页">
      <button class="plain" :disabled="!page.page" @click="changePage(-1)">上一页</button>
      {{ start + 1 }}–{{ Math.min(length, start + pageSize) }} / {{ length }}
      <button class="plain" :disabled="page.page >= last" @click="changePage(1)">下一页</button>
    </nav>
  </section>
</template>
