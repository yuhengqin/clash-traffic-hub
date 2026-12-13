import type { Bounds } from "./models.ts"
import { inputRange } from "./store.ts"
import { formatInputDateTime, formatShortTime } from "./utils.ts"

export const localDay = (time: number) => formatInputDateTime(time).slice(0, 10)
const noon = (day: string) => new Date(day + "T12:00")

// 在本地日历上移动，换月时把 31 日等不存在的日期收回到目标月末。
export function moveDay(day: string, days: number, months = 0) {
  const date = noon(day)
  if (months) {
    const original = date.getDate()
    date.setMonth(date.getMonth() + months + 1, 0)
    date.setDate(Math.min(original, date.getDate()))
  }
  date.setDate(date.getDate() + days)
  return localDay(+date)
}

export const weekIndex = (day: string) => (noon(day).getDay() + 6) % 7

export function monthWeeks(cursor: string) {
  const first = cursor.slice(0, 8) + "01"
  const offset = weekIndex(first)
  const count = +moveDay(first, -1, 1).slice(-2)
  return Array.from({ length: Math.ceil((offset + count) / 7) }, (_, week) =>
    Array.from({ length: 7 }, (_, index) => moveDay(first, week * 7 + index - offset)))
}

// 次日本地零点是右开边界。夏令时切换日可能没有 00:00，也未必有 24 小时。
function wholeDays(start: string, end: string) {
  return { start: +new Date(start + "T00:00"), endExclusive: +new Date(moveDay(end, 1) + "T00:00") }
}

export function createDraft(bounds: Bounds, today: string) {
  const start = localDay(bounds.start)
  const last = localDay(bounds.endExclusive - 1)
  // 本周期可以延伸至下个重置日。只截短自定义草稿，预设仍由服务器的账期边界决定。
  const end = last > today ? today : last
  const days = wholeDays(start, end)
  const endExclusive = Math.min(bounds.endExclusive, days.endExclusive)
  return {
    start, end, startTime: formatShortTime(bounds.start), endTime: formatShortTime(endExclusive - 1),
    precise: bounds.start !== days.start || endExclusive !== days.endExclusive, pending: false,
  }
}

type Draft = ReturnType<typeof createDraft>
type Result = { bounds: Bounds; error?: never; field?: never } | { bounds?: never; error: string; field: "start" | "end" }

export function pickDay(draft: Draft, day: string) {
  if (!draft.pending || !draft.start) {
    draft.start = day
    draft.end = ""
    draft.pending = true
    return
  }
  if (day < draft.start) {
    draft.end = draft.start
    draft.start = day
  } else draft.end = day
  draft.pending = false
}

// 夏令时结束时同一分钟可能出现两次。保留未改动端点的实际时刻，避免重开后落入前一小时。
function minuteValue(local: string, original: number) {
  return formatInputDateTime(original) === local ? new Date(original).toISOString() : local
}

export function checkDraft(draft: Draft, today: string, original: Bounds): Result {
  for (const field of ["start", "end"] as const) {
    const day = draft[field]
    const name = field === "start" ? "开始" : "结束"
    if (!day || localDay(+noon(day)) !== day) return { field, error: "请选择有效的" + name + "日期" }
    if (day > today) return { field, error: name + "日期不能晚于今天" }
    if (draft.precise) {
      const stamp = day + "T" + draft[`${field}Time`]
      if (formatInputDateTime(+new Date(stamp)) !== stamp) return { field, error: "请选择有效的本地" + name + "时间" }
    }
  }
  let bounds: Bounds
  if (draft.precise) {
    const start = minuteValue(draft.start + "T" + draft.startTime, original.start)
    const end = minuteValue(draft.end + "T" + draft.endTime, original.endExclusive - 60000)
    if (+new Date(start) <= 0) return { field: "start", error: "开始时间过早" }
    if (+new Date(end) < +new Date(start)) return { field: "end", error: "结束时间不能早于开始时间" }
    bounds = inputRange(start, end)
  } else {
    if (draft.end < draft.start) return { field: "end", error: "结束日期不能早于开始日期" }
    bounds = wholeDays(draft.start, draft.end)
    if (bounds.start <= 0) return { field: "start", error: "开始日期过早" }
  }
  // 与看板查询 selectRange 的跨度上限一致。保留策略只用于提示可用精度。
  if (bounds.endExclusive - 1 - bounds.start > 1462 * 86400000) return { field: "end", error: "查询范围不能超过 1462 天" }
  return { bounds }
}
