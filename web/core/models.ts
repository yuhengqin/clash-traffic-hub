export type Dimension = "device" | "process" | "host" | "outbound" | "rule"
export type Mode = "detail" | "summary"
export type Preset = "current" | "previous" | "1h" | "today" | "yesterday" | "3d" | "7d" | "15d" | "30d" | "summaryMax"
export type Range = Preset | "custom"
export type Series = "total" | "upload" | "download"
export interface Bounds { start: number; endExclusive: number }
export interface Filters extends Bounds { device: string; range: Range; mode: Mode; trendBucket?: number }
export interface Analysis {
  dimension: Dimension; focus: string | null; secondary: string | null
  overview: boolean; groupBy?: Dimension
}
export interface ListState { grouped?: boolean; openGroup?: string; hideMatch?: boolean; expanded?: boolean; search: string; sort: Series; order: "asc" | "desc"; page: number; selected?: string[] }
export interface Lists { primary: ListState; secondary: ListState; detail: { page: number } }
export type OriginalRange = Pick<Filters, "range" | "start" | "endExclusive" | "trendBucket"> | null
export interface Navigation {
  filters: Filters
  analysis: Analysis
  lists: Lists
  originalRangeSnapshot: OriginalRange
  scrollY: number
  focus: string | null
  control?: string
}
export interface Device {
  deviceId: string
  displayName: string
  isLocal: boolean
  lastSeenAt: number
  lastUploadAt: number
  lastBucketEnd: number
  status: string
}
export interface Plan { quotaBytes: number; resetDay: number; timeZone: string; include: string[] }
export interface Cycles { previous: number; current: number; next: number; zone: string }
export interface Usage { start: number; end: number; quotaBytes: number; usedBytes: number; zone: string; coverage: string; inexact: boolean }
export interface Catalog {
  minuteStart: number
  hourStart: number
  cycles?: Cycles
  hourlyDays: number
  dailyDays: number
  samplingStatus?: "unconfigured" | "waiting" | "baseline" | "active" | "denied" | "failed"
  localDeviceId: string
  localControls: boolean
  hubMode: boolean
  devices: Device[]
  domainGroupingEnabled: boolean
  retentionDays: number
}
export interface Settings {
  hourlyDays: number
  dailyDays: number
  plan: Plan | null
  confirmShortening?: boolean
  mihomo: { url: string; secret: string }
  domainGroupingEnabled: boolean
  filterDirectTraffic: boolean
  retentionDays: number
}
export interface Traffic { upload: number; download: number; total: number }
export interface Ranking extends Traffic {
  label: string
  sources?: { device: string; providers?: string[]; bytes: number }[]
  sourceCount?: number
}
export interface Point {
  interrupted?: boolean
  missingSourceBytes?: number
  coverage?: "observed" | "partial" | "unobserved" | "expired" | "future"
  precision?: "minute" | "hour" | "day"
  noDetails?: boolean
  inexact?: boolean
  timestamp: number
  upload: number
  download: number
  archived?: boolean
  archivedUpload?: number
  archivedDownload?: number
}
export interface PlotPoint extends Point, Traffic {
  endExclusive: number
  future: boolean
  archivedOnly: boolean
  inProgress: boolean
}
export interface Detail extends Traffic {
  ruleGroup?: string
  providers?: string[]
  deviceId: string
  sourceIP: string
  destinationIP: string
  process: string
  outbound: string
  chains: string[] | null
}
export interface TrendGroup { label: string; points: Point[]; other?: boolean }
export interface GroupedTrend { points: Point[]; series: TrendGroup[] }
export interface Snapshot {
  trend: Point[]
  groups: TrendGroup[]
  ranking: Ranking[]
  secondary: Ranking[]
  details: Detail[]
}
export type Region = Exclude<keyof Snapshot, "groups">
export interface Target { groupName: string; targetProxy: string; enabled: boolean }
export interface SwitchReplay {
  start: number; end: number; observedMinutes: number; expiredMinutes: number
  eligible: number; suppressed: number; totalBytes: number
  recent: { at: number; host: string; group: string; total: number }[]
}
export interface SwitchSettings {
  observeOnly?: boolean
  sustainedMinutes?: number
  process?: string
  hostSuffix?: string
  enabled: boolean
  thresholdBytesPerMinute: number
  cooldownSeconds: number
  restoreEnabled: boolean
  restoreQuietMinutes: number
  groupTargets: Target[] | null
}
export interface Group { name: string; type: string; now: string; all: string[] }
export interface SwitchEvent {
  id: number
  triggeredAt: number
  host: string
  totalBytes: number
  windowStart: number
  windowEnd: number
  results: { groupName: string; targetProxy: string; status: string; message?: string }[] | null
  error?: string
}
