export type Dimension = "device" | "process" | "host" | "outbound" | "rule"
export type Mode = "detail" | "summary"
export type Preset = "1h" | "today" | "yesterday" | "3d" | "7d" | "15d" | "30d" | "summaryMax"
export type Range = Preset | "custom"
export type Series = "total" | "upload" | "download"
export interface Bounds { start: number; endExclusive: number }
export interface Filters extends Bounds { device: string; range: Range; mode: Mode }
export interface Analysis { dimension: Dimension; focus: string | null; secondary: string | null }
export interface ListState { search: string; sort: Series; order: "asc" | "desc"; page: number }
export interface Lists { primary: ListState; secondary: ListState; detail: { page: number } }
export type OriginalRange = (Bounds & { range: Range }) | null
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
export interface Catalog {
  samplingStatus?: "unconfigured" | "waiting" | "baseline" | "active" | "denied" | "failed"
  localDeviceId: string
  localControls: boolean
  hubMode: boolean
  devices: Device[]
  domainGroupingEnabled: boolean
  retentionDays: number
}
export interface Settings {
  mihomo: { url: string; secret: string }
  domainGroupingEnabled: boolean
  filterDirectTraffic: boolean
  retentionDays: number
}
export interface Traffic { upload: number; download: number; total: number }
export interface Ranking extends Traffic { label: string }
export interface Point {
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
  deviceId: string
  sourceIP: string
  destinationIP: string
  process: string
  outbound: string
  chains: string[] | null
}
export interface Snapshot {
  trend: Point[]
  ranking: Ranking[]
  secondary: Ranking[]
  details: Detail[]
}
export type Region = keyof Snapshot
export interface Target { groupName: string; targetProxy: string; enabled: boolean }
export interface SwitchSettings {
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
