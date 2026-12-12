import type { Bounds, PlotPoint } from "./models.ts"
import { formatDateTime, formatShortTime } from "./utils.ts"

export const intervals: Record<number, string> = { 60000: "1 分钟", 300000: "5 分钟", 3600000: "1 小时", 86400000: "1 天" }
export const plottable = (point?: PlotPoint) => !!point && !point.future && !point.archivedOnly

export function tick(timestamp: number, bucket: number) {
  if (bucket < 3600000) return formatShortTime(timestamp)
  return formatDateTime(timestamp).slice(5, bucket === 3600000 ? 16 : 10)
}

/** 日桶按实际边界放大，短桶以有效部分的中心定位，保留原始分钟边界。 */
export function around(point: PlotPoint, { start, endExclusive }: Bounds, now = Date.now()): Bounds {
  if (point.endExclusive - point.timestamp > 3600000) {
    return { start: Math.max(start, point.timestamp), endExclusive: Math.min(endExclusive, point.endExclusive) }
  }
  const span = endExclusive - start
  const duration = Math.min(span, span > 3600000 ? 3600000 : span > 900000 ? 900000 : 60000)
  const center = (point.timestamp + Math.min(now, point.endExclusive)) / 2
  const from = Math.min(Math.max(Math.floor((center - duration / 2) / 60000) * 60000, start), endExclusive - duration)
  return { start: from, endExclusive: from + duration }
}

/** 一张图统一纵轴单位，刻度按易比较的数值取整，底层数据仍保留字节精度。 */
export function verticalScale(maximum: number) {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"]
  let index = 0
  while (maximum >= 1024 ** (index + 1) && index < units.length - 1) index++
  const unit = 1024 ** index
  const raw = Math.max(1, maximum / 3) / unit
  const base = 10 ** Math.floor(Math.log10(raw))
  const step = ([1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find(v => v * base >= raw) ?? 10) * base
  const interval = (index ? step : Math.ceil(step)) * unit
  return {
    interval, max: Math.max(1, Math.ceil(maximum / interval)) * interval,
    formatter: (n: number) => n ? Number((n / unit).toFixed(2)) + " " + units[index] : "0",
  }
}
