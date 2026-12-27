<script setup lang="ts">
import { computed, onUnmounted, ref } from "vue"
import { IconCheck, IconMoon, IconRefresh, IconSettings, IconSun, IconSwitchHorizontal } from "@tabler/icons-vue"
import { canUseLocalControls, canUseLocalSettings, openSettings, state } from "../core/store.ts"
import { refresh } from "../core/dashboard.ts"
import { formatDateTime, formatShortTime } from "../core/utils.ts"

const props = defineProps<{ dark: boolean; dashboard: boolean }>()
defineEmits<{ toggleTheme: [] }>()
const { runtime, settings, autoSwitch } = state
const showSettings = computed(() => props.dashboard && canUseLocalSettings())
const themeLabel = computed(() => props.dark ? "切换浅色主题" : "切换深色主题")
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
onUnmounted(() => clearTimeout(timer))
// 切换栏目会清空查询时间。同一设备和时段加载期间，保留上次完整读取的时间。
const lastRead = computed<{ device: string; start: number; endExclusive: number; time: number }>(previous => {
  const { device, start, endExclusive } = state.filters
  if (runtime.loading && !runtime.lastUpdated && previous?.device === device &&
      previous.start === start && previous.endExclusive === endExclusive) return previous
  return { device, start, endExclusive, time: runtime.lastUpdated }
})
const updated = computed(() => runtime.refreshing ? "正在刷新…" : lastRead.value.time
  ? "更新于 " + formatShortTime(lastRead.value.time)
  : runtime.loading ? "正在更新…" : "尚未完整更新")
const switchLabel = computed(() => autoSwitch.enabled == null ? "状态未知" : autoSwitch.enabled ? autoSwitch.observeOnly ? "仅观察" : "已启用" : "未启用")
</script>
<template>
  <div class="nav-tools row">
    <div class="actions row" v-if="showSettings" :class="{ desktop: !canUseLocalControls() }">
      <button v-if="canUseLocalControls() && settings.mihomo?.url" id="autoSwitchBtn" class="plain" @click="autoSwitch.open = true">
        <IconSwitchHorizontal />自动切换<span :class="{ good: autoSwitch.enabled }">{{ switchLabel }}</span>
      </button>
      <button id="settingsBtn" class="plain" @click="openSettings()"><IconSettings />{{ canUseLocalControls() ? "设置" : "本机设置" }}</button>
    </div>
    <button v-if="dashboard" id="refreshBtn" class="plain" :disabled="runtime.loading || runtime.refreshing"
      :aria-busy="runtime.refreshing" aria-label="刷新" aria-describedby="lastRefresh" @click="manualRefresh">
      <IconCheck v-if="refreshed" class="good swap" />
      <IconRefresh v-else :class="{ spin: runtime.refreshing }" />
      <span id="lastRefresh" :title="lastRead.time ? formatDateTime(lastRead.time) : ''">{{ updated }}</span>
      <span role="status" class="sr-only">{{ runtime.refreshing ? '正在刷新' : refreshed ? '刷新完成' : '' }}</span>
    </button>
    <button class="plain theme" :aria-label="themeLabel" @click="$emit('toggleTheme')">
      <IconSun v-if="dark" class="swap" /><IconMoon v-else class="swap" />
    </button>
  </div>
</template>
