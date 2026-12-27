import { computed, onUnmounted, ref, shallowRef, watch } from "vue"
import { state } from "./store.ts"
import { health, samplingLabels } from "./labels.ts"
import type { Device } from "./models.ts"
import { api } from "./dashboard.ts"
import { isAbortError } from "./api.ts"
import { devicePanel, toggleDevices } from "./navigation.ts"
import { formatRelativeTime } from "./utils.ts"

interface Check extends Device {
  pending: boolean; lastClockOffsetMs: number; interrupted: boolean; covered: number
  health?: {
    sampling: keyof typeof samplingLabels; resumeAt?: number; lastSample: number; databaseBytes?: number; queued?: number; pollMs: number
    revision?: string; modified?: boolean; filterDirect: boolean
  }
}
interface Diagnostics {
  backup?: { day: string; running: boolean; failed: boolean }
  now: number; protocol: number; upload: boolean; lastDelivery: number; deliveryFailed: boolean; addressChanged?: boolean
  devices: Check[]
}
export const snapshot = shallowRef<Diagnostics>()
export const loading = ref(false), failed = ref(false)
const { data, runtime, filters } = state
const desktop = ref(false)

export function useDiagnostics() {
  const screen = matchMedia("(min-width: 900px)")
  const sync = () => { desktop.value = screen.matches }
  sync()
  screen.addEventListener("change", sync)
  onUnmounted(() => screen.removeEventListener("change", sync))
  watch([() => data.devices, () => runtime.localControls, () => runtime.catalogError, () => desktop.value || !!devicePanel.value], async (_, __, cleanup) => {
    failed.value = false
    if (!runtime.localControls || runtime.catalogError || (!desktop.value && !devicePanel.value)) {
      snapshot.value = undefined
      loading.value = false
      return
    }
    loading.value = true
    let current = true
    cleanup(() => { current = false; api.abort("diagnostics") })
    try {
      const result = await api.read<Diagnostics>("diagnostics", "diagnostics")
      if (current) snapshot.value = result
    } catch (err) {
      if (current && !isAbortError(err)) { failed.value = true; snapshot.value = undefined }
    } finally { if (current) loading.value = false }
  }, { immediate: true })
}

export const devices = computed(() => data.devices.map(d => {
  const check = snapshot.value?.devices.find(row => row.deviceId === d.deviceId)
  const info = check?.health
  const stale = !d.isLocal && (d.status !== "online" || !d.lastSeenAt || check && check.lastSeenAt < d.lastSeenAt)
  const sampling = stale ? undefined : info?.sampling
  // 按上报的时钟偏差换回中心时间。超过两次采样间隔只提示核对，不推断控制器失败。
  const oldSample = sampling === "active" && info && (!info.lastSample ||
    snapshot.value!.now - info.lastSample - (check?.lastClockOffsetMs ?? 0) > 2 * info.pollMs)
  const label = runtime.catalogError ? "状态未知" : health(d)
  const issue = sampling === "denied" || sampling === "failed" ? "采集失败"
    : d.isLocal && snapshot.value?.deliveryFailed ? "上报失败" : ""
  return { d, check, info, label, stale, sampling, oldSample, issue }
}).sort((a, b) => Number(b.d.deviceId === filters.device) - Number(a.d.deviceId === filters.device) || Number(!!b.issue) - Number(!!a.issue)))

export const issues = computed(() => devices.value.filter(v => v.issue &&
  (filters.device === "all" || filters.device === v.d.deviceId)))
export const deviceNotes = computed(() => new Map(devices.value.map(({ d, label, issue, check }) => {
  const status = issue || label
  const coverage = check && (check.covered || check.health?.sampling !== "unconfigured") ? check.covered + "/60 分钟" : ""
  const last = d.lastBucketEnd ? "最近流量 " + formatRelativeTime(d.lastBucketEnd - 60000) : ""
  return [d.deviceId, {
    status, coverage, last, issue: !!issue, online: !issue && (d.isLocal || d.status === "online"),
    summary: [status, coverage && "近一小时 " + coverage, last].filter(Boolean).join(" · "),
  }]
})))
export function showDevices() {
  if (!devicePanel.value) toggleDevices()
  else document.querySelector<HTMLElement>("#devicePanel button")?.focus()
}
