import { computed } from "vue"
import { state, dimensions, summaryMaxDays } from "./store.ts"
import { formatDateTime } from "./utils.ts"
import { bucketLabel } from "./trend.ts"
import type { Device, Preset } from "./models.ts"

const { filters, analysis, settings } = state
const knownNames: Record<string, string> = { local: "本机", mac: "Mac", windows: "Windows" }

export function deviceName(id: string) {
  if (id === "all") return "全部设备"
  const name = state.data.devices.find(d => d.deviceId === id)?.displayName
  if (name && name !== id) return name
  return Object.hasOwn(knownNames, id) ? knownNames[id] : id
}

export const samplingLabels = {
  unconfigured: "未配置本机采集", waiting: "等待首次采样", baseline: "已连接，等待下次采样",
  active: "最近一次采样成功", denied: "控制器拒绝访问", failed: "最近一次采集失败",
}

export function health(device: Device) {
  if (device.isLocal) return state.runtime.hubMode ? "中心在线" : "服务在线"
  return device.status === "online" ? "在线" : device.status === "waiting" ? "等待上报"
    : device.status === "offline" ? "离线或休眠" : "状态未知"
}

export function primaryName(label: string) {
  if (analysis.dimension === "device") return deviceName(label)
  return label === "Unknown" || !label ? "未知" : label
}

export const byDevice = computed(() => analysis.dimension === "host" && !settings.domainGroupingEnabled)
export const primaryTitle = computed(() => dimensions[analysis.dimension] + "排行")
export const secondaryTitle = computed(() => analysis.dimension === "host"
  ? byDevice.value ? "访问设备" : "子域名" : "访问主机")
export const secondaryName = (label: string) => byDevice.value ? deviceName(label) : label

export function presetLabel(value: Preset) {
  if (value === "summaryMax") return summaryMaxDays() + " 天"
  const labels: Record<string, string> = { "1h": "近 1 小时", today: "今天", yesterday: "昨天", current: "本周期", previous: "上周期" }
  return labels[value] ?? value.replace("d", " 天")
}
export const rangeLabel = computed(() => {
  if (filters.range !== "custom") return presetLabel(filters.range)
  // 图表选区沿用图中标注的边界，手填范围仍显示表单中的结束分钟。
  if (state.runtime.originalRangeSnapshot) {
    const minutes = (filters.endExclusive - filters.start) / 60000
    const duration = minutes < 60 ? "（" + minutes + " 分钟）" : ""
    return bucketLabel({ timestamp: filters.start, endExclusive: filters.endExclusive }, filters.start < state.runtime.hourStart) + duration
  }
  return formatDateTime(filters.start) + " 至 " + formatDateTime(filters.endExclusive - 1)
})

export const scopeDates = computed(() => {
  if (filters.range === "today") return ""
  if ((filters.range === "current" || filters.range === "previous") && state.runtime.cycles) {
    const timeZone = state.runtime.cycles.zone
    const dates = new Intl.DateTimeFormat("zh-CN", { timeZone, year: "numeric", month: "2-digit", day: "2-digit" })
    return dates.format(filters.start) + " 至 " + dates.format(filters.endExclusive - 1) + " · " + timeZone
  }
  if (filters.range === "custom") return rangeLabel.value
  const start = formatDateTime(filters.start)
  const end = formatDateTime(filters.endExclusive - 1)
  if (filters.range === "1h") {
    const offset = start.slice(0, 10) === end.slice(0, 10) ? 11 : 5
    return start.slice(offset) + " 至 " + end.slice(offset) + " · 含当前分钟"
  }
  if (filters.range === "yesterday") return start.slice(0, 10)
  return start.slice(0, 10) + " 至 " + end.slice(0, 10)
})
