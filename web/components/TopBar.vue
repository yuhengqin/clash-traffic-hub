<script setup lang="ts">
import { computed, ref } from "vue"
import { NPopover } from "naive-ui"
import { IconChevronDown, IconMoon, IconRefresh, IconSettings, IconSun, IconSwitchHorizontal, IconX } from "@tabler/icons-vue"
import { canUseLocalControls, state } from "../core/store.ts"
import { refresh } from "../core/dashboard.ts"
import { deviceName, health } from "../core/labels.ts"
import { formatDateTime, formatRelativeTime } from "../core/utils.ts"
import logo from "../favicon.svg"

defineProps<{ dark: boolean }>()
defineEmits<{ toggleTheme: [] }>()
const { runtime, settings, data, autoSwitch } = state
const statusOpen = ref(false)
const onlineCount = computed(() => data.devices.filter(d => d.isLocal || d.status === "online").length)
const updated = computed(() => runtime.lastUpdated
  ? "更新于 " + new Date(runtime.lastUpdated).toTimeString().slice(0, 8)
  : runtime.loading ? "正在更新…" : "等待更新")
const switchLabel = computed(() => autoSwitch.enabled == null ? "状态未知" : autoSwitch.enabled ? "已启用" : "未启用")
</script>
<template>
  <header class="topbar">
    <div class="container row">
      <h1 class="row"><img :src="logo" alt="" width="30" height="30" />Clash Traffic Hub</h1>
      <div class="actions row" v-if="canUseLocalControls()">
        <button v-if="settings.mihomo?.url" id="autoSwitchBtn" class="plain" @click="autoSwitch.open = true">
          <IconSwitchHorizontal />自动切换<span :class="{ good: autoSwitch.enabled }">{{ switchLabel }}</span>
        </button>
        <button id="settingsBtn" class="plain" @click="settings.open = true"><IconSettings />设置</button>
      </div>
      <NPopover v-model:show="statusOpen" trigger="click" placement="bottom-end" :disabled="!runtime.ready" :show-arrow="false">
        <template #trigger>
          <button class="plain online" id="deviceStatusSummary" :disabled="!runtime.ready" aria-label="设备同步状态" :aria-expanded="statusOpen" @keydown.esc="statusOpen = false">
            <i v-if="runtime.ready" class="status-dot" :class="{ good: onlineCount === data.devices.length, stale: onlineCount < data.devices.length }"></i>
            {{ !runtime.ready ? '设备状态' : data.devices.length === 1 ? health(data.devices[0]) : onlineCount + " 台在线" }}
            <IconChevronDown />
          </button>
        </template>
        <section class="device-status" @keydown.esc="statusOpen = false">
          <div class="row spread">
            <h2>设备同步状态</h2>
            <button class="plain" aria-label="关闭同步状态" @click="statusOpen = false"><IconX /></button>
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
            <p>最近流量分钟　{{ device.lastBucketEnd > 60000 ? formatDateTime(device.lastBucketEnd - 60000) : "暂无" }}</p>
          </div>
          <p>在线表示本机服务可访问或设备最近联系过中心，无法据此判断采集是否正常。</p>
          <p>看板{{ updated }}</p>
        </section>
      </NPopover>
      <span id="lastRefresh" class="muted" :title="runtime.lastUpdated ? formatDateTime(runtime.lastUpdated) : ''">{{ updated }}</span>
      <button id="refreshBtn" class="plain" :disabled="runtime.loading" title="刷新" aria-label="刷新" @click="refresh()">
        <IconRefresh />
      </button>
      <button class="plain theme" :aria-label="dark ? '切换浅色主题' : '切换深色主题'" :title="dark ? '切换浅色主题' : '切换深色主题'" @click="$emit('toggleTheme')">
        <IconSun v-if="dark" /><IconMoon v-else />
      </button>
    </div>
  </header>
</template>
