import { computed, nextTick, ref, toRaw } from "vue"
import { analysisDevice, dimensions, state } from "./store.ts"
import { completeMinute, dayMS, newQuery, termsFor, type AnalysisTarget, type Query } from "./explore.ts"

const { filters, analysis, settings } = state
const titles = { dashboard: "", explore: "交叉分析", report: "用量洞察", calendar: "流量日历", plans: "套餐管理", editor: "添加套餐" }
type Screen = keyof typeof titles
export interface Page {
  name: Screen
  from: string
  device: string
  query?: Query
  previous: boolean
  editor?: number
  editing?: boolean
  calendarParent?: Screen
  period?: "today" | "7d" | ""
  calendarUTC?: boolean
  calendarMonth?: string
}
export const page = ref<Page>({ name: "dashboard", from: "", device: "", previous: false })
export const dashboard = computed(() => page.value.name === "dashboard")
export const pageTitle = computed(() => dashboard.value
  ? analysis.overview ? "概览" : dimensions[analysis.dimension] + "排行"
  : page.value.name === "editor" && page.value.editing ? "编辑套餐" : titles[page.value.name])

// 只传递能在联合筛选中精确表达的条件。未结束的分钟不能用其他时段替代。
function rankingQuery() {
  const { dimension, focus, secondary } = analysis
  const query = newQuery(analysisDevice(), filters.start, Math.min(filters.endExclusive, completeMinute()))
  if (filters.range === "1h") query.start = query.end - 3600000
  const exact = dimension === "host" && !settings.domainGroupingEnabled
  if (focus && dimension !== "device") {
    query.terms.push({ field: exact ? "hostExact" : dimension, values: [focus], exclude: false })
  }
  if (secondary) {
    if (exact) query.device = secondary
    else query.terms.push({ field: "hostExact", values: [secondary], exclude: false })
  }
  if (!focus && dimension === "rule" && state.lists.primary.hideMatch)
    query.terms.push({ field: "rule", values: [...new Set(["match", "unknown", ...state.data.ranking.filter(r => r.label.toLowerCase() === "match").map(r => r.label)])], exclude: true })
  return query
}

export function nextPage(name: Screen, item?: AnalysisTarget | number): Page {
  const old = page.value
  const next = { ...structuredClone(toRaw(old)), name, from: pageTitle.value }
  if (dashboard.value) next.device = analysisDevice()
  if (name === "calendar") {
    next.calendarParent = old.name
    if (old.name === "explore") next.device = old.query!.device
  }
  if (name === "explore") {
    if (typeof item === "number") {
      const date = new Date(item)
      const end = old.calendarUTC ? item + dayMS : +new Date(date.getFullYear(), date.getMonth(), date.getDate() + 1)
      next.query = newQuery(old.device, item, Math.min(end, completeMinute()))
    }
    else if (item) next.query = newQuery(item.device, item.start, item.end, termsFor(item))
    else next.query ??= rankingQuery()
  }
  return next
}

// 等待异步页面的内容排版完成再恢复位置。用户已开始交互则不再抢焦点。
let position: { top: number; control?: string } | undefined
export function locate(top: number, control?: string) { position = { top, control } }
export function cancelLocation() { position = undefined }
export async function pageReady() {
  const target = position
  if (!target) return
  await nextTick()
  if (target !== position) return
  position = undefined
  const button = target.control && document.getElementById(target.control)
  const el = button || document.getElementById("pageTitle")
  el?.focus({ preventScroll: true })
  window.scrollTo(0, target.top)
}
