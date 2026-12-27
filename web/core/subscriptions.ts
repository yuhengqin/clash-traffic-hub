export interface Rule {
  name: string
  active: boolean
  quotaBytes?: number
  allProxies?: boolean
  flClash?: boolean
  reading?: { at: number; usedBytes: number }
  include: string[]
  providers: string[]
  rates: Record<string, number>
}
export interface Subscription {
  id: number
  device?: string
  timeZone: string
  resetDay: number
  since: number
  changes: (Rule & { from: number })[]
}
export interface Book { revision: number; plans: Subscription[] }
export interface Source {
  name: string; device: string; fetched: number; updated?: number
  quotaBytes?: number; usedBytes?: number; expire?: number
}
export interface ProfileReport {
  usedBytes: number; quotaBytes: number; expire?: number; updated: number
}
export interface Sources { sources: Source[]; profiles?: Record<string, ProfileReport>; unavailable: boolean }
export interface ObservedDevice {
  device: string; bytes: number; unknownBytes: number; coverage: string; pending: boolean; interrupted: boolean
  nodes: { name: string; providers?: string[]; bytes: number }[]
  nodeCount: number
}
export interface ObservedUsage { start: number; until: number; inexact: boolean; devices: ObservedDevice[] }
interface ProfileCharge {
  status: "current" | "outside" | "stale" | "unavailable" | "mismatch" | "expires" | "inactive"
  report?: ProfileReport; forecast?: number; exhaustion?: number; dailyBudget?: number
}
interface ManualUsage {
  at: number; baseBytes: number; addedBytes: number; usedBytes: number; until: number; partial: boolean
  dailyBudget?: number; forecast?: number; exhaustion?: number
}
export interface Charge {
  lastSampleMinute?: number
  id: number; name: string; active: boolean; start: number; end: number; until: number; zone: string
  device?: string; flClash?: ProfileCharge; manual?: ManualUsage
  rawBytes: number; usedBytes: number; quotaBytes?: number; forecast?: number; exhaustion?: number; dailyBudget?: number
  pending: boolean; interrupted: boolean; inexact: boolean; historyGap: boolean; missingSourceBytes: number; coverage: string
  days: { start: number; bytes: number }[]
  top: Record<string, { name: string; bytes: number; device?: string; providers?: string[] }[]>
  reports?: Source[]
}

export function preferredZone(plans: Subscription[], device: string, fallback: string) {
  const sameDevice = device ? plans.filter(p => p.device === device) : []
  const zones = new Set((sameDevice.length ? sameDevice : plans).map(p => p.timeZone))
  return zones.size === 1 ? [...zones][0] : fallback
}

export function splitNames(value: string) {
  return [...new Set(value.split("\n").map(name => name.trim()).filter(Boolean))]
}

export function parseRates(value: string) {
  const rates = new Map<string, number>()
  for (const raw of value.split("\n")) {
    if (!raw.trim()) continue
    const i = raw.lastIndexOf("=")
    const name = raw.slice(0, i).trim()
    const rawRate = raw.slice(i + 1).trim()
    const rate = Math.round(Number(rawRate) * 1000)
    if (i < 1 || !name || rates.has(name) || !/^\d+(\.\d{1,3})?$/.test(rawRate) || rate < 1 || rate > 100000)
      throw new RangeError("每行请填写一个不重复的节点名、等号和 0.001 至 100 的倍率。")
    rates.set(name, rate)
  }
  return Object.fromEntries(rates)
}

export const usageKnown = (v: Charge) => v.usedBytes > 0 ||
  (!v.interrupted && !v.pending && v.coverage === "observed" && !v.missingSourceBytes && !v.inexact && !v.historyGap)

export function cycleDate(ms: number, zone: string) {
  return new Intl.DateTimeFormat("zh-CN", { timeZone: zone, year: "numeric", month: "short", day: "numeric" }).format(ms)
}

// 按已保存的 UTC 日分段生成累计折线。最后一个点用精确合计，避免逐日取整引入偏差。
export function projection(v: Charge) {
  if (v.interrupted || v.pending || !v.end || !usageKnown(v) || v.coverage !== "observed" || v.inexact || v.historyGap || v.missingSourceBytes) return
  const scale = Math.max(v.quotaBytes ?? 0, v.usedBytes, v.forecast ?? 0, 1)
  const x = (t: number) => 1000 * (Math.min(t, v.end) - v.start) / (v.end - v.start)
  const y = (n: number) => 144 - n / scale * 134
  const line = ["0,144"]
  let used = 0
  for (const d of v.days) {
    used += d.bytes
    const t = Math.min(d.start + 86400000, v.until)
    if (t < v.until) line.push(x(t) + "," + y(used))
  }
  line.push(x(v.until) + "," + y(v.usedBytes))
  return { line: line.join(" "), current: x(v.until), used: y(v.usedBytes), quota: v.quotaBytes ? y(v.quotaBytes) : undefined,
    end: v.forecast == null ? undefined : y(v.forecast) }
}
