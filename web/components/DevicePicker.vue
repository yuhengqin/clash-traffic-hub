<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from "vue"
import { IconActivity, IconCheck, IconChevronDown, IconDevices } from "@tabler/icons-vue"
import { deviceMissing, isMultiDeviceMode, setDevice, state } from "../core/store.ts"
import { deviceName, health } from "../core/labels.ts"
import { devicePanel, toggleDevices } from "../core/navigation.ts"
import { usePanel } from "../core/panel.ts"

import { devices, issues, useDiagnostics } from "../core/diagnostics.ts"
import { formatRelativeTime } from "../core/utils.ts"

useDiagnostics()
const { runtime, filters, data } = state
const { panel: Diagnostics, open, close } = usePanel()
const status = ref<HTMLButtonElement>()
watch(devicePanel, async (value, _, cleanup) => {
  if (!value) {
    await nextTick()
    status.value?.focus({ preventScroll: true })
    return
  }
  let current = true
  cleanup(() => { current = false; close() })
  await open(() => import("../features/Diagnostics.vue"))
  // 打开失败时一并退回手机上的全屏历史条目。
  if (current && !Diagnostics.value) toggleDevices()
})
const picker = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const expanded = ref(false)
const current = computed(() => data.devices.find(d => d.deviceId === filters.device))
const online = computed(() => data.devices.filter(d => d.isLocal || d.status === "online").length)
const count = computed(() => runtime.catalogError || !data.devices.length ? "状态未知" : online.value + "/" + data.devices.length + " 在线")
const summary = computed(() => runtime.catalogError ? "状态未知" : deviceMissing.value ? "暂不可用" : current.value
  ? health(current.value) : count.value)
const warning = computed(() => issues.value.length && filters.device === "all"
  ? issues.value.length + " 台" + (issues.value.every(v => v.issue === "采集失败") ? "采集失败" : "异常")
  : issues.value[0]?.issue)
const notices = computed(() => new Map(devices.value.map(v => [v.d.deviceId, v.issue])))
function option(d: typeof data.devices[number]) {
  if (runtime.catalogError) return "状态未知"
  const issue = notices.value.get(d.deviceId)
  if (issue) return health(d) + " · " + issue
  return d.status === "offline" && d.lastSeenAt ? "最近联系 " + formatRelativeTime(d.lastSeenAt) : health(d)
}
const failed = computed(() => !runtime.catalogError && (filters.device === "all" || current.value?.isLocal) &&
  (runtime.samplingStatus === "failed" || runtime.samplingStatus === "denied"))
const notice = computed(() => warning.value || (failed.value ? "采集失败" : ""))
function dismiss() {
  expanded.value = false
  trigger.value?.focus({ preventScroll: true })
}
function select(id: string) {
  setDevice(id)
  dismiss()
}
function outside(event: Event) {
  if (expanded.value && !picker.value?.contains(event.target as Node)) expanded.value = false
}
onMounted(() => {
  document.addEventListener("pointerdown", outside)
  document.addEventListener("focusin", outside)
})
onUnmounted(() => {
  document.removeEventListener("pointerdown", outside)
  document.removeEventListener("focusin", outside)
})
</script>

<template>
  <div class="device-picker" ref="picker" @keydown.esc="dismiss">
    <button v-if="isMultiDeviceMode()" id="dataSource" class="plain source" ref="trigger" :value="filters.device" :aria-expanded="expanded"
      :title="deviceName(filters.device)" :aria-label="'数据来源，' + deviceName(filters.device)" @click="expanded = !expanded">
      <IconDevices /><strong>{{ deviceName(filters.device) }}</strong><IconChevronDown />
    </button>
    <button id="deviceStatusBtn" ref="status" class="plain" :class="{ caution: notice }" :aria-expanded="!!devicePanel"
      :aria-label="'设备状态，' + summary + (notice ? '，' + notice : '')" title="设备状态" @click="expanded = false; toggleDevices()">
      <IconActivity />{{ isMultiDeviceMode() ? summary : '设备状态' }}<span v-if="notice">{{ notice }}</span>
    </button>
    <section v-if="expanded" aria-label="选择设备" class="device-status arrive">
      <button class="plain" data-device="all" :aria-pressed="filters.device === 'all'" @click="select('all')">
        <IconCheck v-if="filters.device === 'all'" /><IconDevices v-else />
        <strong>全部设备</strong><span class="muted">{{ count }}</span>
      </button>
      <button class="plain" v-for="d in data.devices" :key="d.deviceId" :data-device="d.deviceId"
        :aria-pressed="filters.device === d.deviceId" @click="select(d.deviceId)">
        <IconCheck v-if="filters.device === d.deviceId" /><i v-else></i>
        <span>{{ deviceName(d.deviceId) }}</span>
        <span :class="notices.get(d.deviceId) ? 'caution' : !runtime.catalogError && (d.isLocal || d.status === 'online') ? 'good' : 'muted'">{{ option(d) }}</span>
      </button>
    </section>
  </div>
  <Teleport to="body">
    <Diagnostics v-if="devicePanel && Diagnostics" :mobile="devicePanel === 'full'" @close="toggleDevices" />
  </Teleport>
</template>

<style scoped>
.caution { color: var(--warn); }
.device-picker { position: relative; display: flex; align-items: center; gap: 4px; min-width: 0; }
.source { min-width: 0; max-width: 178px; border: 1px solid var(--border); gap: 7px; justify-content: flex-start; padding-inline: 10px; }
.source:hover, .source[aria-expanded=true] { border-color: var(--accent); }
.source strong { white-space: nowrap; text-overflow: ellipsis; overflow: hidden; font-weight: 580; }
.device-status button span:last-child { margin-left: auto; white-space: nowrap; font-size: 12px; flex: none; }
#deviceStatusBtn { flex: none; font-size: 12px; color: var(--accent); gap: 4px; }
#deviceStatusBtn[aria-expanded=true] { background: var(--tint); }
#deviceStatusBtn.caution { color: var(--warn); flex-wrap: wrap; max-width: 88px; gap: 0 4px; }
.device-status {
  position: absolute; top: calc(100% + 6px); left: 0; z-index: 6; font-size: 14px;
  width: min(380px, 100vw - 2 * var(--gutter)); max-height: min(64dvh, 530px); overflow: auto;
  background: var(--surface); border: 1px solid var(--line); border-radius: 12px;
  padding: 7px; box-shadow: 0 6px 24px #1118271c;
}
.device-status .plain { width: 100%; justify-content: flex-start; text-align: left; min-height: max(38px, var(--target)); }
.device-status [aria-pressed=true] { color: var(--accent); background: var(--tint); }
.device-status i { width: 17px; flex: none; }
@media (max-width: 1180px) {
  .source > svg:first-child { display: none; }
}
@media (max-width: 767px) {
  .device-picker { flex: 1 1 0; gap: 2px; }
  .source { padding-inline: 4px; gap: 2px; }
  .source > svg:last-child { width: 12px; }
  #deviceStatusBtn { padding-inline: 3px; font-size: 11px; }
  #deviceStatusBtn svg { display: none; }
  #deviceStatusBtn.caution { flex-direction: column; max-width: 70px; }
  .device-status { max-height: min(58dvh, 490px); }
}
</style>
