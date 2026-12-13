<script setup lang="ts">
import { computed, onUnmounted, ref } from "vue"
import { NPopover } from "naive-ui"
import { IconCheck, IconChevronDown, IconMoon, IconRefresh, IconSettings, IconSun, IconSwitchHorizontal, IconX } from "@tabler/icons-vue"
import { canUseLocalControls, isLoopbackHost, openSettings, state } from "../core/store.ts"
import { refresh } from "../core/dashboard.ts"
import { deviceName, health, samplingLabels } from "../core/labels.ts"
import { formatDateTime, formatRelativeTime } from "../core/utils.ts"
import { usePanel } from "../core/panel.ts"
import logo from "../favicon.svg"

defineProps<{ dark: boolean }>()
defineEmits<{ toggleTheme: [] }>()
const { runtime, settings, data, autoSwitch } = state
const statusOpen = ref(false)
const { panel, open, close } = usePanel()
function showDevicePanel(diagnostics: boolean) {
  closeStatus()
  open(diagnostics ? () => import("../features/Diagnostics.vue") : () => import("../features/Meter.vue"))
}
const statusButton = ref<HTMLButtonElement>()
const refreshed = ref(false)
let timer: number
async function manualRefresh() {
  refreshed.value = false
  clearTimeout(timer)
  const revision = runtime.revision
  await refresh()
  if (revision !== runtime.revision || runtime.catalogError || Object.keys(runtime.errors).length || !runtime.lastUpdated) return
  refreshed.value = true
  timer = window.setTimeout(() => { refreshed.value = false }, 1250)
}
function closeStatus() {
  statusOpen.value = false
  statusButton.value?.focus({ preventScroll: true })
}
onUnmounted(() => clearTimeout(timer))
const onlineCount = computed(() => data.devices.filter(d => d.isLocal || d.status === "online").length)
const updated = computed(() => runtime.refreshing ? "正在刷新…" : runtime.lastUpdated
  ? "更新于 " + new Date(runtime.lastUpdated).toTimeString().slice(0, 8)
  : runtime.loading ? "正在更新…" : "尚未完整更新")
const switchLabel = computed(() => autoSwitch.enabled == null ? "状态未知" : autoSwitch.enabled ? autoSwitch.observeOnly ? "仅观察" : "已启用" : "未启用")
</script>
<template>
  <header class="topbar">
    <div class="container row">
      <h1 class="row"><img :src="logo" alt="" width="30" height="30" />Clash Traffic Hub</h1>
      <div class="actions row" v-if="canUseLocalControls()">
        <button v-if="settings.mihomo?.url" id="autoSwitchBtn" class="plain" @click="autoSwitch.open = true">
          <IconSwitchHorizontal />自动切换<span :class="{ good: autoSwitch.enabled }">{{ switchLabel }}</span>
        </button>
        <button id="settingsBtn" class="plain" @click="openSettings()"><IconSettings />设置</button>
      </div>
      <NPopover v-model:show="statusOpen" trigger="click" placement="bottom-end" :disabled="!runtime.ready" :show-arrow="false">
        <template #trigger>
          <button ref="statusButton" class="plain online" id="deviceStatusSummary" :disabled="!runtime.ready" aria-label="设备同步状态" :aria-expanded="statusOpen" @keydown.esc="closeStatus">
            <i v-if="runtime.ready" class="status-dot" :class="{ good: onlineCount === data.devices.length, stale: onlineCount < data.devices.length }"></i>
            {{ !runtime.ready ? '设备状态' : data.devices.length === 1 ? health(data.devices[0]) : onlineCount + " 台在线" }}
            <IconChevronDown />
          </button>
        </template>
        <section class="device-status" @keydown.esc="closeStatus">
          <div class="row spread">
            <h2>设备同步状态</h2>
            <button class="plain" aria-label="关闭同步状态" @click="closeStatus"><IconX /></button>
          </div>
          <div v-for="device in data.devices" :key="device.deviceId">
            <div class="row spread">
              <strong>{{ deviceName(device.deviceId) }}</strong>
              <span :class="device.isLocal || device.status === 'online' ? 'good' : 'muted'">{{ health(device) }}</span>
            </div>
            <p v-if="!device.isLocal">
              最近联系 <time :title="formatDateTime(device.lastSeenAt)">{{ formatRelativeTime(device.lastSeenAt) }}</time>　
              最近流量上报 <time :title="formatDateTime(device.lastUploadAt)">{{ formatRelativeTime(device.lastUploadAt) }}</time>
            </p>
            <p v-if="device.isLocal && runtime.samplingStatus">{{ samplingLabels[runtime.samplingStatus] }}</p>
            <p>最近流量　{{ device.lastBucketEnd > 60000 ? formatDateTime(device.lastBucketEnd - 60000) : "暂无" }}</p>
          </div>
          <p v-if="runtime.hubMode">在线表示服务可访问或设备最近联系过中心。是否有新流量，请查看最近流量上报时间。</p>
          <div class="row spread">
            <button class="link" v-if="runtime.localControls && isLoopbackHost()" id="diagnosticsBtn" aria-haspopup="dialog" @click="showDevicePanel(true)">设备诊断</button>
            <span v-else class="muted">看板{{ updated }}</span>
            <button class="link" id="meterBtn" aria-haspopup="dialog" @click="showDevicePanel(false)">查看流量对账</button>
          </div>
        </section>
      </NPopover>
      <span id="lastRefresh" class="muted" :title="runtime.lastUpdated ? formatDateTime(runtime.lastUpdated) : ''">{{ updated }}</span>
      <button id="refreshBtn" class="plain" :disabled="runtime.loading || runtime.refreshing" :aria-busy="runtime.refreshing" title="刷新" aria-label="刷新" @click="manualRefresh">
        <IconCheck v-if="refreshed" class="good swap" />
        <IconRefresh v-else :class="{ spin: runtime.refreshing }" />
        <span role="status" class="sr-only">{{ runtime.refreshing ? '正在刷新' : refreshed ? '刷新完成' : '' }}</span>
      </button>
      <button class="plain theme" :aria-label="dark ? '切换浅色主题' : '切换深色主题'" :title="dark ? '切换浅色主题' : '切换深色主题'" @click="$emit('toggleTheme')">
        <IconSun v-if="dark" class="swap" /><IconMoon v-else class="swap" />
      </button>
    </div>
  </header>
  <component :is="panel" v-if="panel" @close="close" />
</template>
