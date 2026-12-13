import type { PlotPoint, Series } from "./models.ts"
import { plottable } from "./trend.ts"
import { formatDateTime } from "./utils.ts"

export interface TrendGroup {
  label: string
  name: string
  points: PlotPoint[]
  other?: boolean
}

/** 颜色按标识分配，排行重排和单项聚焦都不改变配色。「其他」与同名真实项分开。 */
export function groupSeries(groups: TrendGroup[], timeline: PlotPoint[]) {
  const labels = groups.filter(g => !g.other).map(g => g.label).sort()
  return groups.map(group => ({
    ...group,
    id: group.other ? "other" : "group:" + group.label,
    color: group.other ? "muted" : "group-" + labels.indexOf(group.label) % 8,
    points: group.points.filter((_, i) => !timeline[i].future),
  }))
}

/** 折线取每个刻度最高的一条定位峰值，柱高只合计图中可定位的部分。 */
export function groupRows(groups: TrendGroup[], measure: Series, stacked: boolean): PlotPoint[] {
  if (groups.length < 2) return groups[0]?.points ?? []
  return groups[0].points.map((first, i) => {
    let highest: PlotPoint | undefined
    let upload = 0, download = 0, complete = true
    for (const group of groups) {
      const p = group.points[i]
      if (!plottable(p) || p.coverage !== "observed" || p.archived) complete = false
      if (!plottable(p)) continue
      if (!highest || p[measure] > highest[measure]) highest = p
      upload += p.upload
      download += p.download
    }
    if (!highest) return first
    return {
      ...highest,
      ...(stacked ? { upload, download, total: upload + download } : {}),
      coverage: complete ? "observed" : "partial",
    }
  })
}

/** 按实际落入选区的首末日期标周。右端是下一段的起点，不能把周一算进上一周。 */
export function weekLabel({ timestamp, endExclusive }: Pick<PlotPoint, "timestamp" | "endExclusive">, utc: boolean) {
  const date = (t: number) => (utc ? new Date(t).toISOString() : formatDateTime(t)).slice(5, 10)
  const from = date(timestamp), to = date(endExclusive - 1)
  return from === to ? from : from + "–" + to
}
