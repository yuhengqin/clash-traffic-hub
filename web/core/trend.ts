import type { Bounds, GroupedTrend, PlotPoint, Point, Series } from "./models.ts"
import { formatDateTime, formatShortTime } from "./utils.ts"

export const intervals: Record<number, string> = { 60000: "1 分钟", 300000: "5 分钟", 3600000: "1 小时", 86400000: "1 天", 604800000: "1 周" }
export const plottable = (point?: PlotPoint) => !!point && !point.future && !point.archivedOnly

/** 总量和各组必须来自同一响应、同一组刻度。缺失的组不能当作零。 */
export function readTrend(result: Point[] | GroupedTrend, grouped: boolean): GroupedTrend {
  const valid = (points: Point[]) => Array.isArray(points) && points.length && points.every(p =>
    p && Number.isFinite(p.timestamp) && Number.isFinite(p.upload) && Number.isFinite(p.download))
  if (Array.isArray(result)) {
    if (!grouped && valid(result)) return { points: result, series: [] }
  } else if (grouped && result && valid(result.points) && Array.isArray(result.series) &&
    result.series.every(g => g && typeof g.label === "string" && (g.label || g.other === true) &&
      valid(g.points) && g.points.length === result.points.length &&
      g.points.every((p, i) => p.timestamp === result.points[i].timestamp))) return result
  throw new Error("趋势数据格式有误")
}

/** 峰值保留已记录的流量，均值只在所有已结束的完整时段均可比较时提供。 */
export function trendStats(points: PlotPoint[], key: Series, bucket: number) {
  let peakPoint: PlotPoint | null = null
  let bytes = 0, count = 0, complete = true
  for (const p of points) {
    if (p.future || p.inProgress) continue
    if (p.archived || p.coverage !== "observed") complete = false
    if (!plottable(p)) continue
    if (p[key] && (!peakPoint || p[key] > peakPoint[key])) peakPoint = p
    if (p.endExclusive - p.timestamp === bucket) {
      bytes += p[key]
      count++
    }
  }
  return { peakPoint, averageBytesPerBucket: complete && count ? bytes / count : null }
}

export function bucketLabel({ timestamp, endExclusive }: Pick<PlotPoint, "timestamp" | "endExclusive">, utc: boolean) {
  const date = (t: number) => utc ? new Date(t).toISOString().slice(0, 16).replace("T", " ") : formatDateTime(t)
  const from = date(timestamp), to = date(endExclusive)
  if (from.endsWith("00:00") && to.endsWith("00:00")) {
    const last = date(endExclusive - 1).slice(0, 10)
    const first = from.slice(0, 10)
    return (first === last ? first : first + " 至 " + last) + (utc ? " UTC" : "")
  }
  const end = from.slice(0, 10) === to.slice(0, 10) ? to.slice(11) : to
  return from + "–" + end + (utc ? " UTC" : "")
}

/** 标签优先落在整点、半点或自然日，刻度密度与实际统计粒度分开。 */
export function tickInterval(count: number, bucket: number, width: number) {
  const perTick = bucket < 86400000 && count * bucket > 86400000 ? 100 : 64
  const min = Math.max(bucket, count * bucket * perTick / Math.max(width, 1))
  return [1, 2, 5, 10, 15, 30, 60, 120, 180, 240, 360, 720, 1440, 2880, 4320, 7200, 10080, 20160, 43200]
    .map(m => m * 60000).find(ms => ms >= min) ?? Math.ceil(min / 86400000) * 86400000
}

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
export function verticalScale(maximum: number, divisions = 3) {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"]
  let index = 0
  while (maximum >= 1024 ** (index + 1) && index < units.length - 1) index++
  const unit = 1024 ** index
  const raw = Math.max(1, maximum / divisions) / unit
  const base = 10 ** Math.floor(Math.log10(raw))
  const step = ([1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find(v => v * base >= raw) ?? 10) * base
  const interval = (index ? step : Math.ceil(step)) * unit
  return {
    interval, max: Math.max(1, Math.ceil(maximum / interval)) * interval,
    formatter: (n: number) => n ? Number((n / unit).toFixed(2)) + " " + units[index] : "0",
  }
}
