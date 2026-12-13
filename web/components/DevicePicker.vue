<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue"
import { IconCheck, IconChevronDown, IconDevices } from "@tabler/icons-vue"
import { deviceMissing, isMultiDeviceMode, setDevice, state } from "../core/store.ts"
import { deviceName, health, samplingLabels } from "../core/labels.ts"
import { formatDateTime, formatRelativeTime } from "../core/utils.ts"
import { usePanel } from "../core/panel.ts"

const { runtime, filters, data } = state
const { panel, open, close } = usePanel()
const picker = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const expanded = ref(false)
const current = computed(() => data.devices.find(d => d.deviceId === filters.device))
const online = computed(() => data.devices.filter(d => d.isLocal || d.status === "online").length)
const summary = computed(() => deviceMissing.value ? "暂不可用" : current.value
  ? health(current.value) : online.value + "/" + data.devices.length + " 在线")
const healthy = computed(() => current.value ? current.value.isLocal || current.value.status === "online"
  : !deviceMissing.value && online.value === data.devices.length)
function dismiss() {
  expanded.value = false
  trigger.value?.focus({ preventScroll: true })
}
function select(id: string) {
  setDevice(id)
  dismiss()
}
function showPanel(diagnostics: boolean) {
  dismiss()
  open(diagnostics ? () => import("../features/Diagnostics.vue") : () => import("../features/Meter.vue"))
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
    <button id="dataSource" class="plain source" ref="trigger" :value="filters.device" :aria-expanded="expanded"
      :title="deviceName(filters.device) + ' · ' + summary" :aria-label="'数据来源，' + deviceName(filters.device) + '，' + summary"
      @click="expanded = !expanded">
      <IconDevices /><strong>{{ deviceName(filters.device) }}</strong>
      <span :class="healthy ? 'good' : 'stale'">{{ summary }}</span><IconChevronDown />
    </button>
    <section v-if="expanded" aria-label="设备与同步状态" class="device-status arrive">
      <div role="group" aria-label="选择设备" v-if="isMultiDeviceMode()">
        <button class="plain" data-device="all" :aria-pressed="filters.device === 'all'" @click="select('all')">
          <IconCheck v-if="filters.device === 'all'" /><IconDevices v-else />
          <strong>全部设备</strong><span class="muted">{{ online }}/{{ data.devices.length }} 在线</span>
        </button>
        <button class="plain" v-for="d in data.devices" :key="d.deviceId" :data-device="d.deviceId"
          :aria-pressed="filters.device === d.deviceId" @click="select(d.deviceId)">
          <IconCheck v-if="filters.device === d.deviceId" /><i v-else></i>
          <span>{{ deviceName(d.deviceId) }}</span>
          <span :class="d.isLocal || d.status === 'online' ? 'good' : 'muted'">{{ health(d) }}</span>
        </button>
      </div>
      <details :open="!isMultiDeviceMode()">
        <summary>同步详情</summary>
        <div v-for="d in data.devices" :key="d.deviceId">
          <strong>{{ deviceName(d.deviceId) }}</strong>
          <p v-if="!d.isLocal">
            最近联系 <time :title="formatDateTime(d.lastSeenAt)">{{ formatRelativeTime(d.lastSeenAt) }}</time>　
            最近流量上报 <time :title="formatDateTime(d.lastUploadAt)">{{ formatRelativeTime(d.lastUploadAt) }}</time>
          </p>
          <p v-if="d.isLocal && runtime.samplingStatus">{{ samplingLabels[runtime.samplingStatus] }}</p>
          <p>最近流量　{{ d.lastBucketEnd > 60000 ? formatDateTime(d.lastBucketEnd - 60000) : "暂无" }}</p>
        </div>
        <p v-if="runtime.hubMode">在线表示中心服务可访问或设备最近联系过中心。是否有新流量，请查看最近流量上报时间。</p>
      </details>
      <div class="row spread">
        <button class="link" v-if="runtime.localControls" id="diagnosticsBtn" aria-haspopup="dialog" @click="showPanel(true)">设备诊断</button>
        <button class="link" id="meterBtn" aria-haspopup="dialog" @click="showPanel(false)">查看流量对账</button>
      </div>
    </section>
  </div>
  <component :is="panel" v-if="panel" @close="close" />
</template>

<style scoped>
.device-picker { position: relative; flex: 0 1 212px; min-width: 156px; }
.source { width: 100%; border: 1px solid var(--border); gap: 7px; justify-content: flex-start; padding-inline: 10px; }
.source:hover, .source[aria-expanded=true] { border-color: var(--accent); }
.source strong { white-space: nowrap; text-overflow: ellipsis; overflow: hidden; font-weight: 580; }
.source span, .device-status button span:last-child { margin-left: auto; white-space: nowrap; font-size: 12px; flex: none; }
.stale { color: var(--warn); }
.device-status {
  position: absolute; top: calc(100% + 6px); left: 0; z-index: 6; font-size: 14px;
  width: min(380px, 100vw - 2 * var(--gutter)); max-height: min(64dvh, 530px); overflow: auto;
  background: var(--surface); border: 1px solid var(--line); border-radius: 12px;
  padding: 7px; box-shadow: 0 6px 24px #1118271c;
}
.device-status .plain { width: 100%; justify-content: flex-start; text-align: left; min-height: max(38px, var(--target)); }
.device-status [aria-pressed=true] { color: var(--accent); background: var(--tint); }
.device-status i { width: 17px; flex: none; }
details { border-block: 1px solid var(--line); margin: 5px 0; padding: 0 8px; }
summary { cursor: pointer; line-height: max(38px, var(--target)); }
details div, details > p { padding-bottom: 12px; }
details p { color: var(--muted); font-size: 13px; margin-top: 3px; }
@media (max-width: 1080px) {
  .source > svg:first-child { display: none; }
}
@media (max-width: 767px) {
  .device-picker { flex: 1 1 0; min-width: 0; }
  .source { padding-inline: 7px; gap: 4px; }
  .source span { font-size: 11px; }
  .source > svg:last-child { width: 12px; }
  .device-status { max-height: min(58dvh, 490px); }
}
</style>
