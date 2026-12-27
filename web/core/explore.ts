import type { Point } from "./models.ts"

export const fields = {
  process: "应用", host: "主机后缀", hostExact: "完整主机", outbound: "出口", rule: "规则", provider: "订阅",
  sourceIP: "来源 IP", node: "链路节点", route: "连接类型",
}
export const ranks = { process: "应用", host: "主机", device: "设备", outbound: "出口", rule: "规则", provider: "订阅" }
export const routeTypes: Record<string, string> = { direct: "直连", proxy: "代理", unknown: "未知" }
export type Rank = keyof typeof ranks
export type Field = keyof typeof fields
export interface Term { field: Field; values: string[]; exclude: boolean }
export interface Group { field: "host" | "process"; name: string; values: string[] }
export interface Row { label: string; upload: number; download: number; previous: number }
export interface Path extends Record<Rank, string> { upload: number; download: number }
export interface Result {
  utc?: boolean
  start: number; end: number; bucket: number; coverage: Point["coverage"]; pending: boolean; inexact: boolean; expired: boolean
  upload: number; download: number; unplaced: number; previous: number | null; compareStart: number
  interrupted: boolean; previousInterrupted: boolean; missingSourceBytes: number; previousMissingBytes: number
  points: Point[]; ranks: Record<Rank, Row[]>; paths: Path[]
}

export const kinds = {
  burst: "流量突增", sustained: "持续传输", newProcess: "新出现的应用", newHost: "新访问的主机",
  newRoute: "访问出口变化", weekly: "高于往周同期",
}
export interface Finding {
  kind: keyof typeof kinds; start: number; end: number; bytes: number; reference: number; weeks?: number
  device: string; process?: string; host?: string; outbound?: string
}
export interface Report {
  start?: number; windows?: number
  end: number; observed: number; devices: number; pending: number; comparable: number; weekly: number; interrupted: number
  items: Finding[]
}
export type AnalysisTarget = Pick<Finding, "device" | "start" | "end" | "host" | "process" | "outbound">
export function termsFor(f: AnalysisTarget): Term[] {
  const out: Term[] = []
  for (const field of ["process", "host", "outbound"] as const) {
    const label = f[field]
    if (label) out.push({ field: field === "host" ? "hostExact" : field, values: [label], exclude: false })
  }
  return out
}

export const bytes = (v: { upload: number; download: number }) => v.upload + v.download
export const dayMS = 86400000
export const completeMinute = () => Math.floor(Date.now() / 60000) * 60000
export const utcDate = (at: number) => new Date(at).toISOString().slice(0, 10)
export const parseValues = (raw: string) => [...new Set(raw.split(/[,，\n]/).map(s => s.trim()).filter(Boolean))]
export function known(p: Pick<Point, "upload" | "download" | "inexact" | "archived" | "coverage" | "missingSourceBytes">) {
  return bytes(p) > 0 || p.coverage === "observed" && !p.inexact && !p.archived && !p.missingSourceBytes
}

// 按各列流量独立排列。节点的上下留白容纳文字，流带厚度始终按相同字节比例换算。
const columns = ["device", "process", "host", "outbound"] as const
interface Lane {
  name: string; field: typeof columns[number]; x: number; y: number; total: number; incoming: number; outgoing: number; size: number
}
export function flow(paths: Path[]) {
  const sum = paths.reduce((n, p) => n + bytes(p), 0)
  const nodes: Lane[] = []
  const links: { from: Lane; to: Lane; total: number; curve: string; width: number }[] = []
  const levels = columns.map((field, col) => {
    const entries = new Map<string, Lane>()
    for (const path of paths) {
      const name = path[field]
      const node = entries.get(name) ?? { field, name, total: 0, x: 6 + col * 201, y: 0, incoming: 0, outgoing: 0, size: 0 }
      node.total += bytes(path)
      entries.set(name, node)
    }
    return entries
  })
  const height = 142 + 24 * Math.max(...levels.map(m => m.size))
  for (const entries of levels) {
    let at = 0
    const gap = (height - 142) / entries.size
    for (const lane of [...entries.values()].sort((a, b) => b.total - a.total)) {
      lane.size = sum ? 142 * lane.total / sum : 0
      lane.incoming = lane.outgoing = lane.y = at + gap / 2
      at += gap + lane.size
      nodes.push(lane)
    }
  }
  for (const [i, source] of levels.slice(0, -1).entries()) {
    const pairs = new Map<Lane, Map<Lane, number>>()
    for (const p of paths) {
      const from = source.get(p[columns[i]])!, to = levels[i + 1].get(p[columns[i + 1]])!
      if (!pairs.has(from)) pairs.set(from, new Map())
      const next = pairs.get(from)!
      next.set(to, (next.get(to) || 0) + bytes(p))
    }
    for (const [from, next] of [...pairs].sort((a, b) => a[0].y - b[0].y)) {
      for (const [to, total] of [...next].sort((a, b) => a[0].y - b[0].y)) {
        const width = sum ? 142 * total / sum : 0
        const a = from.outgoing + width / 2, b = to.incoming + width / 2
        const x = (from.x + to.x) / 2
        const curve = `M${from.x + 5},${a} C${x},${a} ${x},${b} ${to.x},${b}`
        links.push({ from, to, total, curve, width })
        from.outgoing += width
        to.incoming += width
      }
    }
  }
  return { nodes, links, height, sum, columns }
}

export interface Query {
  device: string; start: number; end: number
  compare: "previous" | "week" | "none"
  terms: Term[]; groups: Group[]; rank: Rank
}

export function newQuery(device: string, start: number, end: number, terms: Term[] = []): Query {
  return { device, start, end, terms, groups: [], compare: "previous", rank: "process" }
}
